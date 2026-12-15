package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.uber.org/zap"
)

// TestContentSecurityPolicy asserts every HTTP route sends the locked-down CSP and no HSTS.
func TestContentSecurityPolicy(t *testing.T) {
	h := newHealthHandler(zap.NewNop().Sugar(), http.NotFoundHandler(), http.NotFoundHandler())
	for _, path := range []string{"/", "/health", "/ready", "/robots.txt"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://be.etu.example.com"+path, nil))
		if got := rec.Header().Get("Content-Security-Policy"); got != csp {
			t.Errorf("%s: Content-Security-Policy = %q, want %q", path, got, csp)
		}
		if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
			t.Errorf("%s: Strict-Transport-Security = %q, want empty", path, got)
		}
	}
}
