package subscription

import (
	"errors"
	"strconv"

	"panel/internal/panel/store"
)

var ErrNoCompatibleInbound = errors.New("no compatible enabled VPN connections")

// Check optional settings before indexing data from older snapshots.
func usable(ib store.Inbound) bool {
	s := ib.Settings
	switch ib.Protocol {
	case "vless", "trojan", "vless-sb":
		return s.Reality != nil && len(s.Reality.ServerNames) > 0 && len(s.Reality.ShortIDs) > 0 && (ib.Transport != "grpc" || s.GRPC != nil) && (ib.Transport != "xhttp" || s.XHTTP != nil)
	case "shadowsocks":
		return s.Shadowsocks != nil
	case "shadowtls":
		return s.Shadowsocks != nil && s.ShadowTLS != nil
	case "hysteria2":
		return s.Hysteria != nil
	case "masque", "masque-h2":
		return s.TLS != nil && s.TLS.SNI != "" && (s.TLS.DomainCert || len(s.TLS.PinSHA256) == 64)
	case "tuic", "anytls":
		return s.TLS != nil
	case "vmess":
		return ib.Transport != "ws" || s.WS != nil
	}
	return false
}

// Reserve names for generated groups and all legs of chained proxies.
type profileNames map[string]bool

func (used profileNames) take(base string, shadow bool) string {
	if base == "" {
		base = "Server"
	}
	name := base
	for n := 2; used[name] || shadow && used[name+" (shadowtls)"]; n++ {
		name = base + " " + strconv.Itoa(n)
	}
	used[name] = true
	if shadow {
		used[name+" (shadowtls)"] = true
	}
	return name
}
