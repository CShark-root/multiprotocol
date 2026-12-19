package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestTrafficDaily(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.Local)
	a, _ := st.CreateUser(ctx, UserFields{Name: "a", Enabled: true}, "tokA", "uuid-a", now)
	b, _ := st.CreateUser(ctx, UserFields{Name: "b", Enabled: true}, "tokB", "uuid-b", now)

	yesterday := now.AddDate(0, 0, -1)
	must(t, st.AddTraffic(ctx, map[int64]int64{a.ID: 100}, yesterday))
	must(t, st.AddTraffic(ctx, map[int64]int64{a.ID: 10, b.ID: 5}, now))
	must(t, st.AddTraffic(ctx, map[int64]int64{a.ID: 1}, now))

	all, _ := st.TrafficByDay(ctx, 0, "2026-11-01")
	if len(all) != 2 || all[0] != (DayTraffic{"2026-11-03", 100}) || all[1] != (DayTraffic{"2026-11-04", 16}) {
		t.Fatalf("all: %+v", all)
	}
	onlyA, _ := st.TrafficByDay(ctx, a.ID, "2026-11-04")
	if len(onlyA) != 1 || onlyA[0].Bytes != 11 {
		t.Fatalf("a: %+v", onlyA)
	}
	u, _ := st.GetUser(ctx, a.ID)
	if u.TrafficUsed != 111 {
		t.Fatalf("used %d", u.TrafficUsed)
	}

	// A reset zeroes the counter but keeps the history.
	must(t, st.ResetTraffic(ctx, a.ID, now))
	u, _ = st.GetUser(ctx, a.ID)
	if after, _ := st.TrafficByDay(ctx, a.ID, "2026-11-01"); u.TrafficUsed != 0 || len(after) != 2 {
		t.Fatalf("after reset: %d %+v", u.TrafficUsed, after)
	}

	// Delayed reports for b must never charge a new account.
	must(t, st.DeleteUser(ctx, b.ID))
	if all, _ := st.TrafficByDay(ctx, 0, "2026-11-01"); all[1].Bytes != 16 {
		t.Fatalf("total after delete: %+v", all)
	}
	c, _ := st.CreateUser(ctx, UserFields{Name: "c", Enabled: true}, "tokC", "uuid-c", now)
	must(t, st.AddTraffic(ctx, map[int64]int64{b.ID: 42}, now))
	if got, _ := st.TrafficByDay(ctx, c.ID, "2000-01-01"); c.ID <= b.ID || len(got) != 0 {
		t.Fatalf("new id %d (b was %d) inherited %+v", c.ID, b.ID, got)
	}

	must(t, st.PruneTrafficDaily(ctx, "2026-11-04"))
	if left, _ := st.TrafficByDay(ctx, 0, "2000-01-01"); len(left) != 1 {
		t.Fatalf("after prune: %+v", left)
	}
}

func TestAmneziaTrafficCommit(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	must(t, err)
	defer st.Close()
	now := time.Now()
	u, err := st.CreateUser(ctx, UserFields{Name: "phone"}, "tok", "uuid", now)
	must(t, err)
	must(t, st.LinkAmnezia(ctx, "awg", "key", u.ID))
	links := []AmneziaLink{{Container: "awg", Key: "key", UserID: u.ID, Rx: 100, Tx: 5}}
	must(t, st.RecordAmneziaTraffic(ctx, links, now, true))
	links[0].Rx = 150
	_, err = st.db.Exec("CREATE TRIGGER fail_sample BEFORE INSERT ON traffic_minutes BEGIN SELECT RAISE(ABORT, 'failed sample'); END")
	must(t, err)
	if err := st.RecordAmneziaTraffic(ctx, links, now, true); err == nil {
		t.Fatal("expected write failure")
	}
	_, err = st.db.Exec("DROP TRIGGER fail_sample")
	must(t, err)
	must(t, st.RecordAmneziaTraffic(ctx, links, now, true))
	must(t, st.RecordAmneziaTraffic(ctx, links, now, true))
	got, err := st.GetUser(ctx, u.ID)
	must(t, err)
	if got.TrafficUsed != 50 {
		t.Fatalf("used %d, want 50", got.TrafficUsed)
	}
}

