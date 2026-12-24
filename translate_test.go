package main

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/eventstore/slicestore"
	"fiatjaf.com/nostr/nip19"
	"fiatjaf.com/nostr/sdk"
)

func TestTranslatableTexts(t *testing.T) {
	texts, chars := translatableTexts(`Hello <a href="/x">#nostr</a> world<br>Hello <a href="/y">two words</a>
		<span itemprop="mentions"><a href="/npub1">some name</a></span><pre><code>x := y</code></pre> 123 é&amp;b`)
	want := []string{"Hello", "world", "two words", "123 é&b"}
	if !slices.Equal(texts, want) {
		t.Fatalf("got %q, want %q", texts, want)
	}
	if chars != 5+5+9+7 {
		t.Fatalf("got %d chars", chars)
	}

	texts, chars = translatableTexts("<p>first</p><p>" + strings.Repeat("a", translateMaxChars) + "</p><p>last</p>")
	if !slices.Equal(texts, []string{"first"}) || chars != 5 {
		t.Fatalf("got %d texts with %d chars", len(texts), chars)
	}
}

func TestTranslateLimiter(t *testing.T) {
	var l translateLimiter
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	for range translateMaxPerVisitor {
		if !l.allow("2001:db8::1", 1, 0, now) {
			t.Fatal("refused too early")
		}
	}
	if l.allow("2001:db8::2", 1, 0, now) {
		t.Fatal("another address in the same /64 was allowed")
	}
	if !l.allow("1.1.1.1", 1, 0, now) || !l.allow("2001:db8::1", 1, 0, now.Add(time.Hour)) {
		t.Fatal("another visitor or the next hour was refused")
	}

	l = translateLimiter{}
	if !l.allow("1.1.1.1", 60, 100, now) || l.allow("2.2.2.2", 60, 100, now) || !l.allow("2.2.2.2", 40, 100, now) {
		t.Fatal("wrong daily limit")
	}
	if !l.allow("2.2.2.2", 60, 100, now.Add(24*time.Hour)) {
		t.Fatal("the daily limit was not reset")
	}
}

func TestTranslateHandler(t *testing.T) {
	previousSettings, previousTexts := s, translateTexts
	defer func() { s, translateTexts = previousSettings, previousTexts }()
	s.LaraAccessKeyID, s.LaraAccessKeySecret, s.TranslateDailyChars = "x", "x", 30
	calls := 0
	translateTexts = func(texts []string, target string) ([]string, error) {
		calls++
		out := make([]string, len(texts))
		for i, text := range texts {
			out[i] = target + ":" + text
		}
		return out, nil
	}

	store := &slicestore.SliceStore{}
	store.Init()
	sys = sdk.NewSystem()
	sys.Store = store
	sk := nostr.Generate()
	sys.MetadataCache.SetWithTTL(sk.Public(), sdk.ProfileMetadata{PubKey: sk.Public()}, time.Hour)
	time.Sleep(20 * time.Millisecond) // the cache is written in the background

	newCode := func(content string) string {
		evt := nostr.Event{Kind: 1, CreatedAt: nostr.Now(), Content: content}
		evt.Sign(sk)
		store.SaveEvent(evt)
		return nip19.EncodeNevent(evt.ID, nil, evt.PubKey)
	}
	post := func(body, site string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/njump/translate", strings.NewReader(body))
		r.Header.Set("Sec-Fetch-Site", site)
		w := httptest.NewRecorder()
		translateHandler(w, r)
		return w
	}

	code := newCode("good morning\nhttps://example.com/x")
	for range 2 {
		w := post(`{"code":"`+code+`","target":"ja"}`, "same-origin")
		var res struct{ Translations map[string]string }
		json.Unmarshal(w.Body.Bytes(), &res)
		if w.Code != 200 || len(res.Translations) != 1 || res.Translations["good morning"] != "ja:good morning" {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if calls != 1 {
		t.Fatalf("translated %d times, want 1", calls)
	}

	long := newCode(strings.Repeat("long text ", 5))
	for _, c := range []struct {
		body, site string
		want       int
	}{
		{`{"code":"` + code + `","target":"ja"}`, "cross-site", 403},
		{`{"q":["anything"],"target":"ja"}`, "same-origin", 400},
		{`{"code":"` + code + `","target":"please"}`, "same-origin", 400},
		{`{"code":"not a code","target":"ja"}`, "same-origin", 404},
		{`{"code":"` + long + `","target":"ja"}`, "same-origin", 429},
	} {
		if w := post(c.body, c.site); w.Code != c.want {
			t.Errorf("%s from %s: got %d, want %d", c.body, c.site, w.Code, c.want)
		}
	}
	if calls != 1 {
		t.Errorf("a refused request was translated")
	}
}
