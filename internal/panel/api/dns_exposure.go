package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

func (s *server) inspectDNS(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Domain string `json:"domain"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if !decodeJSON(w, r, &in) {
		return
	}
	name, ok := dnsName(in.Domain)
	if !ok {
		writeError(w, 400, "bad_query", "invalid domain")
		return
	}
	reason := "inactive"
	if s.Agent != nil && s.Syncer != nil {
		reason = s.Syncer.InspectDNS(name)
	}
	writeJSON(w, 200, map[string]string{"domain": name, "reason": reason})
}

func (s *server) dnsStats(w http.ResponseWriter, r *http.Request) {
	if s.Agent == nil || s.Syncer == nil {
		writeJSON(w, 200, map[string]bool{"unavailable": true})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, s.Syncer.DNSStats())
}

// Test sessions belong to an authenticated administrator. The browser only
// loads single-use DNS names, never any third-party script inside the panel.
type dnsSessions struct {
	mu    sync.Mutex
	tests map[string]probeSession
}
type probeSession struct {
	admin int64
	until time.Time
	hosts []string
}

func (d *dnsSessions) get(id string, admin int64) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.tests[id]
	if p.admin != admin || time.Now().After(p.until) {
		return nil
	}
	return p.hosts
}
func (d *dnsSessions) add(id string, admin int64, hosts []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.tests == nil {
		d.tests = map[string]probeSession{}
	}
	for k, p := range d.tests {
		if time.Now().After(p.until) {
			delete(d.tests, k)
		}
	}
	d.tests[id] = probeSession{admin, time.Now().Add(2 * time.Minute), hosts}
}

var testIDPattern = regexp.MustCompile("^[a-z0-9]{8,32}$")
var probeHostPattern = regexp.MustCompile(`^[a-z0-9]{8,32}-[aq][0-9]{2}\.t\.dnsleak\.dev$`)

type resolverObservation struct {
	IP       string `json:"ip"`
	Operator string `json:"operator"`
	Org      string `json:"org"`
	Country  string `json:"country"`
}
type dnsReport struct {
	TestID     string                `json:"testId"`
	Hostnames  []string              `json:"hostnames,omitempty"`
	Resolvers  []resolverObservation `json:"resolvers,omitempty"`
	Incomplete bool                  `json:"incomplete"`
	Truncated  bool                  `json:"truncated"`
}

func (s *server) dnsExposure(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TestID string `json:"testId"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256)
	if !decodeJSON(w, r, &in) {
		return
	}
	admin := adminFrom(r.Context()).ID
	path := "new"
	if in.TestID != "" {
		if len(s.dnsTests.get(in.TestID, admin)) == 0 {
			writeError(w, 400, "bad_dns_test", "expired test")
			return
		}
		path = "result/" + in.TestID
	}
	if !s.dnsLimiter.allow("exposure", time.Now()) {
		writeError(w, 429, "rate_limited", "too many tests")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dnsTimeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://dnsleak.dev/api/"+path, nil)
	req.Header.Set("Accept", "application/json")
	fail := func() { writeError(w, 502, "dns_test_failed", "DNS observation unavailable") }
	res, err := dnsHTTP.Do(req)
	if err != nil {
		fail()
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		fail()
		return
	}
	var out dnsReport
	data, err := io.ReadAll(io.LimitReader(res.Body, 131073))
	if err != nil || len(data) > 131072 || json.Unmarshal(data, &out) != nil || !testIDPattern.MatchString(out.TestID) {
		fail()
		return
	}
	if in.TestID == "" {
		if len(out.Hostnames) == 0 || len(out.Hostnames) > 24 {
			fail()
			return
		}
		for _, h := range out.Hostnames {
			if !probeHostPattern.MatchString(h) || !strings.HasPrefix(h, out.TestID+"-") {
				fail()
				return
			}
		}
		s.dnsTests.add(out.TestID, admin, out.Hostnames)
		writeJSON(w, 200, dnsReport{TestID: out.TestID})
		return
	}
	if out.TestID != in.TestID {
		fail()
		return
	}
	out.Hostnames = nil
	for _, v := range out.Resolvers {
		if _, err := netip.ParseAddr(v.IP); err != nil {
			fail()
			return
		}
	}
	writeJSON(w, 200, out)
}

func (s *server) dnsProbe(w http.ResponseWriter, r *http.Request) {
	hosts := s.dnsTests.get(chi.URLParam(r, "test"), adminFrom(r.Context()).ID)
	if len(hosts) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src https://*.t.dnsleak.dev; sandbox; frame-ancestors 'self'; base-uri 'none'; form-action 'none'")
	io.WriteString(w, "<!doctype html><title>DNS</title>")
	for _, h := range hosts {
		fmt.Fprintf(w, `<img crossorigin="anonymous" referrerpolicy="no-referrer" alt="" src="https://%s/">`, h)
	}
}
