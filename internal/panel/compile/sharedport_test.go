package compile

import (
	"encoding/json"
	"testing"

	"panel/internal/agent/sniproxy"
	"panel/internal/panel/store"
)

func TestSharePorts(t *testing.T) {
	re := func(sni string) store.InboundSettings {
		return store.InboundSettings{Reality: &store.RealitySettings{ServerNames: []string{sni}, Target: sni + ":443"}}
	}
	list := []store.Inbound{
		{ID: 1, Protocol: "vless", Port: 443, Enabled: true, Settings: re("www.microsoft.com")},
		{ID: 2, Protocol: "vless-sb", Port: 443, Enabled: true, Settings: re("www.apple.com")},
		{ID: 3, Protocol: "vless-sb", Port: 8443, Enabled: true, Settings: re("www.apple.com")}, // своего Xray нет — сам
	}
	out, cfg, err := SharePorts(list, Routing{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil {
		t.Fatal("no splitter config")
	}
	bad := append([]store.Inbound(nil), list...)
	bad[1].Settings = re("WWW.MICROSOFT.COM")
	if _, _, err := SharePorts(bad, Routing{}, ""); err == nil {
		t.Fatal("ambiguous SNI")
	}
	bad[1].Settings.Reality = nil
	if _, _, err := SharePorts(bad, Routing{}, ""); err == nil {
		t.Fatal("missing Reality accepted")
	}
	if _, err := SingBox(bad, nil, Routing{}); err == nil {
		t.Fatal("missing Reality compiled")
	}
	var c sniproxy.Config
	json.Unmarshal(cfg, &c)
	if len(c.Listeners) != 1 || c.Listeners[0].Listen != ":443" || len(c.Listeners[0].Routes) != 1 || c.Listeners[0].Routes[0].SNI != "www.apple.com" || !c.Listeners[0].Default.ProxyProtocol {
		t.Fatalf("bad config: %s", cfg)
	}
	if !out[0].LocalOnly || out[0].Port == 443 || out[0].Settings.Sockopt == nil || !out[0].Settings.Sockopt.AcceptProxyProtocol {
		t.Fatalf("xray inbound not moved behind the splitter: %+v", out[0])
	}
	if !out[1].LocalOnly || out[1].Port == 443 || out[2].LocalOnly || out[2].Port != 8443 {
		t.Fatalf("sing-box inbounds wrong: %+v %+v", out[1], out[2])
	}
	if list[0].Port != 443 || list[0].Settings.Sockopt != nil {
		t.Fatal("SharePorts changed the input")
	}
	list[1].ID = 4001
	list[2].Port = 61001
	moved, _, err := SharePorts(list, Routing{}, "127.0.0.1:61002", 61003)
	if err != nil || moved[0].Port != 61004 || moved[1].Port != 61005 {
		t.Fatalf("port conflict: %v %v", moved, err)
	}
	if _, cfg, err := SharePorts(list[:1], Routing{}, ""); err != nil || cfg != nil {
		t.Fatal("splitter without vless-sb")
	}
}

func TestSplitSharePorts(t *testing.T) {
	list := []store.Inbound{
		{ID: 1, Protocol: "vless", Transport: "xhttp", Port: 443, Enabled: true, Settings: store.InboundSettings{
			Reality: &store.RealitySettings{ServerNames: []string{"reality.example.org"}}, XHTTP: &store.XHTTPSettings{Path: "/x", Mode: "auto"},
			SplitHTTP: &store.TLSSettings{SNI: "upload.example.org", DomainCert: true, KeyPEM: "key", CertPEM: "cert"}}},
		{ID: 2, Protocol: "vless-sb", Port: 443, Enabled: true, Settings: store.InboundSettings{Reality: &store.RealitySettings{ServerNames: []string{"sb.example.org"}}}},
	}
	out, raw, err := SharePorts(list, Routing{}, "127.0.0.1:61001", 61002)
	if err != nil {
		t.Fatal(err)
	}
	var cfg sniproxy.Config
	if json.Unmarshal(raw, &cfg) != nil || len(cfg.Listeners) != 1 || len(cfg.Listeners[0].Routes) != 2 {
		t.Fatal(string(raw))
	}
	used := map[int]bool{0: true, 443: true, 61001: true, 61002: true}
	for _, port := range []int{out[0].Port, out[1].Port, out[0].SplitTLSBranch, out[0].SplitReceiver} {
		if used[port] {
			t.Fatal("port conflict", port)
		}
		used[port] = true
	}
	if !out[0].LocalOnly || !out[1].LocalOnly || list[0].Port != 443 || list[0].SplitReceiver != 0 {
		t.Fatal("incorrect routing or mutation")
	}
	list[1].Settings.Reality.ServerNames[0] = "UPLOAD.example.org"
	if _, _, err := SharePorts(list, Routing{}, ""); err == nil {
		t.Fatal("SNI clash accepted")
	}
}
