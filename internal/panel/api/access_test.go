package api_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestGroupBatch(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	type M = map[string]any
	create := func(port int) int {
		return int(c.expect(201, "POST", "/api/inbounds", M{"remark": fmt.Sprint(port), "transport": "xhttp", "port": port, "target": "www.microsoft.com"})["id"].(float64))
	}
	a, b := create(32441), create(32442)
	c.expect(201, "POST", "/api/users", M{"name": "existing"})
	group := func(name string, ib int) int {
		return int(c.expect(201, "POST", "/api/access-groups", M{"name": name, "inboundIds": []int{ib}})["id"].(float64))
	}
	g, h := group("A", a), group("B", b)
	gp := fmt.Sprintf("/api/access-groups/%d", g)
	c.expect(409, "POST", "/api/users/batch", M{"names": []string{"never", "existing"}})
	if us, err := c.store.ListUsers(t.Context()); err != nil || len(us) != 1 || !us[0].CanAccess(int64(b)) {
		t.Fatal("failed batch or legacy access", err)
	}
	c.expect(400, "POST", "/api/users/batch", M{"names": []string{"One", "one"}})
	c.expect(400, "POST", "/api/users/batch", M{"names": make([]string, 201)})
	c.expect(404, "POST", "/api/users/batch", M{"names": []string{"never"}, "user": M{"groupIds": []int{999}}})
	status, body := c.json("POST", "/api/users/batch", M{"names": []string{"first", "second"}, "user": M{"groupIds": []int{g}, "trafficLimit": 23456}})
	var saved []struct {
		ID              int64
		SubscriptionURL string
	}
	if status != 201 || json.Unmarshal(body, &saved) != nil || len(saved) != 2 || saved[0].SubscriptionURL == saved[1].SubscriptionURL {
		t.Fatal("batch failed", status)
	}
	u, err := c.store.GetUser(t.Context(), saved[0].ID)
	v, err2 := c.store.GetUser(t.Context(), saved[1].ID)
	if err != nil || err2 != nil || u.UUID == v.UUID || !strings.HasSuffix(saved[0].SubscriptionURL, u.SubToken) || u.TrafficLimit != 23456 {
		t.Fatal("batch credentials/limits")
	}
	path := fmt.Sprintf("/api/users/%d", u.ID)
	check := func(first, second bool) {
		t.Helper()
		user, err := c.store.GetUserByName(t.Context(), "first")
		if err != nil || user.CanAccess(int64(a)) != first || user.CanAccess(int64(b)) != second {
			t.Fatal("wrong grants", err)
		}
		allowed := map[int]bool{}
		for _, raw := range c.expect(200, "GET", path+"/links", nil)["links"].([]any) {
			allowed[int(raw.(map[string]any)["inboundId"].(float64))] = true
		}
		if allowed[a] != first || allowed[b] != second {
			t.Fatalf("links %v", allowed)
		}
	}
	check(true, false)
	c.expect(409, "DELETE", gp, nil)
	c.expect(200, "PUT", path, M{"name": "first", "note": "legacy edit"})
	check(true, false)
	c.expect(204, "POST", fmt.Sprintf("/api/access-groups/%d/members", h), M{"action": "add", "userIds": []int64{u.ID}})
	check(true, true)
	c.expect(200, "PUT", path, M{"name": "first", "deniedInboundIds": []int{b}})
	check(true, false)
	c.expect(200, "PUT", gp, M{"name": "empty", "inboundIds": []int{}})
	check(false, false)
	c.expect(200, "PUT", path, M{"name": "first", "groupIds": []int{}})
	check(true, false)
	c.expect(204, "POST", gp+"/members", M{"action": "remove", "userIds": []int64{v.ID}})
	c.expect(204, "DELETE", gp, nil)
}
