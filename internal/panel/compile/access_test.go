package compile

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"panel/internal/agent/hysteria"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
)

func TestUnrelatedUserConfigStability(t *testing.T) {
	disabled := sbInbound()
	disabled.ID, disabled.Enabled = 3, false
	ibs := []store.Inbound{inbound(1, "tcp"), sbInbound(), disabled}
	build := func(users ...store.User) (string, string) {
		t.Helper()
		x, err := Xray(ibs, users, "127.0.0.1:19090", DefaultRouting())
		if err != nil {
			t.Fatal(err)
		}
		s, err := SingBox(ibs, users, DefaultRouting())
		if err != nil {
			t.Fatal(err)
		}
		return string(x), string(s)
	}
	base := store.User{ID: 1, UUID: "existing"}
	x0, s0 := build(base)
	other := store.User{ID: 2, UUID: "extra-user", SpeedLimitMbps: 10, GroupIDs: []int64{7}, AllowedInboundIDs: []int64{3, 42}}
	if x, s := build(base, other); x != x0 || s != s0 {
		t.Fatal("disabled or remote listener changed local configs")
	}
	other.GroupIDs, other.AllowedInboundIDs = nil, nil
	other.DeniedInboundIDs = []int64{1, 9}
	if x, s := build(base, other); x != x0 || s != s0 {
		t.Fatal("denied user changed local configs")
	}
	other.DeniedInboundIDs = []int64{9}
	other.SubHidden = []int64{1}
	if x, s := build(base, other); s != s0 || !strings.Contains(x, "speed-u2") || !strings.Contains(x, other.UUID) {
		t.Fatal("hidden Xray listener must retain access and speed limit only on Xray")
	}
	other.DeniedInboundIDs = []int64{1}
	if x, s := build(base, other); x != x0 || !strings.Contains(s, "direct-u2") || !strings.Contains(s, other.UUID) {
		t.Fatal("access and speed limit should move to sing-box")
	}
}

func TestPerInboundCredentials(t *testing.T) {
	// Split users between instances. The third user belongs to an empty group.
	users := []store.User{
		{ID: 1, UUID: "allow-first", GroupIDs: []int64{7}, AllowedInboundIDs: []int64{1, 2}, DeniedInboundIDs: []int64{2}},
		{ID: 2, UUID: "allow-second", DeniedInboundIDs: []int64{1}},
		{ID: 3, UUID: "allow-neither", GroupIDs: []int64{8}},
	}
	x1, x2 := inbound(1, "tcp"), inbound(2, "tcp")
	x2.Protocol = "trojan"
	sb1, sb2 := sbInbound(), sbInbound()
	sb1.ID, sb2.ID = 1, 2
	sb2.Protocol = "tuic"
	sb2.Port++
	x, err := Xray([]store.Inbound{x1, x2}, users, "127.0.0.1:19090", DefaultRouting())
	if err != nil {
		t.Fatal(err)
	}
	sb, err := SingBox([]store.Inbound{sb1, sb2}, users, DefaultRouting())
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range [][]byte{x, sb} {
		var state struct{ Inbounds []json.RawMessage }
		if err := json.Unmarshal(cfg, &state); err != nil || len(state.Inbounds) != 2 {
			t.Fatalf("inbounds: %v, %d", err, len(state.Inbounds))
		}
		for i, ib := range state.Inbounds {
			for j, u := range users {
				if strings.Contains(string(ib), u.UUID) != (i == j) {
					t.Fatalf("unexpected credential mapping for inbound %d and user %d", i, j)
				}
			}
		}
	}

	h1, h2 := hyInbound(), hyInbound()
	h1.ID, h2.ID = 1, 2
	h2.Port++
	shared := store.User{ID: 4, UUID: "allow-both"}
	hy, err := Hysteria([]store.Inbound{h1, h2}, append(users, shared), DefaultRouting())
	if err != nil {
		t.Fatal(err)
	}
	var st hysteria.State
	if err := json.Unmarshal(hy, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Users) != 1 || st.Users[shared.UUID] != "u4" || len(st.Instances) != 2 {
		t.Fatal("shared Hysteria table must only contain globally allowed accounts")
	}
	for i, instance := range st.Instances {
		if len(instance.AdditionalUsers) != 1 || instance.AdditionalUsers[users[i].UUID] != Email(users[i].ID) {
			t.Fatalf("incorrect Hysteria grant on %s", instance.Tag)
		}
	}
}

