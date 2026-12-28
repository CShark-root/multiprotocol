package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpgrade0158(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "panel.db")
	now := time.Now().Truncate(time.Minute)
	// Build only the released schema, so no new defaults can leak into the fixture.
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	must(t, err)
	defer db.Close()
	_, err = db.ExecContext(ctx, "CREATE TABLE schema_migrations(version TEXT PRIMARY KEY, applied_at INTEGER NOT NULL)")
	must(t, err)
	entries, err := migrations.ReadDir("migrations")
	must(t, err)
	for _, entry := range entries {
		if entry.Name() > "0020_server_history.sql" {
			break
		}
		body, err := migrations.ReadFile("migrations/" + entry.Name())
		must(t, err)
		_, err = db.ExecContext(ctx, string(body))
		must(t, err)
		_, err = db.ExecContext(ctx, "INSERT INTO schema_migrations VALUES(?, ?)", strings.TrimSuffix(entry.Name(), ".sql"), now.Unix())
		must(t, err)
	}
	key, err := loadSecretCipher(path)
	must(t, err)
	old := &Store{db: db, cipher: key, quotaReached: make(chan struct{}, 1)}
	u, err := old.CreateUser(ctx, UserFields{Name: "qa", Enabled: true, ResetPeriod: "never", QuotaAction: "block"}, "old-token", "old-uuid", now)
	must(t, err)
	must(t, old.AddTraffic(ctx, map[int64]int64{u.ID: 12345}, now))
	must(t, old.SetSetting(ctx, "routing", map[string]string{"final": "direct"}))
	_, err = db.ExecContext(ctx, "INSERT INTO sub_fetches(user_id, at, app, ip) VALUES(?, ?, 'legacy', '127.0.0.1')", u.ID, now.Unix())
	must(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO server_history(node_id,minute,load_pct,restarted) VALUES(0,?,89,0)", now.Unix()/60)
	must(t, err)
	must(t, old.Close())

	for pass := range 2 {
		s, err := Open(ctx, path)
		must(t, err)
		t.Cleanup(func() { s.Close() })
		got, err := s.GetUserBySubToken(ctx, "old-token")
		must(t, err)
		if got.ID != u.ID || got.UUID != "old-uuid" || got.TrafficUsed != 12345 || !got.Enabled {
			t.Fatal("account or traffic changed")
		}
		var routing map[string]string
		ok, err := s.GetSetting(ctx, "routing", &routing)
		must(t, err)
		if !ok || routing["final"] != "direct" {
			t.Fatal("routing changed")
		}
		h, err := s.ServerHistory(ctx, 0, now.Unix(), now.Unix()+60, 60)
		must(t, err)
		if len(h) != 1 || h[0].CPU != nil || h[0].Load == nil || *h[0].Load != 89 {
			t.Fatal("legacy load misreported", h)
		}
		f, err := s.ListSubFetches(ctx, u.ID)
		must(t, err)
		last, err := s.LastSubFetches(ctx)
		must(t, err)
		if len(f) != pass+1 || f[pass].App != "legacy" || f[pass].Client != (DeviceInfo{}) || last[u.ID] != f[0] {
			t.Fatal("fetch history mismatch", f)
		}
		d, err := s.Devices(ctx, u.ID, now)
		must(t, err)
		if pass == 0 {
			if d.Limit != 0 || len(d.Devices) != 0 {
				t.Fatal("unexpected tracking data", d)
			}
			must(t, s.SetDeviceLimit(ctx, u.ID, 2))
			_, err = s.LogSubFetch(ctx, u.ID, "Happ", "127.0.0.1", "test-device", DeviceInfo{App: "Happ"}, now)
			must(t, err)
			d, err = s.Devices(ctx, u.ID, now)
			must(t, err)
			if len(d.Devices) != 1 {
				t.Fatal(d)
			}
			must(t, s.TrustDevice(ctx, u.ID, d.Devices[0].ID, true))
		} else if d.Limit != 2 || len(d.Devices) != 1 || !d.Devices[0].Trusted || !f[0].Client.Identified {
			t.Fatal("device state lost", d)
		}
		must(t, s.Close())
	}
}
