package api_test

import (
	"testing"
	"time"

	"panel/internal/panel/store"
)

func TestServerHistoryAPI(t *testing.T) {
	c := newClient(t)
	const path = "/api/system/history?node=0&period="
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	c.expect(400, "GET", path+"31d", nil)
	c.expect(400, "GET", "/api/system/history?node=-1&period=1h", nil)
	c.expect(404, "GET", "/api/system/history?node=999&period=1h", nil)
	load := 12.5
	if err := c.store.SaveServerSamples(t.Context(), time.Now(), []store.ServerSample{{ServerMetrics: store.ServerMetrics{Load: &load}}}); err != nil {
		t.Fatal(err)
	}
	for period, step := range map[string]int{"1h": 60, "6h": 180, "24h": 600, "7d": 3600, "30d": 14400} {
		r := c.expect(200, "GET", path+period, nil)
		rows := r["buckets"].([]any)
		if r["step"] != float64(step) || len(rows) != 1 || rows[0].(map[string]any)["load"] != load {
			t.Fatalf("%s: %+v", period, r)
		}
	}
}
