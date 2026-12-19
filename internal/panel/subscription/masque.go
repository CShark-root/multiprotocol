package subscription

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/url"

	"panel/internal/panel/compile"
	"panel/internal/panel/store"
)

func masqueHeaders(ib store.Inbound, u store.User) map[string]string {
	auth := compile.Email(u.ID) + ":" + compile.MasquePassword(ib, u)
	return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(auth))}
}

func masqueLink(ib store.Inbound, u store.User, host string) string {
	t := ib.Settings.TLS
	headers, _ := json.Marshal(masqueHeaders(ib, u))
	q := url.Values{}
	q.Set("type", "masque")
	q.Set("security", "tls")
	q.Set("sni", t.SNI)
	q.Set("alpn", compile.MasqueALPN(ib.Protocol))
	q.Set("headers", string(headers))
	if !t.DomainCert {
		q.Set("pcs", t.PinSHA256)
	}
	return "masque://" + endpoint(ib, host) + "/?" + q.Encode() + "#" + fragment(ib, u)
}

// MasqueConfig is a complete, single-server Xray client profile for clients
// supporting custom JSON. No automatic direct fallback.
func MasqueConfig(ib store.Inbound, u store.User, host string) ([]byte, error) {
	if !ib.Enabled || !compile.IsMasque(ib.Protocol) || !usable(ib) || !u.InSubscription(ib.ID) {
		return nil, ErrNoCompatibleInbound
	}
	t := ib.Settings.TLS
	tls := map[string]any{"serverName": t.SNI, "alpn": []string{compile.MasqueALPN(ib.Protocol)}}
	if !t.DomainCert {
		tls["pinnedPeerCertSha256"] = t.PinSHA256
	}
	h, _, err := net.SplitHostPort(endpoint(ib, host))
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"tag": "proxy", "protocol": "masque",
		"settings": map[string]any{"address": h, "port": ib.Port, "remoteDNS": []string{"1.1.1.1"}},
		"streamSettings": map[string]any{
			"network": "masque", "security": "tls", "tlsSettings": tls,
			"masqueSettings": map[string]any{"headers": masqueHeaders(ib, u)},
		},
	}
	return json.MarshalIndent(map[string]any{
		"remarks":   ib.Remark,
		"inbounds":  []any{map[string]any{"listen": "127.0.0.1", "port": 10808, "protocol": "socks", "settings": map[string]any{"udp": true}}},
		"outbounds": []any{out},
	}, "", "  ")
}
