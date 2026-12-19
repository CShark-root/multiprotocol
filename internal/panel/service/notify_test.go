package service

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"panel/internal/panel/backup"
	"path/filepath"
	"strings"
	"testing"

	"panel/internal/panel/store"
)

type telegramLoopback struct {
	target    *url.URL
	transport http.RoundTripper
}

func (l telegramLoopback) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = l.target.Scheme, l.target.Host
	return l.transport.RoundTrip(r)
}

func TestTelegramBackupLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	newNotifier := func() *Notifier { return NewNotifier(st, NewEvents(st), dir, "vm", slog.Default()) }
	n := newNotifier()
	defaults := n.Get(ctx)
	defaults.Events[0] = "changed"
	if n.Get(ctx).Events[0] == "changed" {
		t.Fatal("shared defaults")
	}
	const token = "123456789:AAEabcdefghijklmnopqrstuvwxyz0123456789"
	const password = "example-pass"
	for _, bad := range []TelegramSettings{{Control: true, Token: token, ChatID: -1}, {DailyBackup: true, BackupPassword: password}, {BackupPassword: "short"}} {
		if _, err = n.Save(ctx, 0, bad); err == nil {
			t.Fatal("invalid settings accepted")
		}
	}
	_, err = n.Save(ctx, 0, TelegramSettings{Token: token, ChatID: 42, DailyBackup: true, BackupPassword: password})
	if err != nil {
		t.Fatal(err)
	}
	uploads := make(chan []byte, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, h, e := r.FormFile("document")
		if e != nil {
			t.Error(e)
			w.WriteHeader(400)
			return
		}
		defer f.Close()
		if r.FormValue("chat_id") != "42" || !strings.HasSuffix(h.Filename, ".mpbk") {
			t.Error("wrong recipient or filename")
		}
		data, e := io.ReadAll(f)
		if e != nil {
			t.Error(e)
		}
		uploads <- data
		if len(uploads) == 1 {
			w.WriteHeader(403)
			io.WriteString(w, `{"ok":false,"description":"denied `+token+`"}`)
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	old := http.DefaultTransport
	http.DefaultTransport = telegramLoopback{target, old}
	defer func() { http.DefaultTransport = old }()
	n.dataDir = filepath.Join(dir, "missing")
	if n.BackupNow(ctx) == nil || n.Get(ctx).LastError == "" {
		t.Fatal("missing snapshot failure")
	}
	n = newNotifier()
	if n.backupNow(ctx, true) == nil || n.Get(ctx).LastError != "telegram: denied ***" {
		t.Fatal("delivery error or redaction")
	}
	if err = n.backupNow(ctx, true); err != nil {
		t.Fatal(err)
	}
	n = newNotifier()
	if err = n.backupNow(ctx, true); err != nil || len(uploads) != 2 || n.Get(ctx).LastError != "" || n.Get(ctx).LastBackup.IsZero() {
		t.Fatal("unexpected retry or status")
	}
	<-uploads
	data := <-uploads
	if !backup.IsEncrypted(data) {
		t.Fatal("plaintext")
	}
	raw, err := backup.Decrypt(data, password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = backup.Restore(bytes.NewReader(raw), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	changed, err := n.Save(ctx, 0, TelegramSettings{ChatID: 43})
	if err != nil || !changed.LastBackup.IsZero() {
		t.Fatal("stale status")
	}
}

func TestNotificationQueueBounded(t *testing.T) {
	n := &Notifier{pending: make(chan store.Event, 2)}
	for _, name := range []string{"first", "second", "third"} {
		n.enqueue(store.Event{Type: name})
	}
	if n.skipped.Load() != 1 || len(n.pending) != 2 || (<-n.pending).Type != "first" || (<-n.pending).Type != "second" {
		t.Fatal("notification queue lost ordering or overflow accounting")
	}
}

func TestNotifierSettings(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(ctx, filepath.Join(t.TempDir(), "p.db"))
	defer st.Close()
	n := NewNotifier(st, NewEvents(st), t.TempDir(), "vps", slog.Default())
	if _, err := n.Save(ctx, 0, TelegramSettings{Token: "nope"}); err == nil {
		t.Error("accepted a bad token")
	}
	token := "123456789:AAEabcdefghijklmnopqrstuvwxyz0123456789"
	if _, err := n.Save(ctx, 0, TelegramSettings{Token: token, DailyBackup: true}); err == nil {
		t.Error("daily backup needs a password")
	}
	got, err := n.Save(ctx, 0, TelegramSettings{Token: token, ChatID: 42, Events: []string{EventCoreDown, "made.up"}, BackupPassword: "long enough"})
	if err != nil || len(got.Events) != 1 {
		t.Fatalf("save: %+v %v", got, err)
	}
	// Empty secrets keep the saved ones.
	again, _ := n.Save(ctx, 0, TelegramSettings{Events: []string{EventCoreUp}})
	if again.Token != token || again.BackupPassword != "long enough" || again.ChatID != 42 {
		t.Fatalf("secrets lost: %+v", again)
	}
	text := eventText(store.Event{Type: EventLoginThrottle, Data: map[string]any{"ip": "198.51.100.7"}}, "")
	if !strings.Contains(text, "198.51.100.7") {
		t.Errorf("text: %s", text)
	}
}
