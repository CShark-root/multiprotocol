package api_test

import "testing"

func TestRoutingPreviewDraft(t *testing.T) {
	c := newClient(t)
	c.expect(401, "POST", "/api/routing/preview", map[string]any{})
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	q := map[string]any{"core": "xray", "target": "EXAMPLE.ORG.", "port": 443, "network": "tcp"}
	body := map[string]any{"query": q, "draft": map[string]any{"rules": []any{map[string]any{"name": "demo", "enabled": true, "match": []string{"example.org"}, "outbound": "block"}}}}
	const path = "/api/routing/preview"
	got := c.expect(200, "POST", path, body)
	draft := got["draft"].(map[string]any)["steps"].([]any)
	if len(draft) != 1 || draft[0].(map[string]any)["exit"] != "block" {
		t.Fatal(got)
	}
	saved := got["saved"].(map[string]any)["steps"].([]any)
	if len(saved) != 2 || saved[0].(map[string]any)["reason"] != "address" {
		t.Fatal(got)
	}
	if st := c.expect(200, "GET", "/api/routing", nil); len(st["rules"].([]any)) != 0 {
		t.Fatal("preview mutated settings")
	}
	q["target"] = "https://example.org"
	c.expect(400, "POST", path, body)
	q["target"] = "::1"
	q["resolved"] = "1.2.3.4"
	c.expect(400, "POST", path, body)
	delete(q, "resolved")
	q["node"] = 999
	c.expect(400, "POST", path, body)
}
