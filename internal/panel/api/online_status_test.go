package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"panel/internal/agent"
	"panel/internal/panel/service"
	"panel/internal/panel/store"
)

type onlineStatusAdapter struct {
	agent.Adapter
	fail bool
}

func TestRemoteOnlinePartialRecovery(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	nodes := service.NewNodes(db, nil, dir, slog.Default())
	node, token, err := nodes.Create(ctx, "remote", "example.org")
	if err != nil {
		t.Fatal(err)
	}
	s := &server{
		Deps:        Deps{Nodes: nodes, Logger: slog.Default()},
		onlineCache: &onlineCache{},
	}
	report := func(snapshot string) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/sync", strings.NewReader(`{"fresh":true,"xrayApi":"127.0.0.1:12345",`+snapshot+`}`))
		r.Header.Set("Authorization", "Bearer "+token)
		s.nodeSync(w, r, node)
		if w.Code != 200 {
			t.Fatalf("sync failed: %d %s", w.Code, w.Body)
		}
	}
	check := func(partial bool, users int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.online(w, httptest.NewRequest("GET", "/online?status=1", nil))
		var got struct {
			Partial bool        `json:"partial"`
			Entries []onlineDTO `json:"entries"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Partial != partial || len(got.Entries) != users {
			t.Fatalf("wrong aggregated status: %s", w.Body)
		}
	}
	report(`"online":{},"onlinePartial":true`)
	check(true, 0)
	report(`"online":{"u7":{"email":"u7","connections":1}},"onlinePartial":true`)
	check(true, 0) // The cached flag and entries must belong to the same snapshot.
	s.onlineCache.at = time.Time{}
	check(true, 1)
	list, err := nodes.List(ctx)
	if err != nil || len(list) != 1 || !list[0].OnlinePartial || list[0].Users != 1 {
		t.Fatal("missing per-node status", err)
	}
	report(`"online":{}`) // No optional field on recovery or a legacy agent.
	s.onlineCache.at = time.Time{}
	check(false, 0)
}

func (*onlineStatusAdapter) Name() string { return "test" }

func (a *onlineStatusAdapter) Online(context.Context) ([]agent.OnlineEntry, error) {
	if a.fail {
		return nil, errors.New("private diagnostic")
	}
	return []agent.OnlineEntry{{Email: "u12", Connections: 1}}, nil
}

func TestOnlinePartialRecovery(t *testing.T) {
	failing := &onlineStatusAdapter{fail: true}
	s := &server{
		Deps: Deps{
			Agent:  agent.New(failing, &onlineStatusAdapter{}),
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		},
		onlineCache: &onlineCache{},
	}
	get := func(url string) string {
		t.Helper()
		w := httptest.NewRecorder()
		s.online(w, httptest.NewRequest("GET", url, nil))
		if w.Code != 200 || strings.Contains(w.Body.String(), "private diagnostic") {
			t.Fatalf("unexpected response %d: %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	var old []onlineDTO
	if err := json.Unmarshal([]byte(get("/online")), &old); err != nil || len(old) != 1 || old[0].UserID != 12 {
		t.Fatalf("legacy response: %v, %v", old, err)
	}
	check := func(partial bool, entries int) {
		t.Helper()
		var got struct {
			Partial *bool       `json:"partial"`
			Entries []onlineDTO `json:"entries"`
		}
		body := get("/online?status=1")
		if err := json.Unmarshal([]byte(body), &got); err != nil || got.Partial == nil || *got.Partial != partial || len(got.Entries) != entries {
			t.Fatalf("unexpected status: %s", body)
		}
	}
	failing.fail = false
	check(true, 1) // Cached partial response includes the successful adapter.
	s.onlineCache.at = time.Time{}
	check(false, 1)
	s.Agent = agent.New(&onlineStatusAdapter{fail: true})
	s.onlineCache.at = time.Time{}
	check(true, 0)
	check(true, 0)
}
