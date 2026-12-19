package compile

import (
	"encoding/base64"
	"strings"
	"testing"

	"panel/internal/panel/store"
)

func TestWireGuardPeerSeparation(t *testing.T) {
	ib := store.Inbound{ID: 1, Protocol: "wireguard", Enabled: true, Port: 51820, Settings: store.InboundSettings{WireGuardSeed: base64.StdEncoding.EncodeToString([]byte("12345678901234567890123456789012"))}}
	users := []store.User{{ID: 1, UUID: "one"}, {ID: 65537, UUID: "two"}}
	config, err := Xray([]store.Inbound{ib}, users, "127.0.0.1:32001", Routing{Final: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(config), ib.Settings.WireGuardSeed) {
		t.Fatal("seed sent to node")
	}
	seen := map[string]bool{}
	for _, u := range users {
		key, ips, err := wgPeer(ib, u)
		if err != nil {
			t.Fatal(err)
		}
		priv := base64.StdEncoding.EncodeToString(key.Bytes())
		pub := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
		if strings.Contains(string(config), priv) || !strings.Contains(string(config), pub) {
			t.Fatal("incorrect node keys")
		}
		profile, err := WireGuardProfile(ib, u, "[2001:db8::1]:51820")
		if err != nil || !strings.Contains(profile, priv) || strings.Contains(profile, ib.Settings.WireGuardSeed) {
			t.Fatal("incorrect client profile")
		}
		for _, v := range append(ips, pub) {
			if seen[v] || !strings.Contains(string(config), v) {
				t.Fatal("duplicate or missing peer data")
			}
			seen[v] = true
		}
	}
	ib.Settings.WireGuardSeed = ""
	if _, err := Xray([]store.Inbound{ib}, users, "127.0.0.1:32001", Routing{Final: "direct"}); err == nil {
		t.Fatal("missing seed accepted")
	}
}
