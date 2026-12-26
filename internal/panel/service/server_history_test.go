package service

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"panel/internal/agent"
	"panel/internal/panel/store"
)

func TestServerHistorySkipsStaleReports(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	base := time.Now().Truncate(time.Minute)
	n, err := db.CreateNode(ctx, "edge", "edge.example", "hash", base)
	if err != nil {
		t.Fatal(err)
	}
	nodes := NewNodes(db, nil, dir, slog.Default())
	now := base
	nodes.now = func() time.Time { return now }
	s := nodes.state(n.ID)
	s.seen = base.Add(-time.Second)
	s.health.System = agent.SystemInfo{CPUs: 2, Load1: 3, MemAvailable: 10, MemTotal: 40, DiskTotal: 50, DiskFree: 51}
	last := nodes.collectServerHistory(ctx, false, time.Time{})
	now = now.Add(time.Minute)
	last = nodes.collectServerHistory(ctx, false, last)
	now = now.Add(time.Minute)
	s.seen = now
	s.health.System.NetIface = "eth0"
	nodes.collectServerHistory(ctx, false, last)
	rows, err := db.ServerHistory(ctx, n.ID, base.Unix(), now.Unix()+60, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || *rows[0].Load != 150 || *rows[0].Memory != 75 || rows[0].RX != nil || rows[0].Disk != nil || *rows[1].RX != 0 || rows[1].Start != now.Unix() {
		t.Fatalf("samples %+v", rows)
	}
}
