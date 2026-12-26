package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"panel/internal/panel/store"
)

func TestAggregateTrafficMinutes(t *testing.T) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	get := func(path string) []store.MinuteTraffic {
		t.Helper()
		status, body := c.json("GET", path, nil)
		var rows []store.MinuteTraffic
		if status != 200 || json.Unmarshal(body, &rows) != nil || rows == nil {
			t.Fatalf("%s: %d %s", path, status, body)
		}
		return rows
	}
	const path = "/api/stats/traffic/minutes?day="
	c.expect(200, "PUT", "/api/settings/traffic", map[string]bool{"detailed": false})
	if len(get(path+time.Now().Format(time.DateOnly))) != 0 {
		t.Fatal("disabled minute tracking returned data")
	}
	c.expect(200, "PUT", "/api/settings/traffic", map[string]bool{"detailed": true})
	user := func(name string) int64 {
		return int64(c.expect(201, "POST", "/api/users", map[string]any{"name": name})["id"].(float64))
	}
	a, b := user("alpha"), user("bravo")
	at := time.Now().Truncate(time.Minute)
	if err := c.store.AddTrafficSample(context.Background(), map[int64]store.TrafficAmount{
		a: {Up: 30, Down: 100}, b: {Up: 7, Down: 25},
	}, at, true); err != nil {
		t.Fatal(err)
	}
	day := at.Format(time.DateOnly)
	check := func(rows []store.MinuteTraffic, up, down int64) {
		t.Helper()
		if len(rows) == 0 || rows[len(rows)-1].Minute > time.Now().Truncate(time.Minute).Unix() {
			t.Fatal("missing or future data")
		}
		for _, row := range rows {
			if row.Minute == at.Unix() && row.Up == up && row.Down == down {
				return
			}
		}
		t.Fatalf("missing sample at %v with up=%d down=%d", at, up, down)
	}
	check(get(path+day), 37, 125)
	check(get(fmt.Sprintf("/api/users/%d/traffic/minutes?day=%s", a, day)), 30, 100)
	c.expect(400, "GET", path+"invalid", nil)
	c.expect(400, "GET", path+at.AddDate(0, 0, 2).Format(time.DateOnly), nil)
	if len(get(path+at.AddDate(0, 0, -9).Format(time.DateOnly))) != 0 {
		t.Fatal("expired day should not be filled with zero samples")
	}
}
