package api_test

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"panel/internal/panel/store"
)

func TestIntegrationScopes(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	c.expect(401, "GET", "/api/v1/users", nil)
	makeToken := func(name, scope, ip string) (string, string) {
		v := c.expect(201, "POST", "/api/integrations/tokens", map[string]any{"name": name, "scopes": []string{scope}, "cidr": ip})
		return v["secret"].(string), strconv.Itoa(int(v["id"].(float64)))
	}
	for _, bad := range []map[string]any{
		{"name": "expired", "scopes": []string{"users:read"}, "expiresAt": time.Now().Add(-time.Hour)},
		{"name": "admin", "scopes": []string{"admin"}},
		{"name": "no-scope", "scopes": []string{}},
		{"name": "bad-ip", "scopes": []string{"users:write"}, "cidr": "wat"},
	} {
		c.expect(400, "POST", "/api/integrations/tokens", bad)
	}
	reader, id := makeToken("reader", "users:read", "127.0.0.1")
	writer, _ := makeToken("writer", "users:write", "")
	links, _ := makeToken("links", "users:links", "")
	other, _ := makeToken("other", "users:read", "192.0.2.0/24")
	req := func(tok, method, path, body string, want int) []byte {
		t.Helper()
		r, _ := http.NewRequest(method, c.url+path, bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Forwarded-For", "192.0.2.222")
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable token API")
		}
		got, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s got %d expected %d", method, path, resp.StatusCode, want)
		}
		for _, secret := range []string{"amneziaKey", "subToken", "privateNote"} {
			if bytes.Contains(got, []byte(secret)) {
				t.Fatalf("returned private field %s", secret)
			}
		}
		return got
	}
	req(reader, "GET", "/api/users", "", 401)
	req(reader, "GET", "/api/integrations", "", 401)
	req(other, "GET", "/api/v1/users", "", 403)
	req(reader, "POST", "/api/v1/users", "{}", 403)
	req(writer, "POST", "/api/v1/users", `{"name":"user","note":"privateNote"}`, 201)
	req(reader, "GET", "/api/v1/users", "", 200)
	req(reader, "GET", "/api/v1/users/1", "", 200)
	req(reader, "GET", "/api/v1/users/1/links", "", 403)
	req(writer, "GET", "/api/v1/users/1/links", "", 403)
	req(writer, "DELETE", "/api/v1/users/1", "", 403)
	req(writer, "PUT", "/api/v1/users/1/enabled", `{"enabled":false}`, 200)
	req(writer, "POST", "/api/v1/users/1/extend", `{"days":7}`, 200)
	req(writer, "POST", "/api/v1/users/1/reset-traffic", "{}", 200)
	if !bytes.Contains(req(links, "GET", "/api/v1/users/1/links", "", 200), []byte("subscriptionUrl")) {
		t.Fatal("no subscription URL")
	}
	meta := c.expect(200, "GET", "/api/integrations", nil)
	if len(meta["tokens"].([]any)) != 4 || len(meta["usage"].([]any)) < 10 {
		t.Fatal("incomplete integration log")
	}
	var granted, denied int
	for _, row := range meta["usage"].([]any) {
		use := row.(map[string]any)
		if use["path"] == "/api/v1/users/{id}/links" {
			switch int(use["status"].(float64)) {
			case 200:
				granted++
			case 403:
				denied++
			}
		}
	}
	if granted != 1 || denied != 2 {
		t.Fatalf("unexpected link access history: granted=%d denied=%d", granted, denied)
	}
	_, data := c.json("GET", "/api/integrations", nil)
	if bytes.Contains(data, []byte(reader)) || bytes.Contains(data, []byte(c.url)) {
		t.Fatal("leaked credential")
	}
	c.expect(204, "DELETE", "/api/integrations/tokens/"+id, nil)
	req(reader, "GET", "/api/v1/users", "", 401)
	expired, err := c.store.CreateAPIToken(t.Context(), store.APIToken{Name: "past", ExpiresAt: ptrTime(time.Now().Add(-time.Minute)), Scopes: []string{"users:read"}})
	if err != nil {
		t.Fatal(err)
	}
	req(expired.Secret, "GET", "/api/v1/users", "", 401)
}
func ptrTime(v time.Time) *time.Time { return &v }

func TestWebhookSettings(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	for _, url := range []string{"https://localhost", "http://example.org", "https://127.0.0.1", "https://example.org:8443", "https://example.org?a", "https://a@example.org"} {
		c.expect(400, "POST", "/api/integrations/webhooks", map[string]any{"name": "invalid", "url": url, "events": []string{"user.created"}})
	}
	issued := c.expect(201, "POST", "/api/integrations/webhooks", map[string]any{"name": "billing", "url": "https://example.org/privateHookPath", "events": []string{"user.created"}})
	c.expect(201, "POST", "/api/users", map[string]string{"name": "test"})
	_, data := c.json("GET", "/api/integrations", nil)
	if bytes.Contains(data, []byte("privateHookPath")) || bytes.Contains(data, []byte(issued["secret"].(string))) || !bytes.Contains(data, []byte(`"pending":1`)) {
		t.Fatal("incorrect webhook settings summary")
	}
	c.expect(204, "DELETE", "/api/integrations/webhooks/1", nil)
}
