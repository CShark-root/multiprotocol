package nodeagent

import (
	"bytes"
	"encoding/json"
	"testing"

	"panel/internal/panel/routing"
)

func TestAgentLocalDNS(t *testing.T) {
	a := Agent{dataDir: t.TempDir()}
	defer a.resolver.Close()
	d := routing.DNSSettings{Upstream: "google", Local: true, Deny: []string{"ads.test"}, QueryLog: true}
	data, _ := json.Marshal(d)
	input := map[string][]byte{"localdns": data,
		"xray":     []byte(`{"dns":{"servers":["tcp+local://127.0.0.1:65536"]},"other":65536}`),
		"singbox":  []byte(`{"dns":{"servers":[{"server":"127.0.0.1","server_port":65536}]}}`),
		"hysteria": []byte(`{"instances":[{"server":{"resolver":{"type":"tcp","tcp":{"addr":"127.0.0.1:65536","timeout":"5s"}}}}]}`)}
	out, err := a.dnsConfigs(input)
	if err != nil {
		t.Fatal(err)
	}
	if a.resolver.Inspect("x.ads.test") != "deny" || a.resolver.Stats().Logging || out["localdns"] != nil {
		t.Fatal("agent policy")
	}
	if !bytes.Contains(out["xray"], []byte(`"other": 65536`)) {
		t.Fatal("unrelated field changed")
	}
	for k, b := range out {
		if !json.Valid(b) || bytes.Contains(b, []byte(":65536")) || bytes.Contains(b, []byte(`"server_port": 65536`)) || !bytes.Contains(input[k], []byte("65536")) {
			t.Fatal(k)
		}
	}
	a.resolver.Close()
	if _, err := a.dnsConfigs(input); err != nil {
		t.Fatal("offline restart", err)
	}
	input["singbox"] = []byte("{}")
	d.Deny = []string{"changed.test"}
	input["localdns"], _ = json.Marshal(d)
	if _, err := a.dnsConfigs(input); err == nil {
		t.Fatal("accepted invalid template")
	}
	if a.resolver.Inspect("ads.test") != "deny" || a.resolver.Inspect("changed.test") != "pass" {
		t.Fatal("rejected template changed the running DNS policy")
	}
	a.resolver.Close()
	if _, err := a.dnsConfigs(input); err == nil || a.resolver.Stats().Active {
		t.Fatal("invalid initial template activated the resolver")
	}
}
