package api_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestMasquePortsAndProfiles(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	port := freePort(t)
	create := func(p string, status int) map[string]any {
		return c.expect(status, "POST", "/api/inbounds", map[string]any{"remark": p, "protocol": p, "port": port})
	}
	h3 := create("masque", 201)
	h2 := create("masque-h2", 201)
	create("hysteria2", 400)
	create("tuic", 400)
	create("anytls", 400)
	if h3["network"] != "udp" || h2["network"] != "tcp" || h3["core"] != "xray" {
		t.Fatal("wrong networks")
	}
	u := c.expect(201, "POST", "/api/users", map[string]any{"name": "phone"})
	base := c.server + "/" + subPath + "/" + u["subToken"].(string) + "?format=masque&id="
	for _, ib := range []map[string]any{h3, h2} {
		resp, err := http.Get(base + itoa(int(ib["id"].(float64))))
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || !strings.Contains(string(b), "Authorization") || strings.Contains(string(b), "PRIVATE KEY") {
			t.Fatal("MASQUE profile", resp.StatusCode, err)
		}
	}
	resp, err := http.Get(base + "99999")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatal("missing inbound exposed", resp.StatusCode)
	}
}
