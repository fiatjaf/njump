package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kelseyhightower/envconfig"
)

func loadBlockedUserAgents(t *testing.T, value string) {
	t.Helper()
	t.Setenv("BLOCKED_USER_AGENTS", value)
	old := s.BlockedUserAgents
	t.Cleanup(func() { s.BlockedUserAgents = old })

	var settings Settings
	if err := envconfig.Process("", &settings); err != nil {
		t.Fatal(err)
	}
	s.BlockedUserAgents = cleanUserAgents(settings.BlockedUserAgents)
}

func statusFor(path, ua string) int {
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("User-Agent", ua)
	w := httptest.NewRecorder()
	agentBlock(func(w http.ResponseWriter, r *http.Request) {})(w, r)
	return w.Code
}

func robotsTxt() string {
	w := httptest.NewRecorder()
	renderRobots(w, httptest.NewRequest("GET", "/robots.txt", nil))
	return w.Body.String()
}

func TestAgentBlockDefault(t *testing.T) {
	loadBlockedUserAgents(t, "")
	for _, ua := range []string{"", "SemrushBot", "Lightpanda/1.0"} {
		if code := statusFor("/", ua); code != 200 {
			t.Errorf("%q got %d", ua, code)
		}
	}
	if n := strings.Count(robotsTxt(), "User-agent: "); n != len(robotsDisallowed)+1 {
		t.Errorf("unexpected robots.txt:\n%s", robotsTxt())
	}
}

func TestAgentBlockConfigured(t *testing.T) {
	loadBlockedUserAgents(t, " PerplexityBot, lightpanda,,DotBot")
	for ua, want := range map[string]int{
		"Mozilla/5.0 (compatible; PerplexityBot/1.0)": 403,
		"Lightpanda/1.0":    403,
		"Mozilla/5.0 (X11)": 200,
		"":                  200,
	} {
		if code := statusFor("/", ua); code != want {
			t.Errorf("%q got %d, want %d", ua, code, want)
		}
	}
	if code := statusFor("/robots.txt", "Lightpanda/1.0"); code != 200 {
		t.Errorf("robots.txt got %d", code)
	}

	robots := robotsTxt()
	for _, name := range []string{"PerplexityBot", "lightpanda", "dotbot"} {
		if !strings.Contains(robots, "User-agent: "+name+"\nDisallow: /\n") {
			t.Errorf("%s missing from robots.txt:\n%s", name, robots)
		}
	}
	if strings.Contains(robots, "DotBot") {
		t.Errorf("dotbot listed twice in robots.txt:\n%s", robots)
	}
}
