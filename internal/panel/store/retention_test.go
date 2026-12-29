package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A separate connection holds a WAL snapshot, like a slow backup. Use
// temporary synthetic rows only. Never checkpoint an installed database.
func TestRetentionWAL(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "retention.db")
	s, err := Open(ctx, file)
	must(t, err)
	defer s.Close()
	size := func() int64 {
		info, err := os.Stat(file + "-wal")
		must(t, err)
		return info.Size()
	}
	scalar := func(q string) int64 {
		var n int64
		must(t, s.db.QueryRowContext(ctx, q).Scan(&n))
		return n
	}
	reader, err := s.snapshots.BeginTx(ctx, nil)
	must(t, err)
	defer reader.Rollback()
	var seen int
	must(t, reader.QueryRowContext(ctx, "SELECT count(*) FROM logs").Scan(&seen))
	for range 8 {
		_, err = s.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<800)
   INSERT INTO logs(ts,level,source,msg) SELECT 0,'info','fixture',zeroblob(1800) FROM n`)
		must(t, err)
	}
	peak := size()
	if peak <= 8<<20 {
		t.Fatalf("fixture too small: %d", peak)
	}
	must(t, reader.QueryRowContext(ctx, "SELECT count(*) FROM logs").Scan(&seen))
	if seen != 0 || scalar("SELECT count(*) FROM logs") != 6400 {
		t.Fatal("reader isolation lost")
	}
	must(t, reader.Commit())
	start := time.Now()
	must(t, s.PruneLogs(ctx, time.Hour, 200_000, time.Now()))
	elapsed := time.Since(start)
	if scalar("SELECT count(*) FROM logs") != 0 {
		t.Fatal("expired logs survived")
	}
	free := scalar("PRAGMA freelist_count")
	if free == 0 {
		t.Fatal("no pages available for reuse")
	}
	// Give auto-checkpoint a small write to trigger it and another to reuse
	// the WAL. No manual checkpoint or VACUUM is necessary.
	for range 2 {
		must(t, s.InsertLogs(ctx, []LogEntry{{TS: time.Now(), Level: "info", Source: "fixture", Msg: "current"}}))
	}
	after := size()
	t.Logf("pinned WAL=%d KiB after=%d KiB reusable=%d KiB prune=%s", peak/1024, after/1024, free*scalar("PRAGMA page_size")/1024, elapsed)
	if after > 8<<20 {
		t.Fatalf("idle WAL still occupies %d bytes", after)
	}
	if scalar("SELECT count(*) FROM logs") != 2 {
		t.Fatal("lost logs during WAL reuse")
	}
}

func TestRetentionBoundaries(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "rows.db"))
	must(t, err)
	defer s.Close()
	now := time.Unix(1_800_000_000, 0)
	old := now.Add(-time.Hour)
	must(t, s.AddAudit(ctx, AuditEntry{Action: "fixture"}, old))
	_, err = s.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<3200)
 INSERT INTO logs(ts,level,source,msg) SELECT ?, 'info','fixture',i FROM n`, now.UnixMilli())
	must(t, err)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err = s.PruneLogs(cancelled, time.Hour, 3, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	// Failure in the second chunk leaves the first committed. A fresh sweep
	// must finish the work without removing any rows from the retained tail.
	_, err = s.db.ExecContext(ctx, `CREATE TRIGGER stop_prune BEFORE DELETE ON logs
		WHEN OLD.id=1500 BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	must(t, err)
	if err = s.PruneLogs(ctx, time.Hour, 3, now); err == nil {
		t.Fatal("expected interrupted cleanup")
	}
	var remaining int
	must(t, s.db.QueryRowContext(ctx, "SELECT count(*) FROM logs").Scan(&remaining))
	if remaining != 2200 {
		t.Fatalf("unexpected rows after interrupted cleanup: %d", remaining)
	}
	_, err = s.db.ExecContext(ctx, "DROP TRIGGER stop_prune")
	must(t, err)
	must(t, s.PruneLogs(ctx, time.Hour, 3, now))
	logs, err := s.QueryLogs(ctx, LogFilter{})
	must(t, err)
	if len(logs) != 3 || logs[2].Msg != "3198" {
		t.Fatal("wrong log tail")
	}
	for _, q := range []string{
		"INSERT INTO events(ts,type,severity) SELECT i,'fixture','info' FROM n",
		"INSERT INTO traffic_minutes(user_id,minute) SELECT 0,i FROM n",
		"INSERT INTO traffic_daily(user_id,day) SELECT i,CASE WHEN i<3200 THEN '2020-01-01' ELSE '2020-01-02' END FROM n",
	} {
		_, err = s.db.ExecContext(ctx, "WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<3200) "+q)
		must(t, err)
	}
	must(t, s.PruneEvents(ctx, time.Hour, time.Unix(6800, 0)))
	must(t, s.PruneTrafficMinutes(ctx, 3200))
	must(t, s.PruneTrafficDaily(ctx, "2020-01-02"))
	for _, q := range []string{"SELECT count(*) FROM events", "SELECT count(*) FROM traffic_minutes", "SELECT count(*) FROM traffic_daily", "SELECT count(*) FROM audit_log"} {
		var n int
		must(t, s.db.QueryRowContext(ctx, q).Scan(&n))
		if n != 1 {
			t.Fatalf("%s = %d", q, n)
		}
	}
}
