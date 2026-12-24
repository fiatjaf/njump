package main

import (
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"unicode/utf8"

	"github.com/translated/lara-go/lara"
)

// hard caps on a single request, the same as in static/translate.js
const (
	translateMaxChars    = 5000
	translateMaxSegments = 128
)

var (
	laraOnce       sync.Once
	laraTranslator *lara.Translator
)

// laraClient lazily builds the Lara translator from the configured credentials.
func laraClient() *lara.Translator {
	laraOnce.Do(func() {
		creds := lara.NewCredentials(s.LaraAccessKeyID, s.LaraAccessKeySecret)
		laraTranslator = lara.NewTranslator(creds, nil)
	})
	return laraTranslator
}

// translateConfigured reports whether a translation backend has been set up.
// The translate link is only shown (and the endpoint only works) when it is.
func translateConfigured() bool {
	return s.LaraAccessKeyID != "" && s.LaraAccessKeySecret != ""
}

// translateProxy translates the pieces of text of a post body through Lara. Going
// through the server keeps the API credentials out of the client and avoids CORS,
// so the browser only ever talks to njump's own origin. Lara auto-detects the
// source language.
func translateProxy(w http.ResponseWriter, r *http.Request) {
	if !translateConfigured() {
		http.Error(w, "translation not configured", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Q      []string `json:"q"`
		Target string   `json:"target"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if len(req.Q) == 0 || req.Target == "" {
		http.Error(w, "missing q or target", http.StatusBadRequest)
		return
	}
	chars := 0
	for _, q := range req.Q {
		chars += utf8.RuneCountInString(q)
	}
	if len(req.Q) > translateMaxSegments || chars > translateMaxChars {
		http.Error(w, "text is too long", http.StatusRequestEntityTooLarge)
		return
	}

	// empty source => Lara auto-detects the language.
	result, err := laraClient().Translate(req.Q, "", req.Target, lara.TranslateOptions{ContentType: "text/plain"})
	if err != nil {
		log.Warn().Err(err).Msg("translation failed")
		http.Error(w, "translation service unavailable", http.StatusBadGateway)
		return
	}

	if len(result.Translation.Strings) != len(req.Q) {
		log.Warn().Int("sent", len(req.Q)).Int("received", len(result.Translation.Strings)).Msg("unexpected translation result")
		http.Error(w, "translation service unavailable", http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "max-age=86400")
	json.NewEncoder(w).Encode(map[string]any{
		"translatedText":   result.Translation.Strings,
		"detectedLanguage": result.SourceLanguage,
	})
}
