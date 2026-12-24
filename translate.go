package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"github.com/dgraph-io/ristretto"
	"github.com/translated/lara-go/lara"
	"golang.org/x/net/html"
	"golang.org/x/sync/singleflight"
)

const (
	// what goes over these in a single post is left untranslated
	translateMaxChars    = 5000
	translateMaxSegments = 128

	// new translations a visitor can ask for in an hour, cached ones don't count
	translateMaxPerVisitor = 30
)

var (
	errTranslateNotFound = errors.New("event not found")
	errTranslateLimit    = errors.New("translation limit reached")

	languageCode = regexp.MustCompile(`^[a-z]{2,3}$`)

	laraClient = sync.OnceValue(func() *lara.Translator {
		return lara.NewTranslator(lara.NewCredentials(s.LaraAccessKeyID, s.LaraAccessKeySecret), nil)
	})

	// translateTexts is a variable so tests don't have to call Lara
	translateTexts = func(texts []string, target string) ([]string, error) {
		// empty source => Lara auto-detects the language.
		result, err := laraClient().Translate(texts, "", target, lara.TranslateOptions{ContentType: "text/plain"})
		if err != nil {
			return nil, err
		}
		return result.Translation.Strings, nil
	}

	translateLimit translateLimiter
	translateGroup singleflight.Group

	// translations by event id and language, the cost is their size in bytes
	translateCache, _ = ristretto.NewCache(&ristretto.Config[string, map[string]string]{
		NumCounters: 1e5,
		MaxCost:     32 << 20,
		BufferItems: 64,
	})
)

// translateConfigured reports whether a translation backend has been set up.
// The translate link is only shown (and the endpoint only works) when it is.
func translateConfigured() bool {
	return s.LaraAccessKeyID != "" && s.LaraAccessKeySecret != ""
}

// translateHandler translates the body of an event. It takes the code of the event
// instead of the text, so it can't be used to translate anything else, and returns
// the translation of each piece of text, for static/translate.js to replace them.
func translateHandler(w http.ResponseWriter, r *http.Request) {
	if !translateConfigured() {
		http.Error(w, "translation not configured", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// browsers tell when the request was made by another site
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		http.Error(w, "not allowed from other sites", http.StatusForbidden)
		return
	}

	var req struct {
		Code   string `json:"code"`
		Target string `json:"target"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.Code == "" || !languageCode.MatchString(req.Target) {
		http.Error(w, "missing or invalid code or target", http.StatusBadRequest)
		return
	}

	translations, err := translateEvent(r.Context(), req.Code, req.Target, actualIP(r))
	switch {
	case errors.Is(err, errTranslateNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	case errors.Is(err, errTranslateLimit):
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	case err != nil:
		log.Warn().Err(err).Str("code", req.Code).Msg("translation failed")
		http.Error(w, "translation service unavailable", http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"translations": translations})
}

func translateEvent(ctx context.Context, code string, target string, ip string) (map[string]string, error) {
	data, err := grabData(ctx, code)
	if err != nil || data.event.Event == nil || (data.templateId != Note && data.templateId != LongForm) {
		return nil, errTranslateNotFound
	}

	key := data.event.ID.Hex() + ":" + target
	if cached, ok := translateCache.Get(key); ok {
		return cached, nil
	}

	// visitors asking for the same thing at the same time share a single request
	result, err, _ := translateGroup.Do(key, func() (any, error) {
		if cached, ok := translateCache.Get(key); ok {
			return cached, nil
		}

		data.renderContent(ctx)
		texts, chars := translatableTexts(data.content)
		if len(texts) == 0 {
			return map[string]string{}, nil
		}
		if !translateLimit.allow(ip, chars, s.TranslateDailyChars, time.Now()) {
			return nil, errTranslateLimit
		}

		translated, err := translateTexts(texts, target)
		if err != nil {
			return nil, err
		}
		if len(translated) != len(texts) {
			return nil, fmt.Errorf("sent %d texts but got %d back", len(texts), len(translated))
		}

		translations := make(map[string]string, len(texts))
		size := int64(0)
		for i, text := range texts {
			translations[text] = translated[i]
			size += int64(len(text) + len(translated[i]))
		}
		translateCache.SetWithTTL(key, translations, size, 7*24*time.Hour)
		return translations, nil
	})
	if err != nil {
		return nil, err
	}
	return result.(map[string]string), nil
}

// translatableTexts returns the distinct pieces of text in the HTML of a post, up
// to the limits, and how many characters they have in total. It must pick the same
// ones as collectSegments() in static/translate.js.
func translatableTexts(content string) (texts []string, chars int) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(content))
	if err != nil {
		return nil, 0
	}

	seen := make(map[string]struct{})
	var walk func(n *html.Node, inLink bool) bool
	walk = func(n *html.Node, inLink bool) bool {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "code", "pre":
				return true
			case "a":
				inLink = true
			}
			for _, attr := range n.Attr {
				if attr.Key == "itemprop" && attr.Val == "mentions" {
					return true
				}
			}
		}
		if n.Type == html.TextNode {
			text := strings.TrimSpace(n.Data)
			_, dup := seen[text]
			// links without spaces are bare URLs, usernames and hashtags
			if dup || !strings.ContainsFunc(text, unicode.IsLetter) ||
				(inLink && !strings.ContainsFunc(text, unicode.IsSpace)) {
				return true
			}
			size := utf8.RuneCountInString(text)
			if len(texts) == translateMaxSegments || chars+size > translateMaxChars {
				return false
			}
			seen[text] = struct{}{}
			texts = append(texts, text)
			chars += size
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if !walk(c, inLink) {
				return false
			}
		}
		return true
	}
	for _, n := range doc.Nodes {
		walk(n, false)
	}
	return texts, chars
}

// translateLimiter bounds how much can be spent on translations: a number of
// requests per visitor in an hour and a number of characters for everybody in a day.
type translateLimiter struct {
	mu       sync.Mutex
	hour     time.Time
	visitors map[string]int
	day      time.Time
	chars    int
}

func (l *translateLimiter) allow(ip string, chars int, dailyChars int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if hour := now.Truncate(time.Hour); !hour.Equal(l.hour) {
		l.hour = hour
		l.visitors = make(map[string]int)
	}
	if day := now.Truncate(24 * time.Hour); !day.Equal(l.day) {
		l.day = day
		l.chars = 0
	}

	visitor := visitorKey(ip)
	if l.visitors[visitor] >= translateMaxPerVisitor || (dailyChars > 0 && l.chars+chars > dailyChars) {
		return false
	}
	l.visitors[visitor]++
	l.chars += chars
	return true
}

// visitorKey groups IPv6 addresses by /64, as a single visitor usually has all of it
func visitorKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		if ap, err := netip.ParseAddrPort(ip); err == nil {
			addr = ap.Addr()
		} else {
			return ip
		}
	}
	addr = addr.Unmap()
	if addr.Is6() {
		prefix, _ := addr.WithZone("").Prefix(64)
		return prefix.String()
	}
	return addr.String()
}
