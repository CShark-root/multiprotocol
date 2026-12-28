package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestSubscriptionDevices(t *testing.T) {
	c := newClient(t)
	c.expect(401, "GET", "/api/users/1/devices", nil)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	c.expect(201, "POST", "/api/inbounds", map[string]any{"remark": "device-test", "transport": "tcp", "port": freePort(t), "target": "www.microsoft.com"})
	create := func(name string) string {
		u := c.expect(201, "POST", "/api/users", map[string]any{"name": name})
		return fmt.Sprintf("/api/users/%.0f", u["id"])
	}
	user := create("phone")
	other := create("desktop")
	path := user + "/devices"
	c.expect(400, "PUT", path, map[string]int{"limit": 65})
	c.expect(200, "PUT", path, map[string]int{"limit": 1})
	link := c.expect(200, "GET", user+"/links", nil)["subscriptionUrl"].(string)
	url := c.server + "/" + subPath + link[strings.LastIndex(link, "/"):]
	const key = "QA-Device-00001"
	token := link[strings.LastIndex(link, "/")+1:]
	u, err := c.store.GetUserBySubToken(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	read := func(hwid, ua string) {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("X-Hwid", hwid)
		req.Header.Set("X-Device-OS", "iOS")
		req.Header.Set("X-Ver-OS", "18.3")
		req.Header.Set("X-Device-Model", "iPhone 14 Pro")
		if hwid == key {
			req.Header.Set("X-Device-Model", "Phone "+strings.ToLower(key))
			ua += " " + token + " " + u.UUID
		}
		req.Header.Set("User-Agent", ua)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal(resp.StatusCode)
		}
	}
	read("", "Mozilla/5.0")
	read("bad", "Happ/1.2")
	if len(c.expect(200, "GET", path, nil)["devices"].([]any)) != 0 {
		t.Fatal("guessed a device")
	}
	read(key, "Happ/1.2")
	item := c.expect(200, "GET", path, nil)["devices"].([]any)[0].(map[string]any)
	patch := map[string]any{"id": item["id"], "trusted": true}
	c.expect(404, "PUT", other+"/devices", patch)
	c.expect(200, "PUT", path, patch)
	read(key, "Happ/1.3 sing-box/1.14.4")
	list := c.expect(200, "GET", path, nil)["devices"].([]any)
	item = list[0].(map[string]any)
	if len(list) != 1 || item["trusted"] != true || item["os"] != "iOS 18.3" || item["core"] != "sing-box 1.14.4" || item["app"] != "Happ 1.3" {
		t.Fatal(list)
	}
	read("QA-Device-00002", "Mihomo/1.2.3")
	events, err := c.store.ListEvents(t.Context(), 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	for _, e := range events {
		if e.Type == "user.device" {
			count++
			if (count == 1) != (e.Data["over"] == true) {
				t.Fatal(e)
			}
		}
	}
	if count != 2 {
		t.Fatal(events)
	}
	for _, p := range []string{path, user + "/fetches", "/api/events"} {
		status, b := c.json("GET", p, nil)
		if status != 200 {
			t.Fatal(p, status)
		}
		for _, secret := range []string{key, token, u.UUID} {
			if strings.Contains(strings.ToLower(string(b)), strings.ToLower(secret)) {
				t.Errorf("sensitive device metadata exposed via %s", p)
			}
		}
	}
}
