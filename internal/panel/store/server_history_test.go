package store

import (
	"path/filepath"
	"testing"
	"time"
)

// Simulate opening a restored pre-history database and ensure existing data survives.
func TestServerHistoryMigration(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "panel.db")
	s, err := Open(ctx, file)
	must(t, err)
	node, err := s.CreateNode(ctx, "edge", "edge.example", "token", time.Now())
	must(t, err)
	_, err = s.db.ExecContext(ctx, "DROP TRIGGER forget_server_history; DROP TABLE server_history; DELETE FROM schema_migrations WHERE version IN ('0020_server_history','0021_cpu_usage')")
	must(t, err)
	must(t, s.Close())
	s, err = Open(ctx, file)
	must(t, err)
	defer s.Close()
	got, err := s.GetNode(ctx, node.ID)
	must(t, err)
	if got.Name != node.Name {
		t.Fatal("lost node")
	}
	now := time.Now().Truncate(time.Minute)
	input := []ServerSample{{NodeID: node.ID, Uptime: 1000}}
	must(t, s.SaveServerSamples(ctx, now, input))
	must(t, s.DeleteNode(ctx, node.ID))
	must(t, s.SaveServerSamples(ctx, now, input))
	rows, err := s.ServerHistory(ctx, node.ID, now.Unix(), now.Unix()+60, 60)
	must(t, err)
	if len(rows) != 0 {
		t.Fatal("restored a deleted node's history")
	}
}

func TestServerHistoryAggregation(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	must(t, err)
	defer s.Close()
	base := time.Now().Truncate(time.Minute)
	put := func(i int, usage float64, uptime int64) {
		t.Helper()
		must(t, s.SaveServerSamples(ctx, base.Add(time.Duration(i)*time.Minute), []ServerSample{{Uptime: uptime, ServerMetrics: ServerMetrics{Memory: &usage}}}))
	}
	put(0, 40, 3000)
	put(1, 20, 3060)
	put(1, 60, 3061)
	put(7, 70, 200)
	report, err := s.UptimeHistory(ctx, 0, base.Unix()-60, base.Unix()+540)
	must(t, err)
	if report.Latest != base.Unix()+420 || report.Seconds != 200 || report.Missing != 6 || report.Restarts != 1 || report.Total != 3 || report.Events[1].Start != base.Unix()+120 || report.Events[1].End != base.Unix()+420 {
		t.Fatalf("uptime: %+v", report)
	}
	rows, err := s.ServerHistory(ctx, 0, base.Unix(), base.Unix()+540, 180)
	must(t, err)
	if len(rows) != 2 || rows[0].Count != 2 || *rows[0].Memory != 50 || rows[0].Load != nil || rows[1].Start != base.Unix()+360 || rows[1].Restarts != 1 {
		t.Fatalf("buckets %+v", rows)
	}
	must(t, s.SaveServerSamples(ctx, base.Add(30*24*time.Hour), nil))
	rows, err = s.ServerHistory(ctx, 0, base.Unix(), base.Unix()+540, 60)
	must(t, err)
	if len(rows) != 2 || rows[0].Start != base.Unix()+60 {
		t.Fatalf("retention %+v", rows)
	}
}

func TestServerHistoryCPUSeparateFromLoad(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	must(t, err)
	defer s.Close()
	now := time.Now().Truncate(time.Minute)
	load, cpu := 89.0, 18.0
	for i, value := range []*float64{nil, &cpu} {
		must(t, s.SaveServerSamples(ctx, now.Add(time.Duration(i)*time.Minute), []ServerSample{
			{ServerMetrics: ServerMetrics{Load: &load, CPU: value}},
		}))
	}
	rows, err := s.ServerHistory(ctx, 0, now.Unix(), now.Unix()+120, 60)
	must(t, err)
	if len(rows) != 2 || rows[0].CPU != nil || rows[1].CPU == nil || *rows[1].CPU != 18 || *rows[1].Load != 89 {
		t.Fatal("CPU and load history mixed")
	}
}
