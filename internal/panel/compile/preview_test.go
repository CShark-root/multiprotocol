package compile

import (
	"net/netip"
	"testing"

	"panel/internal/panel/geo"
	"panel/internal/panel/routing"
)

func TestPreviewPrecedence(t *testing.T) {
	s := routing.Defaults()
	s.Rules = []routing.Rule{
		{Enabled: true, Name: "disabled protocol", Network: "udp", Outbound: routing.IPv4},
		{Enabled: true, Name: "domain", Match: []string{"domain:example.org"}, Ports: "400-450", Outbound: routing.IPv4},
		{Enabled: true, Name: "later", Match: []string{"full:a.example.org"}, Outbound: routing.Block},
	}
	rt := NewRouting(s, "", nil, nil, nil)
	q := RouteQuery{Target: "a.example.org", Network: "tcp", Port: 443, Core: "xray"}
	check := func(expected, rule string, limited bool) {
		t.Helper()
		out := rt.PreviewRoute(q, limited)
		if len(out.Steps) != 1 || out.Steps[0].Exit != expected || out.Steps[0].Rule != rule || out.Steps[0].Reason != "" {
			t.Fatalf("%+v => %+v", q, out)
		}
	}
	check(routing.IPv4, "domain", false)
	q.Port = 25
	check(routing.Block, "preset:smtp", false)
	q.Port = 443
	q.BitTorrent = true
	check(routing.Block, "preset:bittorrent", false)
	q.BitTorrent = false
	q.Resolved = "10.0.0.7"
	check(routing.IPv4, "domain", false)
	check(routing.Block, "preset:private", true)
	q.Network = "udp"
	check(routing.IPv4, "disabled protocol", false)
	q.Target = "badexample.org"
	q.Network = "tcp"
	check(routing.Block, "preset:private", false)
	q.Resolved = ""
	out := rt.PreviewRoute(q, false)
	if len(out.Steps) != 2 || out.Steps[0].Reason != "address" || out.Steps[1].Exit != routing.Direct {
		t.Fatalf("%+v", out)
	}
	q.Target = "fd00::7"
	check(routing.Block, "preset:private", false)
}

func TestPreviewCoreAndDNS(t *testing.T) {
	rt := Routing{
		Final: routing.Direct,
		Rules: []routing.Final{
			{Name: "user", Users: []string{"u8"}, Outbound: routing.Block},
			{Name: "substring", Match: []string{"keyword:news"}, Outbound: routing.IPv4},
			{Name: "geo", Match: []string{"geosite:media@paid"}, Outbound: routing.Block},
		},
		DNS: routing.DNSSettings{Upstream: "system", Hosts: []routing.DNSHost{{Name: "news.org", IP: "192.0.2.3"}}, Extra: []routing.DNSExtra{{Server: "google", Domains: []string{"domain:news.org"}}}},
	}
	q := RouteQuery{Core: "singbox", Target: "news.org"}
	out := rt.PreviewRoute(q, false)
	if out.Steps[0].Reason != "user" || out.Steps[1].Rule != "substring" || out.DNSMode != "hosts" {
		t.Fatalf("%+v", out)
	}
	q.User = 8
	if got := rt.PreviewRoute(q, false).Steps[0]; got.Rule != "user" || got.Reason != "" {
		t.Fatal(got)
	}
	q.User = 7
	q.Target = "www.news.org"
	if got := rt.PreviewRoute(q, false); got.DNS != "google" || got.DNSMode != "extra" {
		t.Fatal(got)
	}
	q.Core = "hysteria"
	if got := rt.PreviewRoute(q, false); got.DNS != "system" || got.Steps[0].Exit != routing.Direct || got.Skipped != 1 {
		t.Fatal(got)
	}
	q.Core = "xray"
	q.Target = "stream.org"
	if got := rt.PreviewRoute(q, false); got.Steps[0].Reason != "geo" {
		t.Fatal(got)
	}
	rt.Sites = map[string]geo.Site{"media": {Domains: []geo.Domain{{Kind: geo.KindFull, Value: "stream.org", Attrs: []string{"paid"}}}}}
	if got := rt.PreviewRoute(q, false); got.Steps[0].Reason != "" || got.Steps[0].Exit != routing.Block {
		t.Fatal(got)
	}
	rt.Rules = []routing.Final{{Match: []string{"geoip:zz"}, Outbound: routing.Block}}
	rt.IPs = map[string][]netip.Prefix{"zz": {netip.MustParsePrefix("192.0.2.0/24")}}
	q.Target = "192.0.2.7"
	if got := rt.PreviewRoute(q, false); got.Steps[0].Exit != routing.Block {
		t.Fatal(got)
	}
}

func TestPreviewWarpAndBridges(t *testing.T) {
	s := routing.Defaults()
	s.WARP.Mode = routing.WarpAll
	s.WARP.Account = &routing.WarpAccount{}
	rt := NewRouting(s, "", nil, nil, nil)
	q := RouteQuery{Core: "xray", Target: "192.0.2.1", Network: "tcp", Port: 443}
	if got := rt.PreviewRoute(q, false); got.Steps[0].Exit != routing.WARP {
		t.Fatal(got)
	}
	if got := rt.ForNode().PreviewRoute(q, false); got.Steps[0].Exit != routing.Direct {
		t.Fatal(got)
	}
	q.Core = "singbox"
	if got := rt.PreviewRoute(q, false); got.Steps[0].Exit != routing.Block {
		t.Fatal(got)
	}
	rt.Bridge.Port = 42001
	if got := rt.PreviewRoute(q, false); got.Steps[0].Exit != routing.WARP {
		t.Fatal(got)
	}
}
