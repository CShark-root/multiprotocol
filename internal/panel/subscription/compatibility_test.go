package subscription

import (
	"panel/internal/panel/store"
	"testing"
)

func TestLegacySingBoxDetection(t *testing.T) {
	for ua, want := range map[string]bool{
		"Hiddify/1.14.4": false, "SFA/1.14.4": false, "sing-box/1.14.40": false,
		"sing-box/1.14.4-beta": false, "sing-box/1.14.4 sing-box/1.14.10": false,
		"Happ/1.2 (sing-box/v1.14.4; Android)": true, "sing-box 1.14.4": true,
	} {
		if ReportsSingBox144(ua) != want {
			t.Error(ua)
		}
	}
}
func TestLegacySingBoxPlan(t *testing.T) {
	a := store.Inbound{ID: 1, Enabled: true, Protocol: "vless", Transport: "tcp", Port: 443}
	a.Settings.Reality = &store.RealitySettings{ServerNames: []string{"example.org"}, ShortIDs: []string{"0123"}}
	b := a
	b.ID = 2
	b.NodeID = 7
	b.Protocol = "trojan"
	b.Transport = "grpc"
	b.Settings.GRPC = &store.GRPCSettings{}
	c := a
	c.ID = 3
	c.Protocol = "vless-sb"
	version := func(id int64) string {
		if id == 0 {
			return "26.11.9"
		}
		return "26.10.31"
	}
	test := func(u store.User, v func(int64) string, decision string) {
		affected, got := SingBox144Plan([]store.Inbound{a, b, c}, u, "example.org", v)
		if got != decision || !affected[1] || !affected[2] || affected[3] {
			t.Fatal(affected, got, decision)
		}
	}
	test(store.User{}, version, "filtered")
	test(store.User{SubHidden: []int64{3}}, version, "kept")
	c.Enabled = false
	test(store.User{}, version, "kept")
	c.Enabled = true
	c.Protocol = "vless"
	c.Transport = "xhttp"
	c.Settings.XHTTP = &store.XHTTPSettings{}
	test(store.User{}, version, "kept")
	for _, v := range []string{"", "26.9.7", "dev", "26.10.31-beta"} {
		affected, got := SingBox144Plan([]store.Inbound{a, b}, store.User{}, "example.org", func(id int64) string {
			if id == 0 {
				return v
			}
			return "26.10.31"
		})
		if affected[1] || !affected[2] || v == "26.9.7" && got != "filtered" || v != "26.9.7" && got != "kept" {
			t.Fatal(v, affected, got)
		}
	}
}
