package service

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"panel/internal/nodeproto"
	"panel/internal/panel/compile"
	"panel/internal/panel/store"
)

// Exercise the actual node sync path, without opening a public inbound.
func TestGroupNodeResync(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	nodes := NewNodes(db, nil, dir, slog.Default())
	node, key, err := nodes.Create(ctx, "test", "example.org")
	if err != nil {
		t.Fatal(err)
	}
	ib, err := db.CreateInbound(ctx, store.InboundFields{Remark: "test", NodeID: node.ID, Enabled: true, Protocol: "vmess", Transport: "tcp", Port: 23456}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	g, err := db.SaveAccessGroup(ctx, 0, "group", []int64{ib.ID})
	if err != nil {
		t.Fatal(err)
	}
	user, err := NewUsers(db, nil).Create(ctx, 0, UserInput{Name: "member", Enabled: true, GroupIDs: []int64{g.ID}})
	if err != nil {
		t.Fatal(err)
	}
	syncer := Syncer{nodes: nodes}
	poll := func() nodeproto.SyncResponse {
		resp, err := nodes.Sync(ctx, key, nodeproto.SyncRequest{XrayAPI: "127.0.0.1:19090", Fresh: true})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	poll()
	check := func(want bool) string {
		t.Helper()
		users, err := db.ListUsers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		err = syncer.applyNodes([]store.Node{node}, []store.Inbound{ib}, users, compile.DefaultRouting(), func(string) string { return "example.org" })
		if err != nil {
			t.Fatal(err)
		}
		got := poll()
		if got.Hash == "" || bytes.Contains(got.Configs["xray"], []byte(user.UUID)) != want {
			t.Fatalf("unexpected access, expected %v", want)
		}
		return got.Hash
	}
	before := check(true)
	if _, err = db.SaveAccessGroup(ctx, g.ID, g.Name, nil); err != nil {
		t.Fatal(err)
	}
	if check(false) == before {
		t.Fatal("revocation did not invalidate node config")
	}
	if _, err = db.SaveAccessGroup(ctx, g.ID, g.Name, []int64{ib.ID}); err != nil {
		t.Fatal(err)
	}
	check(true)
}
