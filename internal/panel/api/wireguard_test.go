package api_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWireGuardProfiles(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	port := freePort(t)
	input := map[string]any{"remark": "WG", "protocol": "wireguard", "port": port, "enabled": true}
	ib := c.expect(201, "POST", "/api/inbounds", input)
	if ib["network"] != "udp" || ib["wireguardSeed"] != nil || ib["transport"] != "udp" {
		t.Fatal("incorrect WireGuard metadata")
	}
	id := int(ib["id"].(float64))
	c.expect(400, "POST", "/api/inbounds", map[string]any{"remark": "Hy2", "protocol": "hysteria2", "port": port})
	u := c.expect(201, "POST", "/api/users", map[string]any{"name": "phone"})
	path := fmt.Sprintf("/api/users/%.0f", u["id"])
	links := c.expect(200, "GET", path+"/links", nil)
	profile := links["links"].([]any)[0].(map[string]any)["wireguard"].(string)
	if !strings.HasPrefix(profile, "[Interface]\nPrivateKey = ") || !strings.Contains(profile, fmt.Sprintf("Endpoint = 203.0.113.5:%d", port)) {
		t.Fatal("invalid WireGuard profile")
	}
	input["remark"] = "renamed"
	c.expect(200, "PUT", fmt.Sprintf("/api/inbounds/%d", id), input)
	sub := links["subscriptionUrl"].(string)
	url := c.server + "/" + subPath + sub[strings.LastIndex(sub, "/"):]
	fetch := func(query string) string {
		resp, err := http.Get(url + query)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "PrivateKey =") && !strings.HasSuffix(resp.Header.Get("Content-Disposition"), ".conf") {
			t.Fatal("unexpected key disclosure")
		}
		return string(body)
	}
	q := fmt.Sprintf("?format=wireguard&id=%d", id)
	if fetch(q) != profile || fetch("?format=links") != "" {
		t.Fatal("profile changed on rename or mixed into links")
	}
	c.expect(200, "PUT", path, map[string]any{"name": "phone", "enabled": true, "subHidden": []int{id}})
	if strings.Contains(fetch(q), "PrivateKey =") {
		t.Fatal("hidden profile available")
	}
	c.expect(200, "PUT", path, map[string]any{"name": "phone", "enabled": false})
	if strings.Contains(fetch(q), "PrivateKey =") {
		t.Fatal("disabled profile available")
	}
}
