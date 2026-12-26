package subscription

import (
	"testing"

	"panel/internal/panel/store"
)

func TestPreviewExclusions(t *testing.T) {
	u := store.User{SubHidden: []int64{7}, TrafficLimit: 100, TrafficUsed: 100, QuotaAction: "throttle"}
	for _, tc := range []struct {
		ib     store.Inbound
		reason string
	}{
		{store.Inbound{Protocol: "vmess"}, "disabled"},
		{store.Inbound{ID: 7, Enabled: true, Protocol: "vmess"}, "hidden"},
		{store.Inbound{Enabled: true, Protocol: "wireguard"}, "separate"},
		{store.Inbound{Enabled: true, Protocol: "hysteria2"}, "quota"},
		{store.Inbound{Enabled: true, Protocol: "vless"}, "invalid"},
	} {
		p := PreviewInbound(tc.ib, u, "example.org", true)
		if p.Reason != tc.reason || p.Links || p.SingBox || p.Mihomo {
			t.Errorf("want %s, got %+v", tc.reason, p)
		}
	}
}