func TestNodeTrafficRetryAfterRestart(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "panel.db")
	st, err := Open(ctx, path)
	must(t, err)
	now := time.Now()
	user, err := st.CreateUser(ctx, UserFields{Name: "phone"}, "token", "uuid", now)
	must(t, err)
	node, err := st.CreateNode(ctx, "node", "example.org", "hash", now)
	must(t, err)
	amounts := map[int64]TrafficAmount{user.ID: {Down: 100}}
	accepted, err := st.RecordNodeTraffic(ctx, node.ID, "batch", amounts, now, true)
	must(t, err)
	if !accepted {
		t.Fatal("first report ignored")
	}
	must(t, st.Close())
	st, err = Open(ctx, path)
	must(t, err)
	defer st.Close()
	accepted, err = st.RecordNodeTraffic(ctx, node.ID, "batch", amounts, now, true)
	must(t, err)
	if accepted {
		t.Fatal("duplicate accepted")
	}
	for _, id := range []string{"next", "", ""} {
		accepted, err = st.RecordNodeTraffic(ctx, node.ID, id, amounts, now, true)
		must(t, err)
		if !accepted {
			t.Fatal("new or legacy batch dropped")
		}
	}
	got, err := st.GetUser(ctx, user.ID)
	must(t, err)
	if got.TrafficUsed != 400 {
		t.Fatalf("used %d", got.TrafficUsed)
	}
}

func TestTrafficMinutes(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 24, 12, 0, 30, 0, time.Local)
	u, _ := st.CreateUser(ctx, UserFields{Name: "minute", Enabled: true}, "token", "uuid", now)
	amounts := map[int64]TrafficAmount{u.ID: {Up: 20, Down: 100}}
	must(t, st.AddTrafficSample(ctx, amounts, now, false))
	end := now.Truncate(time.Minute).Add(time.Minute)
	if rows, err := st.TrafficByMinute(ctx, u.ID, 0, end.Unix()); err != nil || len(rows) != 0 {
		t.Fatalf("disabled detailed history wrote rows: %+v", rows)
	}
	must(t, st.AddTrafficSample(ctx, amounts, now, true))
	must(t, st.AddTrafficSample(ctx, map[int64]TrafficAmount{u.ID: {Up: 5, Down: 50}}, now.Add(20*time.Second), true))
	must(t, st.AddTrafficSample(ctx, amounts, end, true))
	rows, err := st.TrafficByMinute(ctx, u.ID, end.Unix()-60, end.Unix())
	must(t, err)
	if len(rows) != 1 || rows[0].Up != 25 || rows[0].Down != 150 {
		t.Fatalf("minute aggregation: %+v", rows)
	}
	must(t, st.PruneTrafficMinutes(ctx, now.Truncate(time.Minute).Unix()+1))
	if rows, err := st.TrafficByMinute(ctx, u.ID, 0, end.Unix()); err != nil || len(rows) != 0 {
		t.Fatalf("prune left rows: %+v", rows)
	}
}

func TestUserSpeedFields(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	f := UserFields{Name: "limited", Enabled: true, SpeedLimitMbps: 50, QuotaAction: "throttle", ThrottledSpeedMbps: 5}
	u, err := st.CreateUser(ctx, f, "token", "uuid", now)
	if err != nil {
		t.Fatal(err)
	}
	f.SpeedLimitMbps = 20
	f.ThrottledSpeedMbps = 2
	u, err = st.UpdateUser(ctx, u.ID, f, now)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetUser(ctx, u.ID)
	if err != nil || got.SpeedLimitMbps != 20 || got.QuotaAction != "throttle" || got.ThrottledSpeedMbps != 2 {
		t.Fatalf("speed fields: %+v, %v", got, err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
