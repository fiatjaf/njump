package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// crawlers that are always disallowed in robots.txt, besides the ones in
// BLOCKED_USER_AGENTS
var robotsDisallowed = []string{
	"Amazonbot",
	"SemrushBot",
	"meta-externalagent",
	"DataForSeoBot",
	"dotbot",
	"MJ12bot",
	"PetalBot",
}

func renderRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "max-age=3600")
	fmt.Fprint(w, "\n")
	for _, name := range robotsDisallowed {
		fmt.Fprintf(w, "User-agent: %s\nDisallow: /\n\n", name)
	}
	for _, name := range s.BlockedUserAgents {
		if !slices.ContainsFunc(robotsDisallowed, func(d string) bool { return strings.EqualFold(d, name) }) {
			fmt.Fprintf(w, "User-agent: %s\nDisallow: /\n\n", name)
		}
	}
	fmt.Fprint(w, "User-agent: *\nAllow: /\nDisallow: /r/\n")
}
