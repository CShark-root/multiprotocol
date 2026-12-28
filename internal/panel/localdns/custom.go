package localdns

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"panel/internal/panel/routing"
)

const customLimit = 8 << 20

type ListStatus struct {
	Rules   int   `json:"rules"`
	Updated int64 `json:"updated"`
	Error   bool  `json:"error"`
}

// Only public HTTPS destinations. Resolve once and dial the vetted address,
// leaving TLS hostname verification to net/http. Never follow redirects.
var publicClient = &http.Client{
	Timeout:       45 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport:     &http.Transport{DialContext: DialPublicHTTPS, DisableKeepAlives: true, MaxResponseHeaderBytes: 32768},
}

var specialRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/3"), netip.MustParsePrefix("168.63.129.16/32"),
}

func publicIP(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, prefix := range specialRanges {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// DialPublicHTTPS connects directly to a vetted public IPv4 address, never
// resolving the name a second time. HTTPS callers must also disable redirects.
func DialPublicHTTPS(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != "443" {
		return nil, errors.New("HTTPS required")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: 6 * time.Second}
	for _, ip := range ips {
		if !publicIP(ip.Unmap()) {
			continue
		}
		conn, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("no public IPv4 destination")
}

func parseFeed(name string, src io.Reader) ([]string, error) {
	if !routing.ValidListURL(name) {
		return parseList(src)
	}
	invalid := errors.New("invalid domain list")
	var domains []string
	limited := &io.LimitedReader{R: src, N: customLimit + 1}
	sc := bufio.NewScanner(limited)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "!") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) == 2 && (parts[0] == "0.0.0.0" || parts[0] == "127.0.0.1" || parts[0] == "::") {
			line = parts[1]
			if line == "localhost" || line == "localhost.localdomain" {
				continue
			}
		}
		if strings.HasPrefix(line, "||") && strings.HasSuffix(line, "^") {
			line = line[2 : len(line)-1]
		}
		line = strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(line), "*."), ".")
		if _, err := netip.ParseAddr(line); err == nil || len(line) > 253 || !listName.MatchString(line) || len(domains) >= 300000 {
			return nil, invalid
		}
		domains = append(domains, line)
	}
	if limited.N == 0 || sc.Err() != nil || len(domains) == 0 {
		return nil, invalid
	}
	sortDomains(domains)
	return slices.Compact(domains), nil
}
