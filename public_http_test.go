package main

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestIsPublicAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"1.1.1.1":                true,
		"142.132.206.70":         true,
		"2606:4700:4700::1111":   true,
		"127.0.0.1":              false,
		"0.0.0.0":                false,
		"10.96.0.1":              false,
		"172.16.0.1":             false,
		"192.168.1.1":            false,
		"169.254.169.254":        false,
		"100.64.0.1":             false,
		"255.255.255.255":        false,
		"::":                     false,
		"::1":                    false,
		"::ffff:10.0.0.1":        false,
		"::ffff:169.254.169.254": false,
		"64:ff9b::a00:1":         false,
		"2002:a00:1::":           false,
		"fd00::1":                false,
		"fe80::1%eth0":           false,
	} {
		if got := isPublicAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("isPublicAddr(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestInternalAddressesAreNotFetched(t *testing.T) {
	hits := 0
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write([]byte("secret"))
	}))
	defer internal.Close()
	port := internal.URL[strings.LastIndex(internal.URL, ":"):]

	for _, host := range []string{"127.0.0.1", "localhost", "[::ffff:127.0.0.1]", "2130706433"} {
		src := "http://" + host + port + "/"

		rec := httptest.NewRecorder()
		proxy(rec, httptest.NewRequest("GET", "/njump/proxy/?src="+url.QueryEscape(src), nil))
		if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "secret") {
			t.Errorf("proxy to %s: got %d %q", src, rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("proxy to %s: failure sent with Cache-Control %q", src, cc)
		}

		if _, err := fetchImageFromURL(t.Context(), src); err == nil {
			t.Errorf("fetchImageFromURL(%s) didn't fail", src)
		}
	}
	if hits != 0 {
		t.Errorf("the internal server got %d requests", hits)
	}
}
