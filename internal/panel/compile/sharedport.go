package compile

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"panel/internal/agent/sniproxy"
	"panel/internal/panel/store"
)

// SharePorts — один порт (обычно 443) на Reality Xray и Reality sing-box.
// Если подключение vless-sb стоит на том же порту, что VLESS/Trojan Reality
// Xray, оба уходят на 127.0.0.1, а порт слушает распределитель по SNI: имя
// сайта vless-sb — в sing-box, всё остальное (свои, чужие, сканеры) — в Xray
// с настоящим адресом клиента (PROXY protocol). Возвращает подключения для
// сборки ядер и конфиг распределителя (nil — делить нечего).
func SharePorts(list []store.Inbound, rt Routing, api string, reserved ...int) ([]store.Inbound, []byte, error) {
	used := map[int]bool{rt.Bridge.Port: true}
	for _, port := range reserved {
		used[port] = true
	}
	_, rawPort, _ := net.SplitHostPort(api)
	apiPort, _ := strconv.Atoi(rawPort)
	used[apiPort] = true
	for _, ib := range list {
		if ib.Enabled {
			used[ib.Port] = true
		}
	}
	for _, c := range rt.Custom {
		used[c.Bridge.Port] = true
	}
	for _, e := range rt.Cascades {
		if e.Cascade != nil {
			used[e.Cascade.Port] = true
		}
	}
	allocate := func(id int64) (int, error) {
		for offset := range 4000 {
			port := 61000 + (int(id%4000)+offset)%4000
			if !used[port] {
				used[port] = true
				return port, nil
			}
		}
		return 0, errors.New("no available internal port for SNI proxy")
	}
	out := make([]store.Inbound, len(list))
	copy(out, list)
	xrayAt := map[int]int{} // порт → индекс Reality-подключения Xray
	for i, ib := range out {
		if ib.Enabled && ib.Protocol == "vless-sb" {
			if err := validateRealitySNI(ib); err != nil {
				return nil, nil, err
			}
		}
		if ib.Enabled && (ib.Protocol == "vless" || ib.Protocol == "trojan") && ib.Settings.Reality != nil {
			if _, ok := xrayAt[ib.Port]; ok {
				return nil, nil, fmt.Errorf("multiple Xray Reality inbounds on TCP %d", ib.Port)
			}
			xrayAt[ib.Port] = i
		}
	}
	var cfg sniproxy.Config
	byPort := map[int]int{} // порт → индекс слушателя в cfg.Listeners
	for i, ib := range out {
		if !ib.Enabled || ib.Protocol != "vless-sb" || ib.Settings.Reality == nil || len(ib.Settings.Reality.ServerNames) == 0 {
			continue
		}
		xi, ok := xrayAt[ib.Port]
		if !ok {
			continue // своего порта у Xray нет — sing-box слушает сам
		}
		sni := ib.Settings.Reality.ServerNames[0]
		for _, name := range out[xi].Settings.Reality.ServerNames {
			if strings.EqualFold(name, sni) {
				return nil, nil, fmt.Errorf("duplicate Reality SNI %q on TCP %d", sni, ib.Port)
			}
		}
		li, ok := byPort[ib.Port]
		if !ok {
			x := &out[xi]
			xport, err := allocate(x.ID)
			if err != nil {
				return nil, nil, err
			}
			so := store.SockoptSettings{}
			if x.Settings.Sockopt != nil {
				so = *x.Settings.Sockopt
			}
			so.AcceptProxyProtocol = true
			x.Settings.Sockopt = &so
			x.LocalOnly = true
			cfg.Listeners = append(cfg.Listeners, sniproxy.Listener{
				Listen:  net.JoinHostPort("", strconv.Itoa(ib.Port)),
				Default: sniproxy.Route{To: loopback(xport), ProxyProtocol: true},
			})
			x.Port = xport
			li = len(cfg.Listeners) - 1
			byPort[ib.Port] = li
		}
		for _, route := range cfg.Listeners[li].Routes {
			if strings.EqualFold(route.SNI, sni) {
				return nil, nil, fmt.Errorf("duplicate Reality SNI %q on TCP %d", sni, ib.Port)
			}
		}
		sport, err := allocate(ib.ID)
		if err != nil {
			return nil, nil, err
		}
		cfg.Listeners[li].Routes = append(cfg.Listeners[li].Routes, sniproxy.Route{SNI: ib.Settings.Reality.ServerNames[0], To: loopback(sport)})
		out[i].Port, out[i].LocalOnly = sport, true
	}
	// Split-XHTTP uses two security layers but exactly one XHTTP session map.
	for i := range out {
		x := &out[i]
		tls := x.Settings.SplitHTTP
		if !x.Enabled || tls == nil || !tls.DomainCert {
			continue
		}
		port := list[i].Port
		if x.NodeID != 0 || x.Protocol != "vless" || x.Transport != "xhttp" || x.Settings.XHTTP == nil || tls.SNI == "" || tls.KeyPEM == "" || tls.CertPEM == "" {
			return nil, nil, fmt.Errorf("invalid split XHTTP inbound %d", x.ID)
		}
		if err := validateRealitySNI(*x); err != nil {
			return nil, nil, err
		}
		for _, name := range x.Settings.Reality.ServerNames {
			if strings.EqualFold(name, tls.SNI) {
				return nil, nil, fmt.Errorf("duplicate split XHTTP SNI on TCP %d", port)
			}
		}
		li, ok := byPort[port]
		if !ok {
			xport, err := allocate(x.ID)
			if err != nil {
				return nil, nil, err
			}
			x.Port, x.LocalOnly = xport, true
			li = len(cfg.Listeners)
			cfg.Listeners = append(cfg.Listeners, sniproxy.Listener{Listen: net.JoinHostPort("", strconv.Itoa(port)), Default: sniproxy.Route{To: loopback(xport), ProxyProtocol: true}})
		}
		for _, route := range cfg.Listeners[li].Routes {
			if strings.EqualFold(route.SNI, tls.SNI) {
				return nil, nil, fmt.Errorf("duplicate split XHTTP SNI on TCP %d", port)
			}
		}
		var err error
		x.SplitTLSBranch, err = allocate(x.ID)
		if err != nil {
			return nil, nil, err
		}
		x.SplitReceiver, err = allocate(x.ID)
		if err != nil {
			return nil, nil, err
		}
		cfg.Listeners[li].Routes = append(cfg.Listeners[li].Routes, sniproxy.Route{SNI: tls.SNI, To: loopback(x.SplitTLSBranch), ProxyProtocol: true})
	}
	if len(cfg.Listeners) == 0 {
		return out, nil, nil
	}
	b, err := json.Marshal(cfg)
	return out, b, err
}

func loopback(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }

func validateRealitySNI(ib store.Inbound) error {
	r := ib.Settings.Reality
	if r == nil || len(r.ServerNames) == 0 || strings.TrimSpace(r.ServerNames[0]) == "" {
		return fmt.Errorf("inbound %d on TCP %d has no Reality SNI", ib.ID, ib.Port)
	}
	return nil
}
