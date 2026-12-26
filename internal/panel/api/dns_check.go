package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/idna"

	"panel/internal/panel/routing"
)

type dnsCheckResult struct {
	Provider  string   `json:"provider"`
	ElapsedMS int64    `json:"elapsedMs"`
	Status    string   `json:"status"`
	Answers   []string `json:"answers"`
}

const (
	dnsTimeout      = 5 * time.Second
	dnsMaxWire      = 65535
	dnsMaxAddresses = 32
)

// Queries always go to the server's own resolver and these three preset IPs.
// Never use the submitted name as a URL, a proxy, or a redirect destination.
var dnsHTTP = &http.Client{
	Transport: &http.Transport{
		ForceAttemptHTTP2:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 8192,
		IdleConnTimeout:        30 * time.Second,
		MaxConnsPerHost:        4,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Timeout:       dnsTimeout,
}

func dnsName(input string) (string, bool) {
	name, err := idna.Lookup.ToASCII(strings.TrimSpace(input))
	name = strings.TrimSuffix(name, ".")
	if err != nil || len(name) > 253 || !strings.Contains(name, ".") || net.ParseIP(name) != nil {
		return "", false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
	}
	return name, true
}

func (s *server) checkDNS(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Domain string `json:"domain"`
		Type   string `json:"type"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if !decodeJSON(w, r, &input) {
		return
	}
	domain, ok := dnsName(input.Domain)
	if !ok || (input.Type != "A" && input.Type != "AAAA") {
		writeError(w, 400, "bad_dns_query", "expected a domain and A or AAAA")
		return
	}
	// Bound total work on this panel even when several admins share a session.
	if !s.dnsLimiter.allow("panel", time.Now()) {
		writeError(w, 429, "rate_limited", "too many DNS checks")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dnsTimeout)
	defer cancel()
	results := compareDNS(ctx, domain, input.Type, net.DefaultResolver, dnsHTTP)
	writeJSON(w, http.StatusOK, map[string]any{"domain": domain, "type": input.Type, "results": results})
}

type ipResolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

func compareDNS(ctx context.Context, domain, kind string, system ipResolver, client *http.Client) []dnsCheckResult {
	results := []dnsCheckResult{{Provider: "system"}, {Provider: "cloudflare"}, {Provider: "google"}, {Provider: "quad9"}}
	network, typ := "ip4", dnsmessage.TypeA
	if kind == "AAAA" {
		network, typ = "ip6", dnsmessage.TypeAAAA
	}
	host := domain + "."
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			start := time.Now()
			result := &results[i]
			var addresses []netip.Addr
			if result.Provider == "system" {
				var err error
				addresses, err = system.LookupNetIP(ctx, network, host)
				result.Status = dnsStatus(err)
			} else {
				addresses, result.Status = queryDoH(ctx, client, routing.DNSUpstreams[result.Provider], host, typ)
			}
			result.ElapsedMS = time.Since(start).Milliseconds()
			result.Answers = []string{}
			if result.Status != "ok" {
				return
			}
			for _, ip := range addresses {
				if !ip.IsValid() || (ip.Is4() != (kind == "A")) {
					continue
				}
				value := ip.String()
				if !slices.Contains(result.Answers, value) {
					result.Answers = append(result.Answers, value)
				}
				if len(result.Answers) == dnsMaxAddresses {
					break
				}
			}
			if len(result.Answers) == 0 {
				result.Status = "noRecord"
			}
		})
	}
	wg.Wait()
	return results
}

func dnsStatus(err error) string {
	var network net.Error
	var dns *net.DNSError
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return "timeout"
	case errors.As(err, &dns) && dns.IsNotFound:
		return "noRecord"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "unreachable"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	default:
		return "network"
	}
}

func queryDoH(ctx context.Context, client *http.Client, preset, host string, typ dnsmessage.Type) ([]netip.Addr, string) {
	name, err := dnsmessage.NewName(host)
	if err != nil {
		return nil, "invalid"
	}
	question := dnsmessage.Question{Name: name, Type: typ, Class: dnsmessage.ClassINET}
	msg := dnsmessage.Message{Header: dnsmessage.Header{RecursionDesired: true}, Questions: []dnsmessage.Question{question}}
	wire, err := msg.Pack()
	if err != nil {
		return nil, "invalid"
	}

	var tlsFailed atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) { tlsFailed.Store(err != nil) },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, preset, bytes.NewReader(wire))
	if err != nil {
		return nil, "invalid"
	}
	const media = "application/dns-message"
	req.Header.Set("Accept", media)
	req.Header.Set("Content-Type", media)
	resp, err := client.Do(req)
	if err != nil {
		status := dnsStatus(err)
		if status == "network" && tlsFailed.Load() {
			return nil, "tls"
		}
		return nil, status
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "http"
	}
	if content, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); content != media {
		return nil, "invalid"
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, dnsMaxWire+1))
	if err != nil {
		return nil, dnsStatus(err)
	}
	if len(body) > dnsMaxWire {
		return nil, "invalid"
	}
	return parseDNSAnswer(body, question)
}

// Accept only addresses belonging to the requested name or its CNAME chain.
func parseDNSAnswer(body []byte, question dnsmessage.Question) ([]netip.Addr, string) {
	var msg dnsmessage.Message
	if msg.Unpack(body) != nil || !msg.Response || msg.Truncated || msg.ID != 0 || msg.OpCode != 0 || len(msg.Questions) != 1 {
		return nil, "invalid"
	}
	q := msg.Questions[0]
	if !strings.EqualFold(q.Name.String(), question.Name.String()) || q.Type != question.Type || q.Class != question.Class {
		return nil, "invalid"
	}
	if msg.RCode == dnsmessage.RCodeNameError {
		return nil, "noRecord"
	}
	if msg.RCode != dnsmessage.RCodeSuccess {
		return nil, "resolver"
	}

	aliases := map[string]string{}
	ips := map[string][]netip.Addr{}
	for _, rr := range msg.Answers {
		if rr.Header.Class != dnsmessage.ClassINET {
			continue
		}
		owner := strings.ToLower(rr.Header.Name.String())
		switch v := rr.Body.(type) {
		case *dnsmessage.CNAMEResource:
			aliases[owner] = strings.ToLower(v.CNAME.String())
		case *dnsmessage.AResource:
			if q.Type == dnsmessage.TypeA {
				ips[owner] = append(ips[owner], netip.AddrFrom4(v.A))
			}
		case *dnsmessage.AAAAResource:
			if q.Type == dnsmessage.TypeAAAA {
				ips[owner] = append(ips[owner], netip.AddrFrom16(v.AAAA))
			}
		}
	}
	name := strings.ToLower(question.Name.String())
	for i := 0; i <= len(aliases); i++ {
		next, ok := aliases[name]
		if !ok {
			if len(ips[name]) == 0 {
				return nil, "noRecord"
			}
			return ips[name], "ok"
		}
		name = next
	}
	return nil, "invalid"
}
