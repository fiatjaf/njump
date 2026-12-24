package main

import (
	"net/http"
	"strings"
)

// cleanUserAgents trims the configured names and drops the empty ones, as an
// empty string is contained in every user-agent and would block everybody.
func cleanUserAgents(names []string) []string {
	cleaned := make([]string, 0, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			cleaned = append(cleaned, name)
		}
	}
	return cleaned
}

func isBlockedUserAgent(ua string) bool {
	ua = strings.ToLower(ua)
	for _, name := range s.BlockedUserAgents {
		if strings.Contains(ua, strings.ToLower(name)) {
			return true
		}
	}
	return false
}

func agentBlock(next http.HandlerFunc) http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// let them read robots.txt, which tells them to go away for good.
		// they are blocked here too because they don't all read it often, and
		// some (meta-webindexer) crawl hard until they do.
		if r.URL.Path != "/robots.txt" && isBlockedUserAgent(r.Header.Get("User-Agent")) {
			http.Error(w, "", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
