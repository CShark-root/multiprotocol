package api_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAdaptiveSubscription(t *testing.T) {
	c := newClientWithVersion(t, func(int64) string { return "26.11.9" })
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	port := freePort(t)
	c.expect(201, "POST", "/api/inbounds", map[string]any{"remark": "primary", "transport": "tcp", "port": port, "target": "www.microsoft.com"})
	u := c.expect(201, "POST", "/api/users", map[string]any{"name": "phone"})
	path := fmt.Sprintf("/api/users/%.0f", u["id"])
	preview := func(expected string) string {
		data := c.expect(200, "GET", path+"/links", nil)
		for _, v := range data["preview"].([]any) {
			row := v.(map[string]any)
			if row["remark"] == "primary" && row["legacyReality"] != expected {
				t.Fatal(row)
			}
		}
		url := data["subscriptionUrl"].(string)
		return c.server + "/" + subPath + url[strings.LastIndex(url, "/"):]
	}
	url := preview("kept")
	get := func(ua, format string) string {
		req, _ := http.NewRequest("GET", url+format, nil)
		req.Header.Set("User-Agent", ua)
		req.Header.Set("X-Hwid", "test-hwid-0001")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 || len(raw) == 0 {
			t.Fatal(res.StatusCode, err)
		}
		if format == "" && !json.Valid(raw) {
			t.Fatal("expected JSON")
		}
		return string(raw)
	}
	const old = "sing-box/1.14.4"
	if !strings.Contains(get(old, ""), "primary") {
		t.Fatal("last profile removed")
	}
	c.expect(201, "POST", "/api/inbounds", map[string]any{"remark": "alternative", "protocol": "vless-sb", "transport": "tcp", "port": freePort(t, port), "target": "www.apple.com"})
	preview("filtered")
	body := get(old, "")
	if strings.Contains(body, "primary") || !strings.Contains(body, "alternative") {
		t.Fatal("unexpected adaptive output")
	}
	device := func() map[string]any {
		return c.expect(200, "GET", path+"/devices", nil)["devices"].([]any)[0].(map[string]any)
	}
	if device()["compatibility"] != "filtered" {
		t.Fatal("missing warning")
	}
	if !strings.Contains(get("sing-box/1.14.10", ""), "primary") || device()["compatibility"] != nil {
		t.Fatal("update did not restore profile")
	}
	if !strings.Contains(get("Hiddify/1.14.4", ""), "primary") {
		t.Fatal("app mistaken for core")
	}
	for _, format := range []string{"?format=links", "?format=clash"} {
		if get(old, format) != get("sing-box/1.14.10", format) {
			t.Fatal("explicit format changed", format)
		}
	}
}
