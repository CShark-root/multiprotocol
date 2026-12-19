package subscription

import (
	"encoding/json"
	"panel/internal/panel/store"
	"panel/internal/panel/tlsutil"
	"strings"
	"testing"
)

func TestSingboxPublicCertificateOnly(t *testing.T) {
	const name = "vpn.example.org"
	cert, key, _, err := tlsutil.SelfSignedFor(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"hysteria2", "tuic", "anytls"} {
		ib := store.Inbound{Protocol: p, Enabled: true, Port: 443, Settings: store.InboundSettings{
			Hysteria: &store.HysteriaSettings{CertPEM: cert + key, KeyPEM: key, SNI: name, HopPorts: "20000-20100"},
			TLS:      &store.TLSSettings{CertPEM: cert + key, KeyPEM: key, SNI: name},
		}}
		obs := singboxOutbounds(ib, user, "2001:db8::1")
		if len(obs) != 1 {
			t.Fatal("missing", p)
		}
		tls := obs[0]["tls"].(map[string]any)
		if tls["certificate"].([]string)[0] != cert || tls["insecure"] == true {
			t.Fatal("bad certificate", p)
		}
		b, _ := json.Marshal(obs)
		if strings.Contains(string(b), "PRIVATE KEY") {
			t.Fatal("private key in profile")
		}
		if p == "hysteria2" && obs[0]["hop_interval"] != "30s" {
			t.Fatal("missing default interval")
		}
		ib.Settings.Hysteria.SNI = "other.example"
		ib.Settings.TLS.SNI = "other.example"
		if len(singboxOutbounds(ib, user, "host")) != 0 {
			t.Fatal("mismatched certificate", p)
		}
		ib.Settings.Hysteria.DomainCert = true
		ib.Settings.TLS.DomainCert = true
		tls = singboxOutbounds(ib, user, "host")[0]["tls"].(map[string]any)
		if tls["certificate"] != nil || tls["insecure"] == true {
			t.Fatal("public trust overridden", p)
		}
	}
}
