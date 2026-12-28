package compile

import (
	"panel/internal/panel/routing"
	"testing"
)

func TestLocalDNSPaths(t *testing.T) {
	rt := DefaultRouting()
	d := &rt.DNS
	d.Local = true
	d.LocalPort = 18053
	d.Upstream = "google"
	d.Resolvers = []string{"quad9"}
	d.Deny = []string{"ads.test"}
	d.Allow = []string{"safe.ads.test"}
	for strategy, want := range map[string]string{routing.OnlyIPv4: "ForceIPv4", routing.BothIPs: "ForceIP", routing.PreferIPv4: "ForceIPv4v6"} {
		d.Strategy = strategy
		for _, raw := range xrayOutbounds(rt, nil) {
			o := raw.(map[string]any)
			if o["protocol"] != "freedom" {
				continue
			}
			expected := want
			if o["tag"] == routing.IPv4 {
				expected = "ForceIPv4"
			}
			if got := o["streamSettings"].(map[string]any)["sockopt"].(map[string]any)["domainStrategy"]; got != expected {
				t.Fatalf("%v: got %v want %v", o["tag"], got, expected)
			}
		}
	}
	if xrayDNS(*d)["servers"].([]any)[0] != "tcp+local://127.0.0.1:18053" {
		t.Fatal("wrong Xray resolver")
	}
	sb, _ := singboxDNS(*d)
	_, _, hy := hysteriaRouting(rt)
	if sb["server_port"] != 18053 || hy["tcp"].(map[string]any)["addr"] != "127.0.0.1:18053" {
		t.Fatal(sb, hy)
	}
	for domain, mode := range map[string]string{"sub.ads.test": "deny", "safe.ads.test": "allow", "notads.test": "local"} {
		if dns, m := rt.previewDNS(domain, "xray"); m != mode || dns != "google + quad9" {
			t.Fatal(domain, m, dns)
		}
	}
	d.Hosts = []routing.DNSHost{{Name: "ads.test", IP: "192.0.2.1"}}
	d.Extra = []routing.DNSExtra{{Server: "quad9", Domains: []string{"domain:extra.test"}}}
	for _, core := range []string{"xray", "singbox"} {
		if _, m := rt.previewDNS("ads.test", core); m != "hosts" {
			t.Fatal(core, m)
		}
		if _, m := rt.previewDNS("extra.test", core); m != "extra" {
			t.Fatal(core, m)
		}
	}
	if _, m := rt.previewDNS("ads.test", "hysteria"); m != "deny" {
		t.Fatal(m)
	}
	d.Strategy = routing.PreferIPv4
	node := rt.ForNode()
	if _, m := node.previewDNS("sub.ads.test", "xray"); m != "main" || node.DNS.LocalPort != 0 || freedomStrategy(node.DNS) != "UseIPv4v6" {
		t.Fatal(m, node.DNS)
	}
}
