package api_test

import (
	"os"
	"runtime"
	"testing"
	"time"
)

// Run with PANEL_SOAK=1 go test -run TestDashboardSoak -count=1 -v .
// Exercises a private httptest server and a temporary database, never a deployed panel.
func TestDashboardSoak(t *testing.T) {
	if os.Getenv("PANEL_SOAK") != "1" {
		t.Skip("set PANEL_SOAK=1 for the extended dashboard test")
	}
	c := newClient(t)
	c.expect(200, "POST", "/api/auth/setup", map[string]string{"username": "admin", "password": "a-long-enough-password"})
	paths := []string{"users", "inbounds", "nodes", "events?limit=25", "logs?limit=100", "routing/dns/stats"}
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
		t.Logf("round=%d heapKiB=%d goroutines=%d fds=%d", round, s.heap/1024, s.routines, s.descriptors)
		return s
	}
	var start, end sample
	for round := 1; round <= 120; round++ {
		for _, path := range paths {
			if status, _ := c.json("GET", "/api/"+path, nil); status != 200 {
				t.Fatalf("round %d GET %s: %d", round, path, status)
			}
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
