package api_test

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Run with PANEL_SOAK=1 go test -run TestDashboardSoak -count=1 -v .
// Exercises a private httptest server and a temporary database, never a deployed panel.
func TestDashboardSoak(t *testing.T) {
	if os.Getenv("PANEL_SOAK") != "1" {
		t.Skip("set PANEL_SOAK=1 for the extended dashboard test")
	}
	dashboardSoak(t, 120, false)
}

func dashboardSoak(t *testing.T, rounds int, mixed bool) {
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	var extra func(int)
	if mixed {
		c.expect(201, "POST", "/api/inbounds", map[string]any{"remark": "primary", "transport": "tcp", "port": freePort(t), "target": "www.microsoft.com"})
	}
	var ids []int
	for i := range 12 {
		u := c.expect(201, "POST", "/api/users", map[string]any{"name": fmt.Sprintf("device%d", i)})
		ids = append(ids, int(u["id"].(float64)))
	}
	if mixed {
		extra = mixedRequests(t, c, ids)
	}
	paths := []string{"users", "inbounds", "nodes", "events?limit=25", "logs?limit=100", "routing/dns/stats", "access-groups", "integrations", "audit?limit=25"}
	type sample struct {
		heap                  int64
		routines, descriptors int
	}
	snapshot := func(round int) sample {
		time.Sleep(250 * time.Millisecond)
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		fds, _ := os.ReadDir("/proc/self/fd")
		s := sample{int64(m.HeapAlloc), runtime.NumGoroutine(), len(fds)}
		var rssKiB int64
		if data, err := os.ReadFile("/proc/self/statm"); err == nil {
			if fields := strings.Fields(string(data)); len(fields) >= 2 {
				pages, _ := strconv.ParseInt(fields[1], 10, 64)
				rssKiB = pages * int64(os.Getpagesize()) / 1024
			}
		}
		t.Logf("round=%d heapKiB=%d rssKiB=%d goroutines=%d fds=%d", round, s.heap/1024, rssKiB, s.routines, s.descriptors)
		return s
	}
	var start, end sample
	for round := 1; round <= rounds; round++ {
		for _, path := range paths {
			if status, _ := c.json("GET", "/api/"+path, nil); status != 200 {
				t.Fatalf("round %d GET %s: %d", round, path, status)
			}
		}
		if mixed {
			extra(round)
		}
		if round%20 == 0 {
			c.http.CloseIdleConnections()
			time.Sleep(2 * time.Second)
		}
		time.Sleep(500 * time.Millisecond)
		if round == 10 {
			start = snapshot(round)
		}
		if round%30 == 0 {
			end = snapshot(round)
		}
	}
	// Generous regression budgets allow for SQLite and HTTP pool warm-up.
	if end.heap-start.heap > 8<<20 || end.routines-start.routines > 12 || (start.descriptors > 0 && end.descriptors-start.descriptors > 12) {
		t.Errorf("resource growth exceeded budget: start=%+v end=%+v", start, end)
	}
}
