package api

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestDNSCheckValidationAndRate(t *testing.T) {
	if name, ok := dnsName(" ПРИМЕР.рф. "); !ok || name != "xn--e1afmkfd.xn--p1ai" {
		t.Errorf("IDN: %q, %v", name, ok)
	}
	for _, value := range []string{"localhost", "127.0.0.1", "[::1]", "http://example.org", "user@example.org", "example.org:443", "example.org/", "a..org", "-a.example", "sub.localhost\nfoo", "a%2eexample.org", strings.Repeat("x", 64) + ".org"} {
		if _, ok := dnsName(value); ok {
			t.Errorf("accepted %q", value)
		}
	}
	s := &server{dnsLimiter: newRateLimiter(1, time.Minute)}
	if !s.dnsLimiter.allow("panel", time.Now()) {
		t.Fatal("empty budget")
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"domain":"example.org","type":"A"}`))
	w := httptest.NewRecorder()
	s.checkDNS(w, r)
	if w.Code != 429 {
		t.Errorf("status: %d", w.Code)
	}
}

type dnsRoundTrip func(*http.Request) (*http.Response, error)

func (fn dnsRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

type dnsSystem func(context.Context, string, string) ([]netip.Addr, error)

func (fn dnsSystem) LookupNetIP(ctx context.Context, n, h string) ([]netip.Addr, error) {
	return fn(ctx, n, h)
}

func TestDNSCheckComparison(t *testing.T) {
	for _, kind := range []string{"A", "AAAA"} {
		network, typ, ip := "ip4", dnsmessage.TypeA, netip.MustParseAddr("192.0.2.1")
		var resource dnsmessage.ResourceBody = &dnsmessage.AResource{A: ip.As4()}
		if kind == "AAAA" {
			network, typ, ip = "ip6", dnsmessage.TypeAAAA, netip.MustParseAddr("2001:db8::1")
			resource = &dnsmessage.AAAAResource{AAAA: ip.As16()}
		}
		system := dnsSystem(func(ctx context.Context, n, h string) ([]netip.Addr, error) {
			if n != network || h != "example.org." {
				t.Errorf("wrong system query %s %s", n, h)
			}
			return []netip.Addr{ip, ip}, nil
		})
		client := &http.Client{CheckRedirect: dnsHTTP.CheckRedirect, Transport: dnsRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Method != "POST" || r.URL.Scheme != "https" || r.URL.Path != "/dns-query" || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/dns-message" {
				t.Errorf("unexpected DoH request %s", r.URL)
			}
			data, _ := io.ReadAll(r.Body)
			var msg dnsmessage.Message
			if msg.Unpack(data) != nil || len(msg.Questions) != 1 || msg.Questions[0].Name.String() != "example.org." || msg.Questions[0].Type != typ {
				t.Error("wrong wire query")
				return nil, context.Canceled
			}
			response := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/dns-message"}}}
			msg.Response = true
			switch r.URL.Host {
			case "1.1.1.1":
				canonical := dnsmessage.MustNewName("example.net.")
				msg.Answers = []dnsmessage.Resource{
					{Header: dnsmessage.ResourceHeader{Name: msg.Questions[0].Name, Class: dnsmessage.ClassINET}, Body: &dnsmessage.CNAMEResource{CNAME: canonical}},
					{Header: dnsmessage.ResourceHeader{Name: canonical, Class: dnsmessage.ClassINET}, Body: resource},
				}
			case "8.8.8.8":
				msg.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName("unrelated.org."), Class: dnsmessage.ClassINET}, Body: resource}}
			case "9.9.9.9":
				response.StatusCode = 302
				response.Header.Set("Location", "https://example.org/")
			default:
				t.Error("unexpected network target ", r.URL)
			}
			wire, err := msg.Pack()
			response.Body = io.NopCloser(bytes.NewReader(wire))
			return response, err
		})}
		results := compareDNS(t.Context(), "example.org", kind, system, client)
		if len(results) != 4 {
			t.Fatalf("got %d results", len(results))
		}
		for i, status := range []string{"ok", "ok", "noRecord", "http"} {
			row := results[i]
			if row.Status != status || (status == "ok" && (len(row.Answers) != 1 || row.Answers[0] != ip.String())) {
				t.Errorf("%s %d: %+v", kind, i, row)
			}
		}
	}
}

func TestDNSCheckFailures(t *testing.T) {
	for cause, want := range map[error]string{
		syscall.EHOSTUNREACH: "unreachable", syscall.ENETUNREACH: "unreachable", syscall.ECONNREFUSED: "refused",
	} {
		if got := dnsStatus(&net.OpError{Op: "dial", Net: "tcp", Err: cause}); got != want {
			t.Errorf("DNS error %v: got %s, want %s", cause, got, want)
		}
	}
	for _, tc := range []struct {
		err  error
		want string
	}{{context.Canceled, "canceled"}, {context.DeadlineExceeded, "timeout"}, {&net.DNSError{IsNotFound: true}, "noRecord"}, {io.EOF, "network"}} {
		if got := dnsStatus(tc.err); got != tc.want {
			t.Errorf("%v classified as %s", tc.err, got)
		}
	}
	// Use only a local test endpoint, including an untrusted TLS certificate.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(make([]byte, dnsMaxWire+1))
	}))
	defer srv.Close()
	if _, status := queryDoH(t.Context(), dnsHTTP, srv.URL, "example.org.", dnsmessage.TypeA); status != "tls" {
		t.Errorf("TLS: %s", status)
	}
	if _, status := queryDoH(t.Context(), srv.Client(), srv.URL, "example.org.", dnsmessage.TypeA); status != "invalid" {
		t.Errorf("oversized: %s", status)
	}
}
