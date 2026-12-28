package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIntegrationOutbox(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	must(t, err)
	defer s.Close()
	url := "https://example.org/privateHookPath"
	hook, err := s.CreateWebhook(ctx, Webhook{Name: "events", Host: "example.org", Events: []string{"user.created", "user.deleted", "user.expired", "node.down"}}, url)
	must(t, err)
	var encrypted string
	must(t, s.db.QueryRow("SELECT destination FROM webhooks").Scan(&encrypted))
	if strings.Contains(encrypted, "privateHookPath") || strings.Contains(encrypted, hook.Secret) {
		t.Fatal("plaintext endpoint")
	}
	u, err := s.CreateUser(ctx, UserFields{Name: "test", Enabled: true, QuotaAction: "block", ResetPeriod: "none"}, "key", "id", time.Now())
	must(t, err)
	now := time.Now().Add(time.Second)
	d, err := s.NextWebhook(ctx, now)
	must(t, err)
	if d.Event.UserID != u.ID || d.Event.Type != "user.created" || d.Secret != hook.Secret || d.URL != url {
		t.Fatal("invalid created event")
	}
	must(t, s.FinishWebhook(ctx, d, 503, now, time.Minute))
	if _, err = s.NextWebhook(ctx, now.Add(time.Second)); !errors.Is(err, ErrNotFound) {
		t.Fatal("retried too soon")
	}
	again, err := s.NextWebhook(ctx, now.Add(time.Minute))
	must(t, err)
	if again.Event.ID != d.Event.ID || again.Attempts != 1 {
		t.Fatal("wrong delivery ID or attempts")
	}
	must(t, s.FinishWebhook(ctx, again, 204, now.Add(time.Minute), 0))
	must(t, s.AddEvent(ctx, Event{TS: now, Type: "user.limited", Severity: "warning", UserID: u.ID}))
	if _, err = s.NextWebhook(ctx, now); !errors.Is(err, ErrNotFound) {
		t.Fatal("unsubscribed type")
	}
	must(t, s.AddEvent(ctx, Event{TS: now, Type: "user.expired", Severity: "warning", UserID: u.ID}))
	item, err := s.NextWebhook(ctx, now)
	must(t, err)
	if item.Event.Type != "user.expired" {
		t.Fatal(item.Event.Type)
	}
	must(t, s.FinishWebhook(ctx, item, 200, now, 0))
	must(t, s.AddEvent(ctx, Event{TS: now, Type: "node.down", Severity: "danger", Data: map[string]any{"node": "ABC", "ignored": "sensitive"}}))
	node, err := s.NextWebhook(ctx, now)
	must(t, err)
	if node.Event.Node != "ABC" || node.Event.Type != "node.down" || node.Event.UserID != 0 {
		t.Fatal("missing node name")
	}
	_, err = s.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<550)
 INSERT INTO webhook_queue(webhook_id,type) SELECT ?,'user.created' FROM n`, hook.ID)
	must(t, err)
	_, err = s.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<520)
 INSERT INTO integration_usage(token_id,ts,ip,method,path,status) SELECT 1,1,'','GET','',200 FROM n`)
	must(t, err)
	info, err := s.Integrations(ctx)
	must(t, err)
	if info.Webhooks[0].Pending != 512 || len(info.Usage) != 100 {
		t.Fatal("wrong delivery or usage cap")
	}
	var stored int
	must(t, s.db.QueryRow("SELECT count(*) FROM integration_usage").Scan(&stored))
	if stored != 500 {
		t.Fatal(stored)
	}
	_, err = s.CreateAPIToken(ctx, APIToken{Name: "existing", Scopes: []string{"users:read"}})
	must(t, err)
	must(t, s.ClearRestoredRuntime(ctx))
	info, err = s.Integrations(ctx)
	must(t, err)
	if len(info.Webhooks) != 0 || len(info.Tokens) != 0 {
		t.Fatal("restored live integration")
	}
	must(t, s.db.QueryRow("SELECT count(*) FROM webhook_queue").Scan(&stored))
	if stored != 0 {
		t.Fatal("stale queue")
	}
}

func TestIntegrationRestore020(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "panel.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer db.Close()
	_, err = db.ExecContext(ctx, "CREATE TABLE schema_migrations(version TEXT PRIMARY KEY, applied_at INTEGER NOT NULL)")
	must(t, err)
	entries, err := migrations.ReadDir("migrations")
	must(t, err)
	for _, entry := range entries {
		if entry.Name() > "0022_subscription_devices.sql" {
			break
		}
		sqlText, err := migrations.ReadFile("migrations/" + entry.Name())
		must(t, err)
		_, err = db.ExecContext(ctx, string(sqlText))
		must(t, err)
		_, err = db.ExecContext(ctx, "INSERT INTO schema_migrations VALUES(?,0)", strings.TrimSuffix(entry.Name(), ".sql"))
		must(t, err)
	}
	must(t, db.Close())
	// The backup validator opens the staged copy before clearing runtime state.
	st, err := Open(ctx, path)
	must(t, err)
	defer st.Close()
	must(t, st.ClearRestoredRuntime(ctx))
	info, err := st.Integrations(ctx)
	must(t, err)
	if len(info.Tokens) != 0 || len(info.Webhooks) != 0 {
		t.Fatal("unexpected integration")
	}
}
