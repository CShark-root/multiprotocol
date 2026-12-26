package compile

import (
	"slices"
	"strconv"

	"panel/internal/panel/routing"
	"panel/internal/panel/store"
)

// Xray selects outbounds by prefix. Terminate each selector so that IDs
// like a and ab never overlap. A shared loopback re-enters the dispatcher
// with a service login, keeping probes independent of the user count.
func groupLogin(id int64) string { return "limited" + strconv.FormatInt(id, 10) }

func configureGroups(cfg map[string]any, rt Routing, limited []store.User) {
	type obj = map[string]any
	router := cfg["routing"].(obj)
	rules := router["rules"].([]any)
	outs := cfg["outbounds"].([]any)
	var first, balancers []any
	var probes []string
	available := map[string]bool{}
	for _, o := range outs {
		available[o.(obj)["tag"].(string)] = true
	}
	loop := func(tag string) {
		outs = append(outs, obj{"tag": tag, "protocol": "loopback", "settings": obj{"inboundTag": tag}})
	}
	created := map[string]bool{}
	target := func(tag string) string {
		name := "via_" + tag + "~"
		if !created[name] {
			created[name] = true
			loop(name)
			for _, u := range limited {
				first = append(first, obj{"inboundTag": []string{name}, "user": []string{groupLogin(u.ID)}, "outboundTag": speedTag(tag, u.ID)})
			}
			first = append(first, obj{"inboundTag": []string{name}, "outboundTag": tag})
		}
		return name
	}
	watched := map[string]bool{}
	for _, g := range rt.Groups {
		group := outTag(routing.GroupPrefix + g.ID)
		// A direct loopback would count each byte against the VPN account
		// on every dispatch. Enter through the group's authenticated SOCKS
		// bridge so subsequent dispatches only charge internal service logins.
		c := rt.custom(group)
		if c == nil || c.Bridge.Port == 0 {
			for _, item := range rules {
				r := item.(obj)
				if r["outboundTag"] == group {
					r["outboundTag"] = routing.Block
				}
				for _, u := range limited {
					if r["outboundTag"] == speedTag(group, u.ID) {
						r["outboundTag"] = routing.Block
					}
				}
			}
			continue
		}
		b := c.Bridge
		entry := func(tag, login string) {
			server := obj{"address": "127.0.0.1", "port": b.Port, "users": []any{obj{"user": login, "pass": b.Password}}}
			outs = append(outs, obj{"tag": tag, "protocol": "socks", "settings": obj{"servers": []any{server}}})
		}
		entry(group, b.User)
		for _, in := range cfg["inbounds"].([]any) {
			ib := in.(obj)
			if ib["tag"] != "bridge_"+group {
				continue
			}
			settings := ib["settings"].(obj)
			accounts := settings["accounts"].([]any)
			for _, u := range limited {
				login := groupLogin(u.ID)
				accounts = append(accounts, obj{"user": login, "pass": b.Password})
				entry(speedTag(group, u.ID), login)
			}
			settings["accounts"] = accounts
		}
		var members []string
		for _, m := range g.Members {
			tag := outTag(m)
			if m == routing.Alternate {
				tag = "altwarp"
			}
			// Exits missing here (including a cascade to this very server)
			// must never silently become direct.
			if !available[tag] {
				continue
			}
			name := target(tag)
			members = append(members, name)
			if !watched[name] {
				probes = append(probes, name)
				watched[name] = true
			}
		}
		fallback := routing.Block
		if g.Fallback == routing.Direct {
			fallback = target(routing.Direct)
		}
		for _, item := range rules {
			r := item.(obj)
			if tags, ok := r["inboundTag"].([]string); r["outboundTag"] != group || !ok || !slices.Contains(tags, "bridge_"+group) {
				continue
			}
			if len(members) == 0 {
				r["outboundTag"] = fallback
				continue
			}
			delete(r, "outboundTag")
			r["balancerTag"] = group
		}
		if len(members) == 0 {
			continue
		}
		add := func(tag, strategy string, selectors []string, fail string) {
			balancers = append(balancers, obj{"tag": tag, "selector": selectors, "strategy": obj{"type": strategy}, "fallbackTag": fail})
		}
		if g.Strategy != "priority" {
			add(group, g.Strategy, members, fallback)
			continue
		}
		// Each single-member balancer skips its unavailable exit by falling
		// through to the next one. Only the last one may invoke the user's fallback.
		for i := len(members) - 1; i >= 0; i-- {
			name := group
			if i > 0 {
				name += "_" + strconv.Itoa(i)
			}
			add(name, "leastPing", members[i:i+1], fallback)
			if i > 0 {
				fallback = "next_" + name
				loop(fallback)
				first = append(first, obj{"inboundTag": []string{fallback}, "balancerTag": name})
			}
		}
	}

	cfg["outbounds"] = outs
	router["rules"] = append(first, rules...)
	if len(probes) > 0 {
		router["balancers"] = balancers
		cfg["observatory"] = obj{"subjectSelector": probes, "probeURL": "https://www.gstatic.com/generate_204", "probeInterval": "30s", "enableConcurrency": true}
	}
}
