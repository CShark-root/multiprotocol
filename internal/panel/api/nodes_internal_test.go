package api

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"panel/internal/panel/service"
	"panel/internal/panel/store"
)

func TestNodeSyncAuthorization(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	nodes := service.NewNodes(st, service.NewEvents(st), dir, slog.Default())
	n, token, err := nodes.Create(ctx, "node", "example.org")
	if err != nil {
		t.Fatal(err)
	}
	s := &server{Deps: Deps{Nodes: nodes, Logger: slog.Default()}, nodeLimiter: newRateLimiter(2, time.Minute)}
	poll := func(key, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/sync", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		s.nodeAuth(s.nodeSync)(w, req)
		if w.Code != want {
			t.Fatalf("status %d, want %d", w.Code, want)
		}
	}
	poll(token, `{"xrayApi":"0.0.0.0:1000","fresh":true}`, 400)
	poll(token, `{"xrayApi":"127.0.0.1:1000","traffic":[{"up":-1}]}`, 400)
	const body = `{"xrayApi":"127.0.0.1:1000","fresh":true}`
	nodes.SetChanged(func() {
		nodes.SetChanged(func() {})
		token, err = nodes.NewToken(ctx, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		nodes.SetDesired(n.ID, nodes.XrayAPI(n.ID), nodes.SupportsDNS(n.ID), map[string][]byte{"xray": []byte("new")}, nil, nil)
	})
	poll(token, body, 404)
	for range 3 {
		poll(token, body, 200)
	}
	for range 2 {
		poll("invalid", body, 404)
	}
	poll(token, body, 404)
}
