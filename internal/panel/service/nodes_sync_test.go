package service

import (
	"errors"
	"log/slog"
	"panel/internal/nodeproto"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
	"path/filepath"
	"strconv"
	"testing"
)

func TestNodeRejoinAndCascadeDeletion(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n := NewNodes(db, NewEvents(db), dir, slog.Default())
	node, old, err := n.Create(ctx, "audit", "audit.example.org")
	if err != nil {
		t.Fatal(err)
	}
	req := nodeproto.SyncRequest{Fresh: true, XrayAPI: "127.0.0.1:12345"}
	if _, err := n.Sync(ctx, old, req); err != nil {
		t.Fatal(err)
	}
	if err := n.Command(ctx, node.ID, nodeproto.CmdRestartCores); err != nil {
		t.Fatal(err)
	}
	next, err := n.NewToken(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.Sync(ctx, old, req); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("old registration accepted", err)
	}
	list, err := n.List(ctx)
	if err != nil || len(list) != 1 || list[0].Online || !list[0].LastSeen.IsZero() || n.XrayAPI(node.ID) != "" {
		t.Fatal("stale node status", err)
	}
	resp, err := n.Sync(ctx, next, req)
	if err != nil || len(resp.Commands) != 0 {
		t.Fatal("stale command after registration", err)
	}
	rt := &Routing{store: db}
	st := routing.Defaults()
	st.Outbounds = []routing.CustomOutbound{{ID: "audit", Server: strconv.FormatInt(node.ID, 10)}}
	if err := db.SetSetting(ctx, routingKey, st); err != nil {
		t.Fatal(err)
	}
	if err := n.Delete(ctx, node.ID, rt); !errors.Is(err, ErrNodeInUse) {
		t.Fatal("cascade not protected", err)
	}
	if err := db.SetSetting(ctx, routingKey, routing.Defaults()); err != nil {
		t.Fatal(err)
	}
	if err := n.Delete(ctx, node.ID, rt); err != nil {
		t.Fatal(err)
	}
}

func TestNodeAPIChangeInvalidatesDesired(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n := NewNodes(db, nil, dir, slog.Default())
	node, token, err := n.Create(ctx, "node", "example.org")
	if err != nil {
		t.Fatal(err)
	}
	poll := func(api, hash, msg string) nodeproto.SyncResponse {
		resp, err := n.Sync(ctx, token, nodeproto.SyncRequest{XrayAPI: api, Fresh: true, Applied: hash, ApplyError: msg})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	const old = "127.0.0.1:1001"
	const next = "127.0.0.1:1002"
	publish := func(api string) { n.SetDesired(node.ID, api, false, map[string][]byte{"xray": []byte(api)}, nil, nil) }
	poll(old, "", "")
	publish(old)
	if got := poll(next, "", ""); got.Configs != nil || got.Hash != "" {
		t.Fatal("stale config", got)
	}
	publish(next)
	publish(old)
	resp := poll(next, "", "")
	if string(resp.Configs["xray"]) != next {
		t.Fatal("late compilation overwrote config")
	}
	poll(next, resp.Hash, "failed")
	list, err := n.List(ctx)
	if err != nil || len(list) != 1 || list[0].InSync {
		t.Fatal("false sync status", list, err)
	}
	poll(next, resp.Hash, "")
	list, err = n.List(ctx)
	if err != nil || len(list) != 1 || !list[0].InSync {
		t.Fatal("sync not acknowledged", list, err)
	}
	if list[0].Health == nil || list[0].Health.Cores == nil {
		t.Fatal("missing core metrics must serialize as an empty list")
	}
	for _, dns := range []bool{true, false} {
		req := nodeproto.SyncRequest{Fresh: true, XrayAPI: next, LocalDNS: dns}
		if got, err := n.Sync(ctx, token, req); err != nil || got.Configs != nil || got.Hash != "" {
			t.Fatal("stale config on DNS capability change", got, err)
		}
		config := func(enabled bool) map[string][]byte {
			m := map[string][]byte{"xray": []byte("legacy")}
			if enabled {
				m["localdns"] = []byte("{}")
				m["xray"] = []byte("resolver")
			}
			return m
		}
		n.SetDesired(node.ID, next, dns, config(dns), nil, nil)
		n.SetDesired(node.ID, next, !dns, config(!dns), nil, nil)
		got, err := n.Sync(ctx, token, req)
		if err != nil || (got.Configs["localdns"] != nil) != dns || string(got.Configs["xray"]) != string(config(dns)["xray"]) {
			t.Fatal("late config after agent upgrade or downgrade", got, err)
		}
	}
}
