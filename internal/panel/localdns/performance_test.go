package localdns

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"panel/internal/panel/geo"
	"panel/internal/panel/routing"
)

// Optional offline test with real HaGeZi Normal and TIF Full snapshots.
// Only temporary copies are modified. No upstream or list network traffic.
func TestFeedPerformance(t *testing.T) {
	src := os.Getenv("PANEL_TEST_FEEDS")
	if src == "" {
		t.Skip("set PANEL_TEST_FEEDS to the directory of HaGeZi snapshots")
	}
	dir := t.TempDir()
	old := download
	defer func() { download = old }()
	download = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		name := strings.TrimSuffix(filepath.Base(req.URL.Path), ".txt")
		f, err := os.Open(filepath.Join(src, "hagezi-"+name+".txt"))
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: 200, Body: f}, nil
	})}
	for _, name := range []string{"hagezi-multi.txt", "hagezi-tif.txt"} {
		data, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	mem := func() runtime.MemStats { runtime.GC(); var m runtime.MemStats; runtime.ReadMemStats(&m); return m }
	base := mem()
	srv := Server{Dir: dir}
	defer srv.Close()
	d := routing.DNSSettings{Local: true, Upstream: "google", Filter: "multi", Threat: "tif"}
	start := time.Now()
	port, err := srv.Configure(d, geo.Site{})
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	m := mem()
	stats := srv.Stats()
	if stats.ThreatRules == 0 || stats.Rules == 0 {
		t.Fatal("missing fixtures")
	}
	t.Logf("rules=%d initial=%v heap=%.1fMiB allocated=%.1fMiB", stats.Rules+stats.ThreatRules, elapsed, float64(m.HeapAlloc-base.HeapAlloc)/(1<<20), float64(m.TotalAlloc-base.TotalAlloc)/(1<<20))
	d.QueryLog = true
	start = time.Now()
	if p, err := srv.Configure(d, geo.Site{}); p != port || err != nil {
		t.Fatal(err, p)
	}
	elapsed = time.Since(start)
	n := mem()
	t.Logf("toggle log=%v allocated=%.1fMiB", elapsed, float64(n.TotalAlloc-m.TotalAlloc)/(1<<20))
	r := srv.state.Load()
	// Exercise the real TCP listener during refresh, using only denied names.
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var packets [][]byte
	for _, l := range []*domainList{r.ads.list.Load(), r.threat.list.Load()} {
		for i := range 16 {
			q := question(l.domains[i*len(l.domains)/16])
			msg := dns.Message{Header: dns.Header{ID: 99}, Questions: []dns.Question{q}}
			b, err := msg.Pack()
			if err != nil {
				t.Fatal(err)
			}
			packets = append(packets, append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...))
		}
	}
	done := make(chan error, 1)
	start = time.Now()
	go func() { done <- r.threat.refresh(t.Context(), dir, filepath.Join(dir, "hagezi-tif.txt"), "tif") }()
	var delays []time.Duration
	var buf [4096]byte
	for i := 0; ; i++ {
		if i >= 100 {
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
				elapsed = time.Since(start)
				slices.Sort(delays)
				end := mem()
				t.Logf("refresh=%v allocated=%.1fMiB queries=%d p50=%v p99=%v max=%v", elapsed, float64(end.TotalAlloc-n.TotalAlloc)/(1<<20), i, delays[(i-1)/2], delays[(i*99-1)/100], delays[i-1])
				return
			default:
			}
		}
		if time.Since(start) > 30*time.Second {
			t.Fatal("refresh timed out")
		}
		c.SetDeadline(time.Now().Add(time.Second))
		then := time.Now()
		if _, err = c.Write(packets[i%len(packets)]); err != nil {
			t.Fatal(err)
		}
		if _, err = io.ReadFull(c, buf[:2]); err != nil {
			t.Fatal(err)
		}
		size := binary.BigEndian.Uint16(buf[:2])
		if size < 12 || int(size) > len(buf) {
			t.Fatal(size)
		}
		if _, err = io.ReadFull(c, buf[:size]); err != nil || buf[3]&15 != 3 {
			t.Fatal("expected NXDOMAIN", err)
		}
		delays = append(delays, time.Since(then))
		time.Sleep(time.Millisecond)
	}
}
