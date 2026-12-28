package subscription

import (
	"strings"
	"testing"

	"panel/internal/panel/store"
)

func TestAccessGroupsAndSubscriptionVisibility(t *testing.T) {
	u := user
	u.GroupIDs = []int64{7}
	u.AllowedInboundIDs = []int64{1, 2, 3}
	u.DeniedInboundIDs = []int64{2}
	u.SubHidden = []int64{3}
	var ibs []store.Inbound
	for i, name := range []string{"granted", "denied", "hidden", "outside"} {
		ibs = append(ibs, store.Inbound{ID: int64(i + 1), Enabled: true, Remark: name, Port: 443 + i, Protocol: "vless", Transport: "tcp", Settings: store.InboundSettings{Reality: reality()}})
	}
	const host = "example.org"
	if Link(ibs[1], u, host) != "" || Link(ibs[2], u, host) == "" || Link(ibs[3], u, host) != "" {
		t.Fatal("direct credentials must respect group grants and denials, but not subscription preferences")
	}
	if links := Links(ibs, u, host); len(links) != 1 || !strings.Contains(links[0], "granted") {
		t.Fatal("unexpected subscription links")
	}
	for _, generate := range []func([]store.Inbound, store.User, string, string) ([]byte, error){SingBoxConfig, MihomoConfig} {
		b, err := generate(ibs, u, host, "")
		if err != nil || !strings.Contains(string(b), "granted") {
			t.Fatalf("missing allowed server: %v", err)
		}
		for _, ib := range ibs[1:] {
			if strings.Contains(string(b), ib.Remark) {
				t.Fatalf("disclosed %s", ib.Remark)
			}
		}
		if b, err := generate(ibs[1:], u, host, ""); len(b) > 0 || err != ErrNoCompatibleInbound {
			t.Fatal("empty grant produced a profile")
		}
	}
	m := store.Inbound{ID: 5, Enabled: true, Protocol: "masque", Port: 443, Settings: store.InboundSettings{TLS: &store.TLSSettings{SNI: host, DomainCert: true}}}
	if b, err := MasqueConfig(m, u, host); len(b) > 0 || err != ErrNoCompatibleInbound {
		t.Fatal("disclosed MASQUE credentials")
	}
}
