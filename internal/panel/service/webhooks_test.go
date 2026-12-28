package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"panel/internal/panel/store"
)

type captureHook func(*http.Request) (*http.Response, error)

func (f captureHook) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestWebhookSignature(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	issued, err := st.CreateWebhook(ctx, store.Webhook{Name: "check", Host: "example.org", Events: []string{"core.up"}}, "https://example.org/hook")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Second)
	if err := st.AddEvent(ctx, store.Event{Type: "core.up", Severity: "info", TS: now, Message: "not public", Data: map[string]any{"secret": "never"}}); err != nil {
		t.Fatal(err)
	}
	d, err := st.NextWebhook(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	client := *hookClient
	client.Transport = captureHook(func(r *http.Request) (*http.Response, error) {
		n++
		ts := r.Header.Get("X-MultiProtocol-Timestamp")
		if ts != "1700000000" {
			t.Fatal("timestamp", ts)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != `{"id":"`+d.Event.ID+`","type":"core.up","at":"`+d.Event.At.Format(time.RFC3339)+`"}` {
			t.Fatal("invalid event", string(body))
		}
		mac := hmac.New(sha256.New, []byte(issued.Secret))
		mac.Write(append([]byte(ts+"."), body...))
		if r.Header.Get("X-MultiProtocol-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Fatal("signature")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://example.net/"}}, Body: http.NoBody}, nil
	})
	if deliverWebhook(ctx, &client, d, time.Unix(1700000000, 0)) != 302 || n != 1 {
		t.Fatal("redirect followed")
	}
	if retryWebhook(503, 0) != 10*time.Second || retryWebhook(0, 3) != 30*time.Minute || retryWebhook(500, 4) != 0 || retryWebhook(204, 0) != 0 {
		t.Fatal("wrong retry behavior")
	}
}
