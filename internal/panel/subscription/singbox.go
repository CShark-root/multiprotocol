package subscription

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net"
	"strconv"
	"strings"

	"panel/internal/panel/compile"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
)

// SingBoxConfig returns a complete sing-box client config (TUN mode) with
// one outbound per enabled inbound and an "auto" url-test group, so the
// client switches to whatever protocol currently works.
//
// Xray REALITY requires a client with the SagerNet/sing-box#4520 fix.
func SingBoxConfig(inbounds []store.Inbound, u store.User, host, client string) ([]byte, error) {
	return SingBoxProfile(inbounds, u, host, client, false)
}

func SingBoxProfile(inbounds []store.Inbound, u store.User, host, client string, fakeIP bool) ([]byte, error) {
	var outbounds []any
	var tags []string
	used := profileNames{"direct": true, "auto": true, "proxy": true, "tun-in": true}
	for _, ib := range inbounds {
		if !ib.Enabled || !u.InSubscription(ib.ID) || ExcludedByQuota(ib, u) || !usable(ib) {
			continue
		}
		obs := singboxOutbounds(ib, u, host)
		if len(obs) == 0 {
			continue
		}
		name := used.take(ib.Remark, len(obs) == 2)
		obs[0]["tag"] = name
		if len(obs) == 2 {
			obs[1]["tag"] = name + " (shadowtls)"
			obs[0]["detour"] = obs[1]["tag"]
		}
		tags = append(tags, name)
		for _, o := range obs {
			outbounds = append(outbounds, o)
		}
	}

	groups := []any{
		map[string]any{"type": "selector", "tag": "proxy", "outbounds": append([]string{"auto"}, tags...), "default": "auto"},
		map[string]any{"type": "urltest", "tag": "auto", "outbounds": tags, "interval": "3m", "tolerance": 100},
	}
	if len(tags) == 0 {
		return nil, ErrNoCompatibleInbound
	}
	cfg := map[string]any{
		"log": map[string]any{"level": "warn"},
		"dns": map[string]any{
			"servers": []any{
				map[string]any{"type": "https", "tag": "dns-remote", "server": "1.1.1.1", "detour": "proxy"},
				map[string]any{"type": "local", "tag": "dns-local"},
			},
			"final": "dns-remote",
		},
		"inbounds": []any{map[string]any{
			"type": "tun", "tag": "tun-in", "address": []string{"172.19.0.1/30", "fdfe:dcba:9876::1/126"},
			"auto_route": true, "strict_route": true, "stack": "mixed",
		}},
		"outbounds": append(append(groups, outbounds...), map[string]any{"type": "direct", "tag": "direct"}),
		"route": map[string]any{
			"auto_detect_interface":   true,
			"default_domain_resolver": "dns-local",
			"final":                   "proxy",
			"rules": []any{
				map[string]any{"action": "sniff"},
				map[string]any{"protocol": "dns", "action": "hijack-dns"},
				map[string]any{"ip_is_private": true, "outbound": "direct"},
			},
		},
	}
	clientRouting(cfg, client)
	if fakeIP && client == routing.ClientAll {
		// Send hostnames through the proxy. The tunnel endpoint itself still
		// resolves through dns-local, avoiding a bootstrap loop.
		d := cfg["dns"].(map[string]any)
		d["servers"] = append(d["servers"].([]any), map[string]any{"type": "fakeip", "tag": "dns-fake", "inet4_range": "198.18.0.0/15", "inet6_range": "fc00::/18"})
		d["rules"] = []any{
			map[string]any{"query_type": []string{"A", "AAAA"}, "action": "route", "server": "dns-fake"},
			map[string]any{"query_type": []string{"HTTPS", "SVCB"}, "action": "predefined", "rcode": "NOERROR"},
		}

	}
	return json.MarshalIndent(cfg, "", "  ")
}

