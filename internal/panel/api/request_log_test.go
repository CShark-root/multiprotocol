package api_test

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"panel/internal/panel/api"
)

func TestRequestLogPrivacy(t *testing.T) {
	var out bytes.Buffer
	h := api.New(api.Deps{BasePath: base, Web: fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}, Logger: slog.New(slog.NewTextHandler(&out, nil))})
	for _, tc := range []struct {
		method, path string
		status       int
		pattern      string
	}{
		{"GET", "/api/health", 200, ""},
		{"GET", "/api/v1/users/private-value/links", 401, "/api/v1/users/{id}/links"},
		{"GET", "/api/unregistered/private-value", 404, "/api/*"},
		{"POST", "/api/v1/users/private-value/extend", 415, "/api/*"},
	} {
		out.Reset()
		req := httptest.NewRequest(tc.method, "/"+base+tc.path+"?key=private-query", nil)
		req.Header.Set("Authorization", "Bearer private-header")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected status or cache policy: %d", w.Code)
		}
		entry := out.String()
		if strings.Contains(entry, base) || strings.Contains(entry, "private-") {
			t.Fatal("request log included private content")
		}
		if tc.pattern == "" && entry != "" || tc.pattern != "" && !strings.Contains(entry, " path="+tc.pattern+" ") {
			t.Fatalf("expected log pattern %q", tc.pattern)
		}
	}
}
