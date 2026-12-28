package localdns

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"panel/internal/panel/geo"
	"panel/internal/panel/routing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/dns-message"}}, Body: io.NopCloser(strings.NewReader(body))}
}
func TestFirstValid(t *testing.T) {
	old := upstream
	defer func() { upstream = old }()
	started := make(chan struct{})
	cancelled := make(chan struct{})
	bad := make(chan struct{})
	upstream = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var m dns.Message
		if err := m.Unpack(b); err != nil {
			return nil, err
		}
		m.Response = true
		switch req.URL.Host {
		case "slow":
			close(started)
			<-req.Context().Done()
			close(cancelled)
			return nil, req.Context().Err()
		case "broken":
			m.RCode = dns.RCodeServerFailure
			close(bad)
		case "fast":
			<-started
			<-bad
			m.RCode = dns.RCodeNameError
		}
		wire, err := m.Pack()
		return response(string(wire)), err
	})}
	r := resolver{providers: []provider{{url: "https://slow"}, {url: "https://broken"}, {url: "https://fast"}}}
	q := dns.Question{Name: dns.MustNewName("example.org."), Type: dns.TypeA, Class: dns.ClassINET}
	m, err := r.query(q)
	if err != nil || m.RCode != dns.RCodeNameError || r.providers[2].wins.Load() != 1 {
		t.Fatal(err, m.RCode)
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("slow request not cancelled")
	}
}

func TestHaGeZiRefresh(t *testing.T) {
	var data strings.Builder
	fmt.Fprintln(&data, "# Number of entries: 1000")
	for i := range 1000 {
		fmt.Fprintf(&data, "*.ad%d.example.org\n", i)
	}
	body := data.String()
	old := download
	defer func() { download = old }()
	download = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://cdn.jsdelivr.net/gh/hagezi/dns-blocklists@latest/wildcard/multi.txt" {
			t.Fatal(req.URL)
		}
		return response(body), nil
	})}
	r := resolver{config: routing.DNSSettings{Filter: "multi", Allow: []string{"ok.ad1.example.org"}}}
	dir := t.TempDir()
	path := filepath.Join(dir, "hagezi-multi.txt")
	if err := r.ads.refresh(t.Context(), dir, path, "multi"); err != nil {
		t.Fatal(err)
	}
	if !r.denied("sub.ad1.example.org") || !r.denied("ad1.example.org") || r.denied("ok.ad1.example.org") || r.denied("example.org") {
		t.Fatal("bad suffix handling")
	}
	tif := strings.ReplaceAll(body, "*.ad", "*.risk")
	download = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/gh/hagezi/dns-blocklists@latest/wildcard/tif.medium.txt" {
			return response(tif), nil
		}
		return response(body), nil
	})}
	r.config.Allow = append(r.config.Allow, "safe.risk1.example.org")
	if err := r.threat.refresh(t.Context(), dir, filepath.Join(dir, "hagezi-tif.medium.txt"), "tif.medium"); err != nil {
		t.Fatal(err)
	}
	if !r.denied("sub.risk1.example.org") || r.denied("safe.risk1.example.org") || !r.denied("ad1.example.org") {
		t.Fatal("combined filters")
	}
	body = body[:len(body)/2]
	if r.ads.refresh(t.Context(), dir, path, "multi") == nil || !r.denied("ad999.example.org") {
		t.Fatal("partial file replaced list")
	}
	saved, err := os.ReadFile(path)
	if err != nil || string(saved) != data.String() {
		t.Fatal("broken disk cache")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	other := resolver{config: r.config}
	other.ads.startList(ctx, dir, "multi")
	if !other.denied("ad999.example.org") {
		t.Fatal("restart lost list")
	}
}

func TestFeedNormalization(t *testing.T) {
	for _, s := range []string{"EXAMPLE.ORG", "a.b", "-._", "xn--p1ai.test", "a..test", "a.test.", ".invalid", "single", "bad/path.test", "a.é", strings.Repeat("x", 63) + ".org", strings.Repeat("x", 64) + ".org", strings.Repeat("x.", 128) + "test"} {
		b := []byte(s)
		want := len(s) <= 253 && listName.MatchString(strings.ToLower(s))
		if got := normalizeLabel(b); got != want || got && string(b) != strings.ToLower(s) {
			t.Fatal(s, got, want)
		}
	}
}

func TestFeedReuse(t *testing.T) {
	dir := t.TempDir()
	var body strings.Builder
	fmt.Fprintln(&body, "# Number of entries: 10000")
	for i := range 10000 {
		fmt.Fprintf(&body, "*.AD%d.example.org\n", i)
	}
	for _, name := range []string{"multi", "pro"} {
		if err := os.WriteFile(filepath.Join(dir, "hagezi-"+name+".txt"), []byte(body.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := Server{Dir: dir}
	defer s.Close()
	d := routing.DNSSettings{Upstream: "google", Local: true, Filter: "multi"}
	if _, err := s.Configure(d, geo.Site{}); err != nil {
		t.Fatal(err)
	}
	first := s.state.Load().ads.list.Load()
	if first == nil || !first.contains("ad0.example.org") || !first.contains("ad9999.example.org") {
		t.Fatal("missing entries")
	}
	d.QueryLog = true
	if _, err := s.Configure(d, geo.Site{}); err != nil || s.state.Load().ads.list.Load() != first {
		t.Fatal("reparsed unchanged list", err)
	}
	d.Filter = "pro"
	if _, err := s.Configure(d, geo.Site{}); err != nil || s.state.Load().ads.list.Load() == first || s.Inspect("ad0.example.org") != "ads" {
		t.Fatal("reused wrong list", err)
	}
}

func TestLocalSettings(t *testing.T) {
	s := routing.Defaults()
	s.DNS.Local = true
	s.DNS.Resolvers = []string{"quad9", "google", "quad9", s.DNS.Upstream}
	d, err := routing.Normalize(s, nil)
	if err != nil || len(d.DNS.Resolvers) != 2 {
		t.Fatal(d.DNS, err)
	}
	for _, bad := range []string{"system", "yandex", "https://localhost/dns-query", "bad"} {
		s.DNS.Resolvers = []string{bad}
		if _, err := routing.Normalize(s, nil); err == nil {
			t.Fatal(bad)
		}
	}
	s.DNS.Resolvers = nil
	for _, name := range []string{"tif", "tif.medium", "tif.mini"} {
		s.DNS.Threat = name
		if _, err := routing.Normalize(s, nil); err != nil {
			t.Fatal(err)
		}
	}
	s.DNS.Threat = "multi"
	if _, err := routing.Normalize(s, nil); err == nil {
		t.Fatal("invalid threat list accepted")
	}
	s.DNS.Threat = ""
	s.DNS.Filter = "../ads"
	if _, err := routing.Normalize(s, nil); err == nil {
		t.Fatal("unknown list accepted")
	}
}
