package service

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"panel/internal/panel/store"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeviceTelegram(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	n := NewNotifier(st, NewEvents(st), dir, "vm", slog.Default())
	sent := make(chan string, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Text string
			Chat int64 `json:"chat_id"`
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Chat != 42 || !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			t.Error("wrong request")
		}
		sent <- payload.Text
		io.WriteString(w, `{"ok":true,"result":{"message_id":7}}`)
	}))
	defer srv.Close()
	target, _ := url.Parse(srv.URL)
	old := http.DefaultTransport
	http.DefaultTransport = telegramLoopback{target, old}
	defer func() { http.DefaultTransport = old }()
	settings := TelegramSettings{ChatID: 42, Token: "123456789:AAEabcdefghijklmnopqrstuvwxyz0123456789"}
	ev := store.Event{Type: EventUserDevice, Data: map[string]any{"name": "test", "device": "iPhone <Happ>", "count": 2, "limit": 1, "over": true}}
	for _, enabled := range []bool{false, true} {
		if enabled {
			settings.Events = []string{EventUserDevice}
		}
		if _, err := n.Save(ctx, 0, settings); err != nil {
			t.Fatal(err)
		}
		n.onEvent(ctx, ev)
		if !enabled && len(sent) > 0 {
			t.Fatal("unexpected message")
		}
	}
	if len(sent) != 1 {
		t.Fatal("missing message")
	}
	msg := <-sent
	if !strings.Contains(msg, "iPhone &lt;Happ&gt;") || !strings.Contains(msg, "2 из 1") {
		t.Fatal(msg)
	}
}
