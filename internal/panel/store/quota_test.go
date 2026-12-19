package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestQuotaSignalAfterCommit(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	must(t, err)
	defer s.Close()
	now := time.Now()
	u, err := s.CreateUser(ctx, UserFields{Name: "quota", Enabled: true, TrafficLimit: 100}, "token", "uuid", now)
	must(t, err)
	node, err := s.CreateNode(ctx, "node", "example.org", "hash", now)
	must(t, err)
	check := func(want bool) {
		t.Helper()
		select {
		case <-s.QuotaReached():
			if !want {
				t.Fatal("unexpected quota signal")
			}
		default:
			if want {
				t.Fatal("missing quota signal")
			}
		}
	}
	must(t, s.AddTraffic(ctx, map[int64]int64{u.ID: 99}, now))
	check(false)
	_, err = s.db.Exec("CREATE TRIGGER fail_day BEFORE INSERT ON traffic_daily BEGIN SELECT RAISE(ABORT,'write failed'); END")
	must(t, err)
	charge := func() (bool, error) {
		return s.RecordNodeTraffic(ctx, node.ID, "batch", map[int64]TrafficAmount{u.ID: {Down: 1}}, now, true)
	}
	if accepted, err := charge(); accepted || err == nil {
		t.Fatal("expected rollback")
	}
	check(false)
	_, err = s.db.Exec("DROP TRIGGER fail_day")
	must(t, err)
	if accepted, err := charge(); !accepted || err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	check(true)
	if accepted, err := charge(); accepted || err != nil {
		t.Fatalf("replayed batch: %v", err)
	}
	check(false)
	must(t, s.AddTraffic(ctx, map[int64]int64{u.ID: 1}, now))
	check(false)
	must(t, s.ResetTraffic(ctx, u.ID, now))
	local, err := s.LocalTraffic(ctx, t.TempDir())
	must(t, err)
	must(t, local.Record(ctx, map[int64]TrafficAmount{u.ID: {Up: 101}}, now, false))
	check(true)
}

func TestQuotaBoundary(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "p.db"))
	must(t, err)
	defer s.Close()
	now := time.Date(2026, 12, 1, 0, 0, 5, 0, time.Local)
	before := now.Add(-time.Minute)
	u, err := s.CreateUser(ctx, UserFields{Name: "a", ResetPeriod: "month", Enabled: true, TrafficLimit: 100, QuotaAction: "throttle", SpeedLimitMbps: 2, ThrottledSpeedMbps: 5}, "tok", "uuid", before)
	must(t, err)
	must(t, s.AddTraffic(ctx, map[int64]int64{u.ID: 120}, before))
	must(t, s.AddTraffic(ctx, map[int64]int64{u.ID: 7}, now))
	must(t, s.SaveAmneziaClient(ctx, "awg", "peer", u.ID, "vpn://one", now))
	if err = s.SaveAmneziaClient(ctx, "awg", "peer", u.ID, "vpn://two", now); err == nil {
		t.Fatal("duplicate peer accepted")
	}
	got, err := s.GetUser(ctx, u.ID)
	must(t, err)
	if got.AmneziaKey != "vpn://one" || got.EffectiveSpeedMbps() != 2 || got.ThrottledSpeedMbps != 5 || got.QuotaAction != "throttle" {
		t.Fatalf("key or quota changed: %+v", got)
	}
	start := now.Add(-5 * time.Second)
	used, changed, err := s.RollTrafficPeriod(ctx, u, start, now)
	must(t, err)
	if !changed || used != 7 {
		t.Fatalf("first sample lost: %d", used)
	}
	rolled, err := s.GetUser(ctx, u.ID)
	must(t, err)
	if !rolled.LastResetAt.Equal(start) {
		t.Fatal("late samples from this period would be skipped")
	}
	must(t, s.ResetTraffic(ctx, u.ID, now))
	_, changed, err = s.RollTrafficPeriod(ctx, u, start, now)
	must(t, err)
	if changed {
		t.Fatal("overwrote manual reset")
	}
}
