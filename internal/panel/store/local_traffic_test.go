package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalTrafficMidnightReplay(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	st, err := Open(ctx, filepath.Join(dir, "p.db"))
	must(t, err)
	defer st.Close()
	at := time.Date(2026, 1, 1, 23, 59, 50, 0, time.Local)
	u, err := st.CreateUser(ctx, UserFields{Name: "quota", Enabled: true}, "token", "uuid", at.Add(-time.Hour))
	must(t, err)
	l, err := st.LocalTraffic(ctx, dir)
	must(t, err)
	failed, cancel := context.WithCancel(ctx)
	cancel()
	for i, up := range []int64{100, 20} {
		if l.Record(failed, map[int64]TrafficAmount{u.ID: {Up: up}}, at.Add(time.Duration(i)*15*time.Second), i == 0) == nil {
			t.Fatal("expected cancelled write")
		}
	}
	must(t, st.ResetTraffic(ctx, u.ID, at.Add(10*time.Second)))
	l, err = st.LocalTraffic(ctx, dir)
	must(t, err)
	must(t, l.Record(ctx, map[int64]TrafficAmount{u.ID: {Down: 5}}, at.Add(90*time.Second), true))
	got, err := st.GetUser(ctx, u.ID)
	must(t, err)
	if got.TrafficUsed != 25 {
		t.Fatalf("charged %d", got.TrafficUsed)
	}
	days, err := st.TrafficByDay(ctx, u.ID, "2026-01-01")
	must(t, err)
	if len(days) != 2 || days[0].Bytes != 100 || days[1].Bytes != 25 {
		t.Fatalf("days %+v", days)
	}
	mins, err := st.TrafficByMinute(ctx, u.ID, at.Unix()-60, at.Unix()+120)
	must(t, err)
	if len(mins) != 2 || mins[0].Up != 100 || mins[1].Down != 5 {
		t.Fatalf("minutes %+v", mins)
	}
}

func TestLocalTrafficAfterFailure(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	st, err := Open(ctx, filepath.Join(dir, "p.db"))
	must(t, err)
	defer st.Close()
	now := time.Now()
	user, err := st.CreateUser(ctx, UserFields{Name: "one", Enabled: true}, "token", "uuid", now)
	must(t, err)
	log, err := st.LocalTraffic(ctx, dir)
	must(t, err)
	_, err = st.db.Exec(`CREATE TRIGGER fail_sample BEFORE UPDATE ON users BEGIN SELECT RAISE(ABORT,'disk error'); END`)
	must(t, err)
	if err = log.Record(ctx, map[int64]TrafficAmount{user.ID: {Up: 100}}, now, true); err == nil {
		t.Fatal("missing error")
	}
	saved, err := os.ReadFile(log.path)
	must(t, err)
	_, err = st.db.Exec("DROP TRIGGER fail_sample")
	must(t, err)
	log, err = st.LocalTraffic(ctx, dir)
	must(t, err)
	must(t, log.Record(ctx, map[int64]TrafficAmount{user.ID: {Down: 15}}, now, true))
	// Crash after commit, before removing the file.
	must(t, os.WriteFile(log.path, saved, 0600))
	log, err = st.LocalTraffic(ctx, dir)
	must(t, err)
	must(t, log.Record(ctx, nil, now, true))
	got, err := st.GetUser(ctx, user.ID)
	must(t, err)
	if got.TrafficUsed != 115 {
		t.Fatalf("traffic: %d", got.TrafficUsed)
	}
}
