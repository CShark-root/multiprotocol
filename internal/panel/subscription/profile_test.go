package subscription

import (
	"encoding/json"
	"panel/internal/panel/store"
	"testing"
)

func TestNoDirectFallback(t *testing.T) {
	for _, build := range []func([]store.Inbound, store.User, string, string) ([]byte, error){SingBoxConfig, MihomoConfig} {
		list := []store.Inbound{{Enabled: true, Protocol: "vless", Settings: store.InboundSettings{Reality: &store.RealitySettings{}}}, {Enabled: true, Protocol: "shadowtls"}, {Enabled: true, Protocol: "hysteria2"}, {Enabled: true, Protocol: "tuic"}, {Protocol: "vmess", Enabled: false}}
		if b, err := build(list, user, "example.org", ""); err != ErrNoCompatibleInbound || len(b) != 0 {
			t.Fatal("generated direct profile for unusable inbounds")
		}
		if len(Links(list, user, "example.org")) != 0 {
			t.Fatal("malformed links")
		}
	}
}

func TestReservedProfileNames(t *testing.T) {
	var list []store.Inbound
	for _, name := range []string{"direct", "auto", "proxy", "same", "same", "same 2", "VPN", "Авто", "DIRECT", "chain (shadowtls)"} {
		list = append(list, store.Inbound{Protocol: "vmess", Transport: "tcp", Port: 443, Enabled: true, Remark: name})
	}
	list = append(list, store.Inbound{Protocol: "shadowtls", Enabled: true, Remark: "chain", Port: 8443, Settings: store.InboundSettings{ShadowTLS: &store.ShadowTLSSettings{Handshake: "example.org:443"}, Shadowsocks: &store.ShadowsocksSettings{Method: "method"}}})
	b, err := SingBoxConfig(list, user, "example.org", "")
	var sb struct {
		Outbounds []struct{ Tag, Detour string }
	}
	if err != nil || json.Unmarshal(b, &sb) != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, o := range sb.Outbounds {
		if seen[o.Tag] {
			t.Fatal("duplicate tag", o.Tag)
		}
		seen[o.Tag] = true
		if o.Detour != "" && o.Detour != "chain 2 (shadowtls)" {
			t.Fatal("wrong detour", o.Detour)
		}
	}
	b, err = MihomoConfig(list, user, "example.org", "")
	var mh struct{ Proxies []struct{ Name string } }
	if err != nil || json.Unmarshal(b, &mh) != nil {
		t.Fatal(err)
	}
	seen = map[string]bool{"VPN": true, "Авто": true, "DIRECT": true}
	for _, p := range mh.Proxies {
		if seen[p.Name] {
			t.Fatal("duplicate proxy", p.Name)
		}
		seen[p.Name] = true
	}
}
