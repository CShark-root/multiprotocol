package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"panel/internal/nodeproto"

	"panel/internal/nethelper"
	"panel/internal/panel/compile"
	"panel/internal/panel/geo"
	"panel/internal/panel/store"
)

func TestLocalDNSRejectedConfig(t *testing.T) {
	s := &Syncer{apiAddr: "127.0.0.1:32001"}
	defer s.localDNS.Close()
	rt := compile.DefaultRouting()
	rt.DNS.Local = true
	rt.DNS.Deny = []string{"blocked.test"}
	// No certificate. Compilation must stop before applying any changes.
	ibs := []store.Inbound{{ID: 1, Protocol: "masque", Enabled: true, Port: 443}}
	if err := s.applyLocal(t.Context(), ibs, nil, rt); err == nil || s.DNSStats().Active {
		t.Fatal("invalid configuration activated local DNS", err)
	}
	if _, err := s.localDNS.Configure(rt.DNS, geo.Site{}); err != nil {
		t.Fatal(err)
	}
	rt.DNS.Deny = []string{"changed.test"}
	if err := s.applyLocal(t.Context(), ibs, nil, rt); err == nil ||
		s.InspectDNS("blocked.test") != "deny" || s.InspectDNS("changed.test") != "pass" {
		t.Fatal("failed compilation changed active DNS rules", err)
	}
}

type testHopSetter func(context.Context, []nethelper.Hop) error

func (f testHopSetter) SetHops(ctx context.Context, hops []nethelper.Hop) error {
	return f(ctx, hops)
}

func TestApplyHopsIgnoresShutdown(t *testing.T) {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	s := &Syncer{events: NewEvents(st), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s.hops = testHopSetter(func(ctx context.Context, _ []nethelper.Hop) error {
		cancel(errors.New("terminated signal received"))
		return &url.Error{Op: "Put", URL: "http://helper/hops", Err: context.Cause(ctx)}
	})
	s.applyHops(ctx, nil)
	if s.hopErr != "" {
		t.Fatalf("shutdown was treated as a port hopping failure: %s", s.hopErr)
	}

	helperErr := errors.New("nft: cannot apply rules")
	s.hops = testHopSetter(func(context.Context, []nethelper.Hop) error { return helperErr })
	s.applyHops(t.Context(), nil)
	events, err := st.ListEvents(t.Context(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Type != EventHopFailed || events[0].Data["error"] != helperErr.Error() {
		t.Fatalf("expected a warning for the helper failure, got %+v", events)
	}
}

func TestCommandRequiresReceipt(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	token, hash := newToken()
	node, err := st.CreateNode(ctx, "remote", "example.org", hash, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	newPanel := func() *Nodes { return NewNodes(st, NewEvents(st), dir, slog.Default()) }
	panel := newPanel()
	for _, cmd := range []string{nodeproto.CmdRestartCores, nodeproto.CmdRestartCores, nodeproto.CmdUpdateAgent} {
		if err := panel.Command(ctx, node.ID, cmd); err != nil {
			t.Fatal(err)
		}
	}
	poll := func(ack string) nodeproto.SyncResponse {
		resp, err := panel.Sync(ctx, token, nodeproto.SyncRequest{Fresh: true, CommandReceipts: true, CommandAck: ack})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	first := poll("")
	panel = newPanel()
	retry := poll("obsolete")
	if first.CommandID == "" || retry.CommandID != first.CommandID || len(retry.Commands) != 1 || retry.Commands[0] != nodeproto.CmdRestartCores {
		t.Fatal("lost command after restart")
	}
	next := poll(first.CommandID)
	if next.CommandID == "" || next.CommandID == first.CommandID || len(next.Commands) != 1 || next.Commands[0] != nodeproto.CmdUpdateAgent {
		t.Fatal("incorrect command order")
	}
	if len(poll(next.CommandID).Commands) != 0 {
		t.Fatal("acknowledged command repeated")
	}
}

func TestNodeCompileFailureIsolated(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	events := NewEvents(st)
	nodes := NewNodes(st, events, dir, slog.Default())
	s := NewSyncer(st, nil, events, "", slog.Default())
	s.SetNodes(nodes)
	create := func(name string) int64 {
		node, err := st.CreateNode(ctx, name, name+".example.org", name, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		nodes.state(node.ID).xrayAPI = "127.0.0.1:12345"
		return node.ID
	}
	bad, good := create("broken"), create("healthy")
	ib, err := st.CreateInbound(ctx, store.InboundFields{NodeID: bad, Protocol: "vless-sb", Enabled: true, Port: 443}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s.sync(ctx)
	if _, msg := s.Status(); !strings.Contains(msg, "broken") || !strings.Contains(msg, "SNI") {
		t.Fatalf("unexpected sync status %q", msg)
	}
	if nodes.state(bad).ready || !nodes.state(good).ready {
		t.Fatal("broken config published or healthy node skipped")
	}
	if err := st.DeleteInbound(ctx, ib.ID); err != nil {
		t.Fatal(err)
	}
	s.sync(ctx)
	if _, msg := s.Status(); msg != "" || !nodes.state(bad).ready {
		t.Fatalf("node did not recover: %s", msg)
	}
}

func TestRemoteOnlySync(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	token, hash := newToken()
	_, err = st.CreateNode(ctx, "remote", "example.org", hash, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	events := NewEvents(st)
	nodes := NewNodes(st, events, dir, slog.Default())
	s := NewSyncer(st, nil, events, "", slog.Default())
	s.SetNodes(nodes)
	nodes.SetChanged(s.Trigger)
	req := nodeproto.SyncRequest{Fresh: true, XrayAPI: "127.0.0.1:12345"}
	if _, err := nodes.Sync(ctx, token, req); err != nil {
		t.Fatal(err)
	}
	s.sync(ctx)
	resp, err := nodes.Sync(ctx, token, req)
	if err != nil || len(resp.Configs) == 0 {
		t.Fatalf("remote configs missing: %v", err)
	}
}

func TestRecordUserChanges(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	s := &Syncer{store: st, events: NewEvents(st)}
	u := store.User{ID: 1, Name: "phone"}
	types := func() []string {
		ev, _ := st.ListEvents(ctx, 0, 10)
		var out []string
		for _, e := range ev {
			out = append(out, e.Type)
		}
		return out
	}

	s.recordUserChanges(ctx, []store.User{u}, map[int64]Status{1: StatusLimited})
	if got := types(); len(got) != 0 {
		t.Fatalf("the first sync only learns the state, got %v", got)
	}
	s.recordUserChanges(ctx, []store.User{u}, map[int64]Status{1: StatusLimited})
	s.recordUserChanges(ctx, []store.User{u}, map[int64]Status{1: StatusActive})
	s.recordUserChanges(ctx, []store.User{u}, map[int64]Status{1: StatusExpired})
	s.recordUserChanges(ctx, []store.User{u}, map[int64]Status{1: StatusDisabled}) // admin action: audit, not an event
	got := types()
	want := []string{EventUserExpired, EventUserRestored} // newest first
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("events %v, want %v", got, want)
	}
}