func TestCascadeCredentialIndependentOfUserGrants(t *testing.T) {
	// Destination servers receive a separate service account. Revoking a
	// user's direct grants must not expose that credential or disable transit.
	const serviceID = "00000000-0000-4000-8000-000000000033"
	rt := Routing{Final: routing.Direct, Cascades: []routing.CustomOutbound{{ID: "nl", Cascade: &routing.Cascade{Port: 31000, UUID: serviceID, SNI: "example.org"}}}}
	u := testUser
	u.GroupIDs = []int64{7}
	u.AllowedInboundIDs = []int64{2}
	cfg, err := Xray([]store.Inbound{inbound(1, "tcp"), inbound(2, "tcp")}, []store.User{u}, "127.0.0.1:19090", rt)
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Inbounds []struct {
			Tag      string
			Settings struct {
				Clients []struct {
					ID    string
					Email string
				}
			}
		}
	}
	if err = json.Unmarshal(cfg, &state); err != nil || len(state.Inbounds) != 3 {
		t.Fatalf("inbounds: %v %d", err, len(state.Inbounds))
	}
	expected := map[string]string{"in-1": "", "in-2": u.UUID, "cascade_nl": serviceID}
	for _, ib := range state.Inbounds {
		id, ok := expected[ib.Tag]
		if !ok {
			t.Fatalf("unexpected inbound %q", ib.Tag)
		}
		delete(expected, ib.Tag)
		clients := ib.Settings.Clients
		if id == "" {
			if len(clients) != 0 {
				t.Fatal("denied user authorized on first port")
			}
			continue
		}
		if len(clients) != 1 || clients[0].ID != id {
			t.Fatalf("wrong credential on %s", ib.Tag)
		}
		if ib.Tag == "cascade_nl" && clients[0].Email != "cascade-nl" {
			t.Fatal("cascade traffic attributed to a user")
		}
	}
}

func TestEmptyInboundPermissions(t *testing.T) {
	u := store.User{ID: 1, UUID: "no-access", GroupIDs: []int64{1}}
	wg := store.Inbound{ID: 1, Protocol: "wireguard", Enabled: true, Port: 51820, Settings: store.InboundSettings{WireGuardSeed: base64.StdEncoding.EncodeToString(make([]byte, 32))}}
	if profile, err := WireGuardProfile(wg, u, "example.org:51820"); err == nil || profile != "" {
		t.Fatal("issued a WireGuard profile for a denied user")
	}
	ss := store.Inbound{ID: 2, Protocol: "shadowsocks", Enabled: true, Port: 5555, Settings: store.InboundSettings{Shadowsocks: &store.ShadowsocksSettings{ServerPSK: "server-key", Method: "2022-blake3-aes-128-gcm"}}}
	cfg, err := Xray([]store.Inbound{wg, ss}, []store.User{u}, "127.0.0.1:19090", DefaultRouting())
	if err != nil || cfg != nil {
		t.Fatal("empty WireGuard or Shadowsocks listener", err)
	}
	ss.Protocol = "shadowtls"
	ss.Settings.ShadowTLS = &store.ShadowTLSSettings{Handshake: "example.org:443"}
	if cfg, err := SingBox([]store.Inbound{ss}, []store.User{u}, DefaultRouting()); err != nil || cfg != nil {
		t.Fatal("empty ShadowTLS listener", err)
	}
}
