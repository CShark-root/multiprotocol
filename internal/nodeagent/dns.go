package nodeagent

import (
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"strconv"

	"panel/internal/panel/geo"
	"panel/internal/panel/localdns"
	"panel/internal/panel/routing"
)

// Bind the node's own loopback port after every restart, including offline
// starts. Never change the cached templates or their synchronization hash.
func (a *Agent) dnsConfigs(input map[string][]byte) (map[string][]byte, error) {
	raw, ok := input["localdns"]
	if !ok {
		return input, nil
	}
	var d routing.DNSSettings
	if json.Unmarshal(raw, &d) != nil || !d.Local || len(d.ListURLs) > 3 {
		return nil, errors.New("invalid local DNS configuration")
	}
	d.QueryLog = false
	a.resolver.Dir = a.abs("geo")
	var site geo.Site
	if d.Filter == "geo" {
		sites, err := geo.Sites(filepath.Join(a.resolver.Dir, "geosite.dat"), []string{"category-ads-all"})
		if err != nil {
			return nil, err
		}
		site = sites["category-ads-all"]
	}
	port, release, err := a.resolver.Reserve()
	if err != nil {
		return nil, err
	}
	defer release()
	out := maps.Clone(input)
	delete(out, "localdns")
	for _, core := range []string{"xray", "singbox", "hysteria"} {
		if len(input[core]) == 0 {
			continue
		}
		out[core], err = bindDNS(input[core], core, port)
		if err != nil {
			return nil, err
		}
	}
	if _, err := a.resolver.Configure(d, site); err != nil {
		return nil, err
	}
	return out, nil
}

type object = map[string]json.RawMessage

func bindDNS(raw []byte, core string, port int) ([]byte, error) {
	var cfg object
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	old := "127.0.0.1:" + strconv.Itoa(localdns.NodePort)
	addr := "127.0.0.1:" + strconv.Itoa(port)
	invalid := errors.New("invalid DNS template for " + core)
	if core == "hysteria" {
		var instances []object
		if json.Unmarshal(cfg["instances"], &instances) != nil || len(instances) == 0 {
			return nil, invalid
		}
		for _, inst := range instances {
			var srv object
			var resolver struct {
				Type string `json:"type"`
				TCP  struct {
					Addr    string `json:"addr"`
					Timeout string `json:"timeout"`
				} `json:"tcp"`
			}
			if json.Unmarshal(inst["server"], &srv) != nil || json.Unmarshal(srv["resolver"], &resolver) != nil || resolver.Type != "tcp" || resolver.TCP.Addr != old {
				return nil, invalid
			}
			resolver.TCP.Addr = addr
			srv["resolver"], _ = json.Marshal(resolver)
			inst["server"], _ = json.Marshal(srv)
		}
		cfg["instances"], _ = json.Marshal(instances)
	} else {
		var dns object
		var servers []json.RawMessage
		if json.Unmarshal(cfg["dns"], &dns) != nil || json.Unmarshal(dns["servers"], &servers) != nil || len(servers) == 0 {
			return nil, invalid
		}
		switch core {
		case "xray":
			i := len(servers) - 1
			var target string
			if json.Unmarshal(servers[i], &target) != nil || target != "tcp+local://"+old {
				return nil, invalid
			}
			servers[i], _ = json.Marshal("tcp+local://" + addr)
		case "singbox":
			var main object
			if json.Unmarshal(servers[0], &main) != nil || string(main["server_port"]) != strconv.Itoa(localdns.NodePort) || string(main["server"]) != `"127.0.0.1"` {
				return nil, invalid
			}
			main["server_port"] = json.RawMessage(strconv.Itoa(port))
			servers[0], _ = json.Marshal(main)
		default:
			return nil, invalid
		}
		dns["servers"], _ = json.Marshal(servers)
		cfg["dns"], _ = json.Marshal(dns)
	}
	return json.MarshalIndent(cfg, "", "  ")
}
