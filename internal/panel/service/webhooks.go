package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"panel/internal/panel/localdns"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
)

var hookClient = &http.Client{
	Timeout:       5 * time.Second,
	Transport:     &http.Transport{DialContext: localdns.DialPublicHTTPS, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16384},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// RunWebhooks drains a durable, size-limited outbox. The database never stays
// locked while the endpoint is contacted. Only one delivery is in flight.
func RunWebhooks(ctx context.Context, st *store.Store, log *slog.Logger) {
	for ctx.Err() == nil {
		d, err := st.NextWebhook(ctx, time.Now())
		if err == nil {
			status := deliverWebhook(ctx, hookClient, d, time.Now())
			if ctx.Err() != nil {
				return
			}
			delay := retryWebhook(status, d.Attempts)
			if delay == 0 && (status < 200 || status >= 300) {
				log.Warn("webhook delivery failed", "webhook", d.WebhookID, "status", status)
			}
			err = st.FinishWebhook(ctx, d, status, time.Now(), delay)
			if err == nil {
				continue
			}
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
			log.Warn("webhook storage unavailable", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
func retryWebhook(status, attempts int) time.Duration {
	if status >= 200 && status < 300 {
		return 0
	}
	delays := [...]time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute}
	if attempts < 0 || attempts >= len(delays) {
		return 0
	}
	return delays[attempts]
}

func deliverWebhook(ctx context.Context, client *http.Client, d store.Delivery, now time.Time) int {
	// Check even persisted URLs before use, including after an upgrade.
	if !routing.ValidListURL(d.URL) || d.Secret == "" {
		return 0
	}
	body, err := json.Marshal(d.Event)
	if err != nil {
		return 0
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.URL, bytes.NewReader(body))
	if err != nil {
		return 0
	}
	ts := strconv.FormatInt(now.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(d.Secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-MultiProtocol-Timestamp", ts)
	req.Header.Set("X-MultiProtocol-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	res, err := client.Do(req)
	// Never log a transport error or response: they may contain the private URL.
	if err != nil {
		return 0
	}
	res.Body.Close()
	return res.StatusCode
}
