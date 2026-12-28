package localdns

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"panel/internal/panel/routing"
)

func question(name string) dns.Question {
	return dns.Question{Name: dns.MustNewName(name + "."), Type: dns.TypeA, Class: dns.ClassINET}
}
func positive(q dns.Question) dns.Message {
	return dns.Message{Header: dns.Header{Response: true}, Questions: []dns.Question{q}, Answers: []dns.Resource{{Header: dns.ResourceHeader{Name: q.Name, Class: q.Class, Type: q.Type, TTL: 120}, Body: &dns.AResource{A: [4]byte{192, 0, 2, 2}}}}}
}

func TestCacheAndStale(t *testing.T) {
	r := resolver{config: routing.DNSSettings{QueryLog: true}}
	q := question("a.test")
	r.cache.store(q, positive(q), nil)
	hit := r.cache.items[q].Value.(*cached)
	hit.at = time.Now().Add(-30 * time.Second)
	if m := r.resolve(q, 5); m.ID != 5 || m.Answers[0].Header.TTL > 90 || m.Answers[0].Header.TTL < 85 {
		t.Fatal(m)
	}
	hit.at = time.Now().Add(-125 * time.Second)
	if m := r.resolve(q, 6); m.RCode != dns.RCodeServerFailure {
		t.Fatal(m)
	}
	r.config.Stale = true
	if m := r.resolve(q, 7); m.ID != 7 || m.Answers[0].Header.TTL != 10 || r.staleHits.Load() != 1 {
		t.Fatal(m)
	}
	r.threat.list.Store(&domainList{domains: []string{"a.test"}})
	if m := r.resolve(q, 8); m.RCode != dns.RCodeNameError {
		t.Fatal("stale bypassed filter")
	}
	r.threat.list.Store(nil)
	hit.at = time.Now().Add(-maxStale - 121*time.Second)
	if m := r.resolve(q, 9); m.RCode != dns.RCodeServerFailure {
		t.Fatal("excessive stale age")
	}
	r.config.Deny = []string{"a.test"}
	for range 120 {
		r.resolve(q, 10)
	}
	if rows := r.journal.snapshot(); len(rows) != 100 || rows[0].Reason != "deny" {
		t.Fatal(len(rows))
	}
}
func TestCoalesceAndPrefetch(t *testing.T) {
	q := question("popular.test")
	var calls atomic.Int32
	old := upstream
	defer func() { upstream = old }()
	ready := make(chan struct{})
	upstream = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		<-ready
		m := positive(q)
		b, err := m.Pack()
		return response(string(b)), err
	})}
	r := resolver{providers: []provider{{url: "https://test"}}}
	var group sync.WaitGroup
	for i := range 24 {
		group.Add(1)
		go func() {
			defer group.Done()
			m := r.resolve(q, uint16(i))
			if m.ID != uint16(i) || len(m.Answers) != 1 {
				t.Errorf("bad reply %d", i)
			}
		}()
	}
	close(ready)
	group.Wait()
	if calls.Load() != 1 || len(r.journal.snapshot()) > 0 {
		t.Fatal(calls.Load())
	}
	hit := r.cache.items[q].Value.(*cached)
	hit.at = time.Now().Add(-115 * time.Second)
	hit.uses = 4
	r.resolve(q, 34)
	r.cache.Lock()
	p := r.cache.flights[q]
	r.cache.Unlock()
	if p != nil {
		<-p.done
	}
	if calls.Load() != 2 {
		t.Fatal("prefetch failed")
	}
}
func TestCacheEviction(t *testing.T) {
	var r resolver
	for i := range cacheLimit {
		q := question(fmt.Sprintf("a%d.test", i))
		r.cache.store(q, positive(q), nil)
	}
	r.resolve(question("a0.test"), 1)
	q := question("next.test")
	r.cache.store(q, positive(q), nil)
	if r.cache.size() != cacheLimit || r.cache.items[question("a0.test")] == nil || r.cache.items[question("a1.test")] != nil {
		t.Fatal("not LRU")
	}
}
func TestCustomFilters(t *testing.T) {
	url := "https://example.org/domains.txt"
	for _, ip := range []string{"127.0.0.1", "169.254.169.254", "10.0.0.1", "100.64.1.1", "::1", "224.1.2.3", "192.168.1.1"} {
		if publicIP(netip.MustParseAddr(ip)) {
			t.Fatal(ip)
		}
	}
	for _, raw := range []string{"http://example.org", "https://127.0.0.1", "https://a:b@example.org", "https://example.org:8080", "https://example.org/?token=test"} {
		if routing.ValidListURL(raw) {
			t.Fatal(raw)
		}
	}
	data, err := parseFeed(url, strings.NewReader("# comment\n0.0.0.0 ad.test\n*.risk.test\n||tracker.test^\nAD.test\n"))
	if err != nil || len(data) != 3 {
		t.Fatal(data, err)
	}
	for _, bad := range []string{"<html>", "ad.test\n@@||safe.test^", "*", "127.0.0.1"} {
		if _, err := parseFeed(url, strings.NewReader(bad)); err == nil {
			t.Fatal(bad)
		}
	}
	r := resolver{custom: make([]feed, 1)}
	r.custom[0].list.Store(&domainList{domains: data})
	if r.reason("x.ad.test") != "custom" {
		t.Fatal("missing custom rule")
	}
	r.config.Allow = []string{"ad.test"}
	if r.reason("x.ad.test") != "allow" {
		t.Fatal("exception ignored")
	}
}

func TestCacheDayWindow(t *testing.T) {
	var d dailyStats
	now := time.Unix(1700000000, 0)
	d.record(now.Add(-24*time.Hour), "error")
	d.record(now.Add(-23*time.Hour), "cache")
	d.record(now, "tif")
	if got := d.total(now); got.Queries != 2 || got.Blocked != 1 || got.Hits != 1 || got.Failures != 0 {
		t.Fatal(got)
	}
}

func TestCacheStandby(t *testing.T) {
	old := upstream
	defer func() { upstream = old }()
	q := question("a.test")
	var tests atomic.Int32
	healthy := true
	upstream = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "backup" {
			tests.Add(1)
		} else if !healthy {
			return nil, fmt.Errorf("offline")
		}
		m := positive(q)
		b, err := m.Pack()
		return response(string(b)), err
	})}
	r := resolver{providers: []provider{{url: "https://main"}, {url: "https://backup"}}}
	r.providers[1].retryAt.Store(time.Now().Unix() + 20)
	if _, err := r.query(q); err != nil || tests.Load() != 0 {
		t.Fatal("unneeded standby", err)
	}
	healthy = false
	if _, err := r.query(q); err != nil || tests.Load() != 1 || r.providers[1].retryAt.Load() != 0 {
		t.Fatal("standby did not recover", err)
	}
}
