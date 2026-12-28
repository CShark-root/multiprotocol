package compile

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"panel/internal/panel/geo"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
)

func TestDNSPolicy(t *testing.T) {
	s := routing.Defaults()
	s.Presets.BlockAds = true
	s.DNS.Local = true
	s.DNS.AdsDNSOnly = true
	s.DNS.Allow = []string{"ok.ads.test"}
	s.DNS.Deny = []string{"ads.test", "other.test"}
	sites := map[string]geo.Site{"category-ads-all": {Domains: []geo.Domain{{Kind: geo.KindSuffix, Value: "ads.test"}}}}
	rt := NewRouting(s, "", nil, sites, nil)
	main := rt.ForServer(routing.MainServer, "", nil)
	if !main.DNS.UseGeo || rt.DNS.UseGeo {
		t.Fatal("wrong GeoSite scope")
	}
	deny := false
	for _, rule := range main.Rules {
		if rule.AdsPreset {
			t.Fatal("duplicate GeoSite block")
		}
		if rule.Name == "preset:dns-deny" {
			deny = true
			if len(rule.Match) != 1 || rule.Match[0] != "domain:other.test" {
				t.Fatal(rule)
			}
		}
	}
	if !deny {
		t.Fatal("missing manual block")
	}
	node := rt.ForNode().ForServer("2", "", nil)
	for _, r := range node.Rules {
		if r.AdsPreset {
			return
		}
	}
	t.Fatal("remote lost protection")
}

func TestTunnelDNS(t *testing.T) {
	ib := store.Inbound{ID: 1, Protocol: "wireguard", Enabled: true, Port: 51820, Settings: store.InboundSettings{WireGuardSeed: base64.StdEncoding.EncodeToString([]byte("12345678901234567890123456789012"))}}
	rt := DefaultRouting()
	rt.DNS.Local = true
	rt.DNS.LocalPort = 18053
	b, err := Xray([]store.Inbound{ib}, []store.User{{ID: 1, UUID: "one"}}, "127.0.0.1:32001", rt)
	if err != nil || !bytes.Contains(b, []byte(`"protocol": "dns"`)) {
		t.Fatal("no DNS outbound", err)
	}
	if bin := os.Getenv("PANEL_TEST_XRAY"); bin != "" {
		p := filepath.Join(t.TempDir(), "tunnel.json")
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(bin, "run", "-test", "-c", p).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
}
