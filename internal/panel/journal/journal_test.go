package journal

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"panel/internal/panel/store"
)

func TestJournalBurstRetention(t *testing.T) {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "burst.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := NewHub(st)
	for _, msg := range []string{"old", "keep", "latest"} {
		h.publish(store.LogEntry{TS: time.Now(), Source: "panel", Level: "error", Msg: msg})
	}
	// Drain immediately, without waiting for an hourly cleanup.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.run(ctx, 2)
	rows, err := st.QueryLogs(t.Context(), store.LogFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Msg != "latest" || rows[1].Msg != "keep" {
		t.Fatalf("unexpected retained logs: %+v", rows)
	}
}

func TestJournalRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	path := filepath.Join(t.TempDir(), "p.db")
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER broken BEFORE INSERT ON logs BEGIN SELECT RAISE(ABORT,'test'); END"); err != nil {
		t.Fatal(err)
	}
	h := NewHub(st)
	for range 501 {
		h.publish(store.LogEntry{TS: time.Now(), Source: "panel", Level: "info", Msg: "retry"})
	}
	done := make(chan struct{})
	go func() { h.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for len(h.in) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(h.in) > 0 {
		t.Fatal("queue blocked")
	}
	if _, err = db.Exec("DROP TRIGGER broken"); err != nil {
		t.Fatal(err)
	}
	for time.Now().Before(deadline) {
		var count int
		if err = db.QueryRow("SELECT count(*) FROM logs").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 501 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("failed batch was not retried")
}

func TestJournalUTF8(t *testing.T) {
	if !utf8.ValidString(clean("a" + strings.Repeat("я", maxMsgBytes))) {
		t.Fatal("truncated rune")
	}
}

func TestHandlerCapturesAndPersists(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub := NewHub(st)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { hub.Run(ctx); close(done) }()

	live, unsubscribe := hub.Subscribe()
	defer unsubscribe()

	log := slog.New(hub.Handler(slog.NewTextHandler(io.Discard, nil)))
	log.Debug("too chatty to keep")
	log.Info("panel started", "listen", ":443")
	log.With("source", "xray").Info("\x1b[33m2026/11/04 [Warning] core: something odd\x1b[0m")
	log.With("source", "sing-box").Info("ERROR inbound/tuic: handshake failed")

	var got []store.LogEntry
	for len(got) < 3 {
		select {
		case e := <-live:
			got = append(got, e)
		case <-time.After(2 * time.Second):
			t.Fatalf("live entries: %+v", got)
		}
	}
	if got[0].Source != "panel" || got[0].Fields["listen"] != ":443" {
		t.Errorf("panel entry: %+v", got[0])
	}
	if got[1].Source != "xray" || got[1].Level != "warn" || got[1].Msg[0] == '\x1b' {
		t.Errorf("xray entry (level from text, ANSI stripped): %+v", got[1])
	}
	if got[2].Level != "error" {
		t.Errorf("sing-box entry: %+v", got[2])
	}

	cancel()
	<-done // flushes the batch
	stored, err := st.QueryLogs(context.Background(), store.LogFilter{MinLevel: "warn"})
	if err != nil || len(stored) != 2 {
		t.Fatalf("warn+ entries in the database: %d %v", len(stored), err)
	}
	if found, _ := st.QueryLogs(context.Background(), store.LogFilter{Query: "handshake"}); len(found) != 1 {
		t.Fatalf("text search: %+v", found)
	}
	if found, _ := st.QueryLogs(context.Background(), store.LogFilter{Query: "100%_"}); len(found) != 0 {
		t.Fatal("LIKE wildcards in the query must be literal")
	}
}
