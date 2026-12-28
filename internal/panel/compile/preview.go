package compile

import (
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"panel/internal/panel/geo"
	"panel/internal/panel/routing"
)

// RouteQuery describes the destination as seen by the core, after sniffing.
// Resolved is an optional assumption supplied by the administrator, never a lookup.
type RouteQuery struct {
	Target     string `json:"target"`
	Resolved   string `json:"resolved"`
	Network    string `json:"network"`
	Port       int    `json:"port"`
	Core       string `json:"core"`
	User       int64  `json:"user"`
	BitTorrent bool   `json:"bitTorrent"`
	Node       int64  `json:"node"`
}

type PreviewStep struct {
	Rule   string `json:"rule"`
	Index  int    `json:"index"`
	Reason string `json:"reason"`
	Exit   string `json:"exit"`
}

type Preview struct {
	Steps      []PreviewStep `json:"steps"`
	DNS        string        `json:"dns"`
	DNSMode    string        `json:"dnsMode"`
	Strategy   string        `json:"strategy"`
	RemoteWarp bool          `json:"remoteWarp"`
	Skipped    int           `json:"skipped"`
}

// PreviewRoute evaluates first-match precedence without resolving a name or
// contacting an outbound. Uncertain matches remain possible alternatives.
func (rt Routing) PreviewRoute(q RouteQuery, limited bool) Preview {
	target, _ := netip.ParseAddr(q.Target)
	domain := q.Target
	if target.IsValid() {
		domain = ""
	} else {
		target, _ = netip.ParseAddr(q.Resolved)
	}
	result := Preview{Strategy: rt.DNS.Strategy}
	if domain != "" {
		result.DNS, result.DNSMode = rt.previewDNS(domain, q.Core)
		if q.Resolved == "" && result.DNSMode == "hosts" {
			target, _ = netip.ParseAddr(result.DNS)
		}
	}
	// Xray's IPIfNonMatch does a domain-only pass first. See Xray().
	twoPass := q.Core == "xray" && domain != "" && !limited && len(rt.Cascades) == 0
	exit := func(o string) string {
		if q.Core != "xray" && rt.bridgeTarget(o, rt.usesWarp() && rt.Bridge.Port > 0) == routing.Block {
			return routing.Block
		}
		return o
	}
	for pass := 0; pass < 2; pass++ {
		for i, r := range rt.Rules {
			if r.Network != "" && r.Network != q.Network || r.Ports != "" && !slices.ContainsFunc(portRanges(r.Ports), func(p [2]int) bool { return q.Port >= p[0] && q.Port <= p[1] }) {
				continue
			}
			if q.Core == "hysteria" && (len(r.Protocols) > 0 || len(r.Users) > 0) {
				if pass == 0 {
					result.Skipped++
				}
				continue
			}
			if len(r.Protocols) > 0 && !q.BitTorrent {
				continue
			}
			if len(r.Users) > 0 && q.User != 0 && !slices.Contains(r.Users, Email(q.User)) {
				continue
			}
			domains, ips := split(r.Match)
			matched := len(r.Match) == 0
			reason := ""
			if pass == 0 && domain != "" && len(domains) > 0 {
				matched, reason = rt.previewDomain(domains, domain, q.Core)
			}
			if pass == 1 && len(ips) == 0 {
				continue
			}
			if !matched && len(ips) > 0 && (!twoPass || pass == 1) {
				// sing-box's rules have no resolve action for a domain-only request.
				if domain == "" || q.Core != "singbox" {
					if ok, why := rt.previewIP(ips, target); ok {
						matched, reason = true, ""
					} else if reason == "" {
						reason = why
					}
				}
			}
			if !matched && reason == "" {
				continue
			}
			if len(r.Users) > 0 && q.User == 0 {
				reason = "user"
			}
			result.Steps = append(result.Steps, PreviewStep{Rule: r.Name, Index: i + 1, Reason: reason, Exit: exit(r.Outbound)})
			if reason == "" {
				return result
			}
		}
		if !twoPass {
			break
		}
	}
	result.Steps = append(result.Steps, PreviewStep{Exit: exit(rt.Final)})
	return result
}

func (rt Routing) previewIP(entries []string, ip netip.Addr) (bool, string) {
	if !ip.IsValid() {
		return false, "address"
	}
	unknown := ""
	for _, m := range entries {
		if code, ok := strings.CutPrefix(m, "geoip:"); ok {
			ranges, known := rt.IPs[code]
			if !known {
				unknown = "geo"
			}
			if slices.ContainsFunc(ranges, func(p netip.Prefix) bool { return p.Contains(ip) }) {
				return true, ""
			}
		} else if p, err := netip.ParsePrefix(m); err == nil {
			if p.Contains(ip) {
				return true, ""
			}
		} else if addr, err := netip.ParseAddr(m); err == nil && ip == addr {
			return true, ""
		}
	}
	return false, unknown
}

func (rt Routing) previewDomain(entries []string, domain, core string) (bool, string) {
	unknown := ""
	matches := func(kind, value string) bool {
		switch kind {
		case "domain":
			return domain == value || strings.HasSuffix(domain, "."+value)
		case "full":
			return domain == value
		case "keyword":
			return strings.Contains(domain, value)
		case "regexp":
			matched, err := regexp.MatchString(value, domain)
			if err != nil {
				unknown = "geo"
			}
			return matched
		}
		return false
	}
	for _, m := range entries {
		kind, value, _ := strings.Cut(m, ":")
		if core == "hysteria" && (kind == "keyword" || kind == "regexp" || strings.Contains(m, "@")) {
			continue
		}
		if kind != "geosite" {
			if matches(kind, value) {
				return true, ""
			}
			continue
		}
		name, attr, _ := strings.Cut(value, "@")
		site, ok := rt.Sites[name]
		if !ok {
			unknown = "geo"
			continue
		}
		for _, d := range site.Domains {
			if attr != "" && !slices.Contains(d.Attrs, attr) {
				continue
			}
			var k string
			switch d.Kind {
			case geo.KindFull:
				k = "full"
			case geo.KindSuffix:
				k = "domain"
			case geo.KindKeyword:
				k = "keyword"
			case geo.KindRegex:
				k = "regexp"
			default:
				unknown = "geo"
				continue
			}
			if matches(k, d.Value) {
				return true, ""
			}
		}
	}
	return false, unknown
}

// Report configured DNS preference only. Resolver availability and fallback
// responses cannot be determined from static settings.
func (rt Routing) previewDNS(domain, core string) (string, string) {
	if core != "hysteria" {
		for _, h := range rt.DNS.Hosts {
			if h.Name == domain {
				return h.IP, "hosts"
			}
		}
		for _, extra := range rt.DNS.Extra {
			ok, unknown := rt.previewDomain(extra.Domains, domain, core)
			if unknown != "" {
				return "", "geo"
			}
			if ok {
				return extra.Server, "extra"
			}
		}
	}
	if rt.DNS.Local {
		mode := "local"
		if rule := rt.DNS.ManualRule(domain); rule != "" {
			mode = rule
		}
		return strings.Join(append([]string{rt.DNS.Upstream}, rt.DNS.Resolvers...), " + "), mode
	}
	if rt.DNS.Upstream == "custom" {
		return rt.DNS.Custom, "main"
	}
	return rt.DNS.Upstream, "main"
}
