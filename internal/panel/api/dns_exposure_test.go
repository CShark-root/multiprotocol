package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"panel/internal/panel/store"
)

func TestDNSProbeScope(t *testing.T) {
	old := dnsHTTP
	defer func() { dnsHTTP = old }()
	host := "abcdef12-a01.t.dnsleak.dev"
	dnsHTTP = &http.Client{Transport: dnsRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/new" {
			t.Fatal(req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"testId":"abcdef12","hostnames":["` + host + `"]}`))}, nil
	})}
	s := &server{dnsLimiter: newRateLimiter(12, time.Minute)}
	router := chi.NewRouter()
	router.Post("/start", s.dnsExposure)
	router.Get("/probe/{test}", s.dnsProbe)
	call := func(admin int64, method, path string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), adminKey, store.Admin{ID: admin})))
		if w.Code != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w
	}
	call(1, "POST", "/start", 200)
	call(2, "GET", "/probe/abcdef12", 404)
	w := call(1, "GET", "/probe/abcdef12", 200)
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") || !strings.Contains(w.Body.String(), host) {
		t.Fatal("missing sandbox or probe")
	}
	for _, host = range []string{"abcdef12-a01.example.org", "abcdef13-a01.t.dnsleak.dev"} {
		call(1, "POST", "/start", 502)
	}
}
