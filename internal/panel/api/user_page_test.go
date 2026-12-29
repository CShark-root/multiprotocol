package api_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"panel/internal/panel/store"
)

func TestUserPage(t *testing.T) {
	c := newClient(t)
	type M = map[string]any
	c.expect(401, "GET", "/api/users?page=1", nil)
	c.expect(401, "GET", "/api/users?view=directory", nil)
	c.expect(200, "POST", "/api/auth/setup", M{"username": "admin", "password": "a-long-enough-password"})
	g := int(c.expect(201, "POST", "/api/access-groups", M{"name": "lab", "inboundIds": []int{}})["id"].(float64))
	names := []string{}
	for i := 1; i <= 20; i++ {
		names = append(names, fmt.Sprintf("device%d", i))
	}
	c.expect(201, "POST", "/api/users/batch", M{"names": names})
	last := c.expect(201, "POST", "/api/users", M{"name": "last", "enabled": false, "note": "Москва_100%", "groupIds": []int{g}})
	check := func(query string, page, total, length int, first string) {
		t.Helper()
		p := c.expect(200, "GET", "/api/users?page="+query, nil)
		rows := p["items"].([]any)
		if int(p["page"].(float64)) != page || int(p["total"].(float64)) != total || len(rows) != length || (length > 0 && rows[0].(M)["name"] != first) {
			t.Fatalf("page %s: %v total %v length %d", query, p["page"], p["total"], len(rows))
		}
	}
	check("2", 2, 21, 1, "last")
	check("1&q=МОСКВА_100%25", 1, 1, 1, "last")
	check("1&q=_", 1, 1, 1, "last")
	check("1&group=none", 1, 20, 20, "device1")
	check(fmt.Sprintf("1&status=disabled&group=%d", g), 1, 1, 1, "last")
	check("1&status=active", 1, 20, 20, "device1")
	check("1&status=online", 1, 0, 0, "")
	check("1&q=missing", 1, 0, 0, "")
	for _, q := range []string{"0", "-1", "1&limit=101", "1&limit=0", "1&group=-1", "1&status=bad"} {
		c.expect(400, "GET", "/api/users?page="+q, nil)
	}
	for _, path := range []string{"/api/users", "/api/users?view=directory"} {
		code, b := c.json("GET", path, nil)
		var list []M
		if code != 200 || json.Unmarshal(b, &list) != nil || len(list) != 21 {
			t.Fatal("bad list", path)
		}
		if path != "/api/users" && (len(list[20]) != 3 || len(list[20]["groupIds"].([]any)) != 1) {
			t.Fatal("unexpected directory fields")
		}
	}
	c.expect(204, "DELETE", fmt.Sprintf("/api/users/%.0f", last["id"]), nil)
	check("2", 1, 20, 20, "device1")
}

func TestUserPageStatusParity(t *testing.T) {
	c := newClient(t)
	type M = map[string]any
	c.expect(200, "POST", "/api/auth/setup", M{"username": "admin", "password": "a-long-enough-password"})
	now := time.Now()
	expired := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	inputs := []M{
		{"name": "live", "expireAt": now.Add(24 * time.Hour).UTC().Format(time.RFC3339)},
		{"name": "off", "enabled": false, "expireAt": expired, "trafficLimit": 100},
		{"name": "expired", "expireAt": expired, "trafficLimit": 100},
		{"name": "over", "trafficLimit": 100},
		{"name": "slow", "trafficLimit": 100, "quotaAction": "throttle", "throttledSpeedMbps": 2},
	}
	used := map[int64]int64{}
	var ids []int64
	for _, input := range inputs {
		u := c.expect(201, "POST", "/api/users", input)
		id := int64(u["id"].(float64))
		ids = append(ids, id)
		used[id] = 100
	}
	if err := c.store.AddTraffic(t.Context(), used, now); err != nil {
		t.Fatal(err)
	}
	code, b := c.json("GET", "/api/users", nil)
	var all []M
	if code != 200 || json.Unmarshal(b, &all) != nil || len(all) != len(inputs) {
		t.Fatal("unexpected legacy response")
	}
	overview := c.expect(200, "GET", "/api/users?view=overview", nil)
	if overview["total"] != float64(5) || len(overview["quota"].([]any)) != 2 || len(overview["expiring"].([]any)) != 1 {
		t.Fatal("incorrect overview")
	}
	code, b = c.json("GET", "/api/users?view=options", nil)
	var options []M
	if code != 200 || json.Unmarshal(b, &options) != nil || len(options) != len(all) {
		t.Fatal("incorrect options")
	}
	for i, u := range all {
		if len(options[i]) != 3 || options[i]["id"] != u["id"] || options[i]["name"] != u["name"] || options[i]["status"] != u["status"] || overview["counts"].(M)[u["status"].(string)] != float64(1) {
			t.Fatal("options or counts differ from full list")
		}
		status := u["status"].(string)
		got := c.expect(200, "GET", "/api/users?page=1&status="+status, nil)
		rows := got["items"].([]any)
		if got["all"] != float64(len(all)) || len(rows) != 1 || rows[0].(M)["id"] != u["id"] {
			t.Fatalf("status %s differs from full list", status)
		}
	}
	p, err := c.store.UserPage(t.Context(), store.UserFilter{Status: "online", Online: []int64{ids[4], ids[0], ids[4]}, Limit: 1, Page: 2}, now)
	if err != nil || p.Total != 2 || len(p.Items) != 1 || p.Items[0].ID != ids[4] {
		t.Fatal("incorrect online page", err)
	}
}
