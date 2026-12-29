package compile

import (
	"encoding/json"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
	"strings"
	"testing"
)

func groupSettings() routing.Settings {
	s := routing.Defaults()
	s.Groups = []routing.Group{{ID: "ab", Name: "Backup", Members: []string{"direct", "ipv4"}, Strategy: "priority", Fallback: "block"}}
	s.GroupBridges = map[string]routing.Bridge{"ab": {Port: 41001, User: "group", Password: "secret"}}
	s.Rules = []routing.Rule{{ID: "r", Enabled: true, Match: []string{"domain:example.org"}, Outbound: "group:ab"}}
	return s
}

func TestGroupCompilation(t *testing.T) {
	for _, strategy := range []string{"priority", "roundRobin", "leastLoad", "leastPing"} {
		s := groupSettings()
		s.Groups[0].Strategy = strategy
		s, err := routing.Normalize(s, nil)
		if err != nil {
			t.Fatal(err)
		}
		rt := NewRouting(s, "", nil, nil, nil).ForServer("main", "", nil)
		users := []store.User{{ID: 7, UUID: "u", SpeedLimitMbps: 10}}
		// The limited login is needed even on a node with only sing-box listeners.
		x, err := Xray([]store.Inbound{sbInbound()}, users, "127.0.0.1:19090", rt)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range []string{`"balancerTag": "group_ab"`, `"fallbackTag": "block"`, `"subjectSelector"`, `"outboundTag": "speed-u7-ipv4"`, `"tag": "bridge_group_ab"`} {
			if !strings.Contains(string(x), item) {
				t.Errorf("%s missing %s", strategy, item)
			}
		}
		if !strings.Contains(string(x), "speed-u7-group") || !strings.Contains(string(x), `"outboundTag": "group_ab"`) || !strings.Contains(string(x), "limited7") {
			t.Fatal("unresolved group target")
		}
		if (strategy == "priority") != strings.Contains(string(x), "next_group_ab_1") {
			t.Fatal("incorrect priority chain")
		}
		hy, _ := Hysteria([]store.Inbound{hyInbound()}, nil, rt)
		sb, _ := SingBox([]store.Inbound{sbInbound()}, users, rt)
		for _, v := range [][]byte{hy, sb} {
			if !strings.Contains(string(v), "group_ab") || !strings.Contains(string(v), "41001") {
				t.Errorf("missing group bridge %s", v)
			}
		}
	}
}

func TestUnavailableGroup(t *testing.T) {
	s := groupSettings()
	s.Groups[0].Members = []string{"warp", "warpAlt"}
	x, _ := Xray(nil, nil, "127.0.0.1:1", NewRouting(s, "", nil, nil, nil))
	if strings.Contains(string(x), "observatory") || strings.Contains(string(x), "balancerTag") {
		t.Fatal(string(x))
	}
	var cfg struct {
		Routing struct {
			Rules []struct {
				InboundTag  []string
				OutboundTag string
			}
		}
	}
	if err := json.Unmarshal(x, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, r := range cfg.Routing.Rules {
		if len(r.InboundTag) == 1 && r.InboundTag[0] == "bridge_group_ab" && r.OutboundTag == "block" {
			return
		}
	}
	t.Fatal("missing explicit block on empty group")
}
func TestInvalidGroup(t *testing.T) {
	for _, modify := range []func(*routing.Group){
		func(g *routing.Group) { g.Members = []string{"direct", "direct"} },
		func(g *routing.Group) { g.Members = []string{"group:ab", "warp"} },
		func(g *routing.Group) { g.Members = []string{"out:missing", "warp"} },
		func(g *routing.Group) { g.Strategy = "other" },
		func(g *routing.Group) { g.Fallback = "warp" },
	} {
		s := groupSettings()
		modify(&s.Groups[0])
		if _, err := routing.Normalize(s, nil); err == nil {
			t.Fatal("accepted invalid group")
		}
	}
}