func singboxOutbounds(ib store.Inbound, u store.User, host string) []map[string]any {
	h, portStr, _ := net.SplitHostPort(endpoint(ib, host))
	port, _ := strconv.Atoi(portStr)
	tag := ib.Remark
	o := map[string]any{"tag": tag, "server": h, "server_port": port}
	s := ib.Settings

	reality := func() map[string]any {
		r := s.Reality
		fp := r.Fingerprint
		if ib.Protocol != "vless-sb" {
			// Chrome supplies the hybrid key share required by recent Xray.
			fp = "chrome"
		}
		t := map[string]any{
			"enabled": true, "server_name": r.ServerNames[0],
			"utls":    map[string]any{"enabled": true, "fingerprint": fp},
			"reality": map[string]any{"enabled": true, "public_key": r.PublicKey, "short_id": r.ShortIDs[0]},
		}
		return t
	}
	// Export only the public leaf, even if an imported PEM includes a key.
	setTLS := func(sni string, alpn []string, trusted bool, certPEM string) bool {
		t := map[string]any{"enabled": true, "server_name": sni}
		if !trusted {
			block, _ := pem.Decode([]byte(certPEM))
			if block == nil || block.Type != "CERTIFICATE" {
				return false
			}
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil || cert.VerifyHostname(sni) != nil {
				return false
			}
			leaf := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
			t["certificate"] = []string{string(leaf)}
		}
		if alpn != nil {
			t["alpn"] = alpn
		}
		o["tls"] = t
		return true
	}

	switch ib.Protocol {
	case "vless", "trojan", "vless-sb":
		if (ib.Transport != "tcp" && ib.Transport != "grpc") || s.Reality == nil {
			return nil
		}
		vless := ib.Protocol != "trojan"
		o["type"] = map[bool]string{true: "vless", false: "trojan"}[vless]
		if vless {
			o["uuid"] = u.UUID
			if ib.Transport == "tcp" {
				o["flow"] = "xtls-rprx-vision"
			}
		} else {
			o["password"] = u.UUID
		}
		o["tls"] = reality()
		if ib.Transport == "grpc" {
			o["transport"] = map[string]any{"type": "grpc", "service_name": s.GRPC.ServiceName}
		}
	case "vmess":
		o["type"], o["uuid"], o["security"], o["alter_id"] = "vmess", u.UUID, "auto", 0
		if ib.Transport == "ws" && s.WS != nil {
			o["transport"] = map[string]any{"type": "ws", "path": s.WS.Path}
		}
	case "shadowsocks":
		o["type"], o["method"] = "shadowsocks", s.Shadowsocks.Method
		o["password"] = s.Shadowsocks.ServerPSK + ":" + compile.SSUserKey(u.UUID)
	case "hysteria2":
		o["type"], o["password"] = "hysteria2", u.UUID
		if !setTLS(s.Hysteria.SNI, nil, s.Hysteria.DomainCert, s.Hysteria.CertPEM) {
			return nil
		}
		if s.Hysteria.ObfsPassword != "" {
			o["obfs"] = map[string]any{"type": "salamander", "password": s.Hysteria.ObfsPassword}
		}
		if s.Hysteria.HopPorts != "" {
			o["server_ports"] = []string{strings.Replace(s.Hysteria.HopPorts, "-", ":", 1)}
			interval := s.Hysteria.HopInterval
			if interval <= 0 {
				interval = 30
			}
			o["hop_interval"] = strconv.Itoa(interval) + "s"
		}
	case "tuic":
		o["type"], o["uuid"], o["password"] = "tuic", u.UUID, u.UUID
		o["congestion_control"], o["udp_relay_mode"] = "bbr", "native"
		if !setTLS(s.TLS.SNI, []string{"h3"}, s.TLS.DomainCert, s.TLS.CertPEM) {
			return nil
		}
	case "anytls":
		o["type"], o["password"] = "anytls", u.UUID
		if !setTLS(s.TLS.SNI, nil, s.TLS.DomainCert, s.TLS.CertPEM) {
			return nil
		}
	case "shadowtls":
		hsHost, _, _ := net.SplitHostPort(s.ShadowTLS.Handshake)
		stls := map[string]any{
			"type": "shadowtls", "tag": tag + " (shadowtls)", "server": h, "server_port": port,
			"version": 3, "password": u.UUID,
			"tls": map[string]any{
				"enabled": true, "server_name": hsHost,
				"utls": map[string]any{"enabled": true, "fingerprint": "chrome"},
			},
		}
		inner := map[string]any{
			"type": "shadowsocks", "tag": tag, "method": s.Shadowsocks.Method,
			"password": s.Shadowsocks.ServerPSK + ":" + compile.SSUserKey(u.UUID),
			"detour":   stls["tag"],
		}
		return []map[string]any{inner, stls}
	default:
		return nil
	}
	return []map[string]any{o}
}

// Rule sets the device downloads itself (runetfreedom, updated daily).
const ruleSetBase = "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/sing-box/"

func ruleSet(tag, path string) map[string]any {
	return map[string]any{
		"type": "remote", "tag": tag, "format": "binary", "url": ruleSetBase + path,
		// Through the VPN: GitHub may be unreachable directly.
		"download_detour": "proxy", "update_interval": "1d",
	}
}

// clientRouting adds the device-side split chosen in the panel: Russian
// sites direct (banks and services that dislike foreign IPs keep working),
// or only blocked sites through the VPN.
func clientRouting(cfg map[string]any, mode string) {
	route := cfg["route"].(map[string]any)
	rules := route["rules"].([]any)
	dns := cfg["dns"].(map[string]any)
	switch mode {
	case routing.ClientRuDirect:
		route["rule_set"] = []any{
			ruleSet("geosite-category-ru", "rule-set-geosite/geosite-category-ru.srs"),
			ruleSet("geoip-ru", "rule-set-geoip/geoip-ru.srs"),
		}
		route["rules"] = append(rules,
			map[string]any{"domain_suffix": []string{"ru", "xn--p1ai", "su"}, "outbound": "direct"},
			map[string]any{"rule_set": []string{"geosite-category-ru", "geoip-ru"}, "outbound": "direct"},
		)
		dns["rules"] = []any{
			map[string]any{"domain_suffix": []string{"ru", "xn--p1ai", "su"}, "server": "dns-local"},
			map[string]any{"rule_set": []string{"geosite-category-ru"}, "server": "dns-local"},
		}
	case routing.ClientBlockedOnly:
		route["rule_set"] = []any{
			ruleSet("geosite-ru-blocked", "rule-set-geosite/geosite-ru-blocked.srs"),
			ruleSet("geoip-ru-blocked", "rule-set-geoip/geoip-ru-blocked.srs"),
		}
		route["rules"] = append(rules, map[string]any{"rule_set": []string{"geosite-ru-blocked", "geoip-ru-blocked"}, "outbound": "proxy"})
		route["final"] = "direct"
		dns["rules"] = []any{map[string]any{"rule_set": []string{"geosite-ru-blocked"}, "server": "dns-remote"}}
		dns["final"] = "dns-local"
	}
}
