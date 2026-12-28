package api

import (
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"panel/internal/panel/compile"
	"panel/internal/panel/routing"
	"panel/internal/panel/service"
)

// The preview has no access to the agent or network. A draft may select
// existing exits, never submit credentials or allocate a bridge.
func (s *server) previewRouting(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Query compile.RouteQuery `json:"query"`
		Draft *struct {
			Groups   []routing.Group     `json:"groups"`
			Presets  routing.Presets     `json:"presets"`
			Rules    []routing.Rule      `json:"rules"`
			DNS      routing.DNSSettings `json:"dns"`
			WarpMode string              `json:"warpMode"`
			Exits    []string            `json:"exits"`
		} `json:"draft"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	q := in.Query
	q.Target = strings.TrimSpace(q.Target)
	q.Resolved = strings.TrimSpace(q.Resolved)
	ip, ipErr := netip.ParseAddr(q.Target)
	if ipErr != nil {
		domain, ok := routing.NormalizeMatch("domain:" + q.Target)
		if !ok {
			writeError(w, 400, "bad_target", "invalid domain or IP")
			return
		}
		q.Target = strings.TrimPrefix(domain, "domain:")
	} else if ip.Zone() != "" || q.Resolved != "" {
		writeError(w, 400, "bad_target", "expected one destination address")
		return
	}
	if a, err := netip.ParseAddr(q.Resolved); q.Resolved != "" && (err != nil || a.Zone() != "") {
		writeError(w, 400, "bad_target", "invalid resolved IP")
		return
	}
	if q.Port < 1 || q.Port > 65535 || (q.Network != "tcp" && q.Network != "udp") || (q.Core != "xray" && q.Core != "hysteria" && q.Core != "singbox") {
		writeError(w, 400, "bad_query", "invalid context")
		return
	}
	ctx := r.Context()
	saved, err := s.Routing.Get(ctx)
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	users, err := s.Store.ListUsers(ctx)
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	exists := map[int64]bool{}
	limited := false
	now := s.Users.Now()
	for _, u := range users {
		exists[u.ID] = true
		st := service.StatusOf(u, now)
		if (st == service.StatusActive || st == service.StatusThrottled) && u.EffectiveSpeedMbps() > 0 && compile.SpeedMark(u.ID) != 0 {
			limited = true
		}
	}
	if q.User != 0 && !exists[q.User] {
		writeError(w, 400, "bad_query", "unknown user")
		return
	}
	nodes, err := s.Store.ListNodes(ctx)
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	hosts := map[string]string{routing.MainServer: s.PublicHost}
	for _, n := range nodes {
		hosts[strconv.FormatInt(n.ID, 10)] = n.Host
	}
	self := routing.MainServer
	if q.Node != 0 {
		self = strconv.FormatInt(q.Node, 10)
	}
	if _, ok := hosts[self]; !ok {
		writeError(w, 400, "bad_query", "unknown server")
		return
	}
	simulate := func(st routing.Settings) compile.Preview {
		rt := s.Routing.PreviewRouting(st)
		if q.Node != 0 {
			dns := rt.DNS
			rt = rt.ForNode()
			if s.Nodes != nil && s.Nodes.SupportsDNS(q.Node) {
				rt.DNS = dns
			}
		}
		rt = rt.ForServer(self, hosts[self], func(id string) string { return hosts[id] })
		out := rt.PreviewRoute(q, limited)
		out.RemoteWarp = q.Node != 0 && st.WarpUsable()
		return out
	}
	results := map[string]compile.Preview{}
	if d := in.Draft; d != nil {
		st := saved
		st.Groups = d.Groups
		st.GroupBridges = map[string]routing.Bridge{}
		for _, g := range d.Groups {
			st.GroupBridges[g.ID] = routing.Bridge{Port: 1}
		}
		st.Presets, st.Rules, st.DNS, st.WARP.Mode = d.Presets, d.Rules, d.DNS, d.WarpMode
		// Geo.Source describes future downloads. Only the installed files matter.
		st.Geo = routing.Defaults().Geo
		st.Outbounds = nil
		byID := map[string]routing.CustomOutbound{}
		for _, o := range saved.Outbounds {
			byID[o.ID] = o
		}
		for _, id := range d.Exits {
			if o, ok := byID[id]; ok {
				st.Outbounds = append(st.Outbounds, o)
			} else {
				writeError(w, 400, "bad_query", "unknown exit")
				return
			}
		}
		st, err = routing.Normalize(st, func(id int64) bool { return exists[id] })
		if err != nil {
			s.handleError(w, r, err)
			return
		}
		results["draft"] = simulate(st)
	}
	results["saved"] = simulate(saved)
	writeJSON(w, http.StatusOK, results)
}
