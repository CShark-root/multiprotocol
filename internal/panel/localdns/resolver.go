// Package localdns handles the primary resolver of the panel host's VPN cores.
// No system DNS settings or network-facing listeners are involved.
package localdns

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"panel/internal/panel/geo"
	"panel/internal/panel/routing"
)

// NodePort is an invalid port used only in agent templates. Agents replace it before applying the configuration.
const NodePort = 65536

type Server struct {
	Dir      string
	stop     context.CancelFunc
	listener net.Listener // Configure and Close are serialized by the sync loop
	state    atomic.Pointer[resolver]
}

type Stats struct {
	Standby       []string          `json:"standby,omitempty"`
	Day           dayCounts         `json:"day"`
	GeoRules      int               `json:"geoRules"`
	Entries       int               `json:"entries"`
	StaleHits     uint64            `json:"staleHits"`
	Log           []QueryRecord     `json:"log,omitempty"`
	Logging       bool              `json:"logging"`
	Lists         []ListStatus      `json:"lists,omitempty"`
	Threat        string            `json:"threat"`
	ThreatUpdated int64             `json:"threatUpdated"`
	ThreatError   bool              `json:"threatError"`
	ThreatRules   int               `json:"threatRules"`
	Filter        string            `json:"filter"`
	Updated       int64             `json:"updated"`
	ListError     bool              `json:"listError"`
	Wins          map[string]uint64 `json:"wins"`
	Active        bool              `json:"active"`
	Rules         int               `json:"rules"`
	Queries       uint64            `json:"queries"`
	Blocked       uint64            `json:"blocked"`
	Hits          uint64            `json:"hits"`
	Failures      uint64            `json:"failures"`
}

type resolver struct {
	daily                            dailyStats
	cache                            responseCache
	journal                          queryJournal
	custom                           []feed
	staleHits                        atomic.Uint64
	config                           routing.DNSSettings
	site                             geo.Site
	providers                        []provider
	ads, threat                      feed
	exact, suffix                    map[string]bool
	keywords                         []string
	patterns                         []*regexp.Regexp
	queries, blocked, hits, failures atomic.Uint64
}

var upstream = &http.Client{
	Timeout:       4 * time.Second,
	Transport:     &http.Transport{ForceAttemptHTTP2: true, MaxConnsPerHost: 8, IdleConnTimeout: 60 * time.Second, MaxResponseHeaderBytes: 8192, DisableCompression: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *Server) Stats() Stats {
	r := s.state.Load()
	if r == nil {
		return Stats{}
	}
	st := Stats{Active: true, Filter: r.config.Filter, Rules: len(r.site.Domains), Queries: r.queries.Load(), Blocked: r.blocked.Load(), Hits: r.hits.Load(), Failures: r.failures.Load(), Wins: map[string]uint64{}, ListError: r.ads.listError.Load(), Threat: r.config.Threat, ThreatError: r.threat.listError.Load()}
	if list := r.threat.list.Load(); list != nil {
		st.ThreatUpdated = list.updated
		st.ThreatRules = len(list.domains)
	}
	if list := r.ads.list.Load(); list != nil {
		st.Updated = list.updated
		st.Rules = len(list.domains)
	}
	for i := range r.providers {
		p := &r.providers[i]
		st.Wins[p.name] = p.wins.Load()
		if p.retryAt.Load() > time.Now().Unix() {
			st.Standby = append(st.Standby, p.name)
		}
	}
	if r.config.UseGeo {
		st.GeoRules = len(r.site.Domains)
	}
	st.Day = r.daily.total(time.Now())
	st.Entries = r.cache.size()
	st.StaleHits = r.staleHits.Load()
	st.Logging = r.config.QueryLog
	st.Log = r.journal.snapshot()
	for i := range r.custom {
		f := &r.custom[i]
		status := ListStatus{Error: f.listError.Load()}
		if l := f.list.Load(); l != nil {
			status.Rules = len(l.domains)
			status.Updated = l.updated
		}
		st.Lists = append(st.Lists, status)
	}
	return st
}

// Reserve keeps a loopback port available during compilation without
// changing the active policy. Defer the returned cleanup until Configure
// has committed or compilation has failed. Serialized with Configure/Close.
func (s *Server) Reserve() (int, func(), error) {
	if s.listener == nil {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return 0, nil, err
		}
		s.listener = l
	}
	l := s.listener
	return l.Addr().(*net.TCPAddr).Port, func() {
		if s.listener == l && s.state.Load() == nil {
			s.Close()
		}
	}, nil
}

func (s *Server) Configure(d routing.DNSSettings, ads geo.Site) (int, error) {
	d.LocalPort = 0
	url := routing.DNSUpstreams[d.Upstream]
	if !strings.HasPrefix(url, "https://") {
		return 0, fmt.Errorf("local DNS requires a DoH preset")
	}
	if d.Filter != "geo" && !d.UseGeo {
		ads = geo.Site{}
	}
	prev := s.state.Load()
	if prev == nil || !reflect.DeepEqual(prev.config, d) || !reflect.DeepEqual(prev.site, ads) {
		r := &resolver{config: d, site: ads, exact: map[string]bool{}, suffix: map[string]bool{}}
		for _, name := range append([]string{d.Upstream}, d.Resolvers...) {
			endpoint := routing.DNSUpstreams[name]
			if !strings.HasPrefix(endpoint, "https://") || len(r.providers) >= 4 {
				return 0, fmt.Errorf("invalid local DNS provider")
			}
			r.providers = append(r.providers, provider{name: name, url: endpoint})
		}
		for _, v := range ads.Domains {
			switch v.Kind {
			case geo.KindFull:
				r.exact[strings.ToLower(v.Value)] = true
			case geo.KindSuffix:
				r.suffix[strings.ToLower(v.Value)] = true
			case geo.KindKeyword:
				r.keywords = append(r.keywords, strings.ToLower(v.Value))
			case geo.KindRegex:
				if re, err := regexp.Compile(v.Value); err == nil {
					r.patterns = append(r.patterns, re)
				}
			}
		}
		_, release, err := s.Reserve()
		if err != nil {
			return 0, err
		}
		defer release()
		if s.stop != nil {
			s.stop()
		}
		if isHaGeZi(d.Filter) || isTIF(d.Threat) || len(d.ListURLs) > 0 {
			ctx, cancel := context.WithCancel(context.Background())
			s.stop = cancel
			r.custom = make([]feed, len(d.ListURLs))
			if prev != nil {
				if prev.config.Filter == d.Filter {
					r.ads.inherit(&prev.ads)
				}
				if prev.config.Threat == d.Threat {
					r.threat.inherit(&prev.threat)
				}
				for i, u := range d.ListURLs {
					for j, old := range prev.config.ListURLs {
						if old == u {
							r.custom[i].inherit(&prev.custom[j])
							break
						}
					}
				}
			}
			r.ads.startList(ctx, s.Dir, d.Filter)
			r.threat.startList(ctx, s.Dir, d.Threat)
			for i, u := range d.ListURLs {
				r.custom[i].startList(ctx, s.Dir, u)
			}
		}
		s.state.Store(r)
		if prev == nil {
			go s.serve(s.listener)
		}
	}
	return s.listener.Addr().(*net.TCPAddr).Port, nil
}

func (s *Server) Close() {
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	if s.listener != nil {
		s.listener.Close()
		s.listener = nil
	}
	s.state.Store(nil)
}

func (s *Server) serve(l net.Listener) {
	slots := make(chan struct{}, 64)
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		go func() {
			defer func() { conn.Close(); <-slots }()
			// DNS over TCP uses a two-byte length prefix, including on reused connections.
			for {
				conn.SetDeadline(time.Now().Add(10 * time.Second))
				var size [2]byte
				if _, err := io.ReadFull(conn, size[:]); err != nil {
					return
				}
				n := binary.BigEndian.Uint16(size[:])
				if n < 12 || n > 4096 {
					return
				}
				buf := make([]byte, n)
				if _, err := io.ReadFull(conn, buf); err != nil {
					return
				}
				r := s.state.Load()
				var m dns.Message
				if r == nil || m.Unpack(buf) != nil || m.Response || m.OpCode != 0 || len(m.Questions) != 1 {
					return
				}
				reply := r.resolve(m.Questions[0], m.ID)
				wire, err := reply.Pack()
				if err != nil || len(wire) > 65535 {
					return
				}
				binary.BigEndian.PutUint16(size[:], uint16(len(wire)))
				if _, err := conn.Write(append(size[:], wire...)); err != nil {
					return
				}
			}
		}()
	}
}

func (r *resolver) denied(name string) bool { return blocked(r.reason(name)) }
func blocked(reason string) bool            { return reason != "allow" && reason != "pass" }
func (r *resolver) reason(name string) string {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	if rule := r.config.ManualRule(name); rule != "" {
		return rule
	}
	ads, threat := r.ads.list.Load(), r.threat.list.Load()
	if r.exact[name] {
		return "geo"
	}
	for label := name; label != ""; {
		if r.suffix[label] {
			return "geo"
		}
		if threat.contains(label) {
			return "tif"
		}
		for i := range r.custom {
			if r.custom[i].list.Load().contains(label) {
				return "custom"
			}
		}
		if ads.contains(label) {
			return "ads"
		}
		_, label, _ = strings.Cut(label, ".")
	}
	for _, k := range r.keywords {
		if strings.Contains(name, k) {
			return "geo"
		}
	}
	for _, re := range r.patterns {
		if re.MatchString(name) {
			return "geo"
		}
	}
	return "pass"
}

// Rebuild one question. Do not send local EDNS metadata upstream or fall
// back to the operating system when the encrypted resolver is unavailable.
func (p *provider) query(ctx context.Context, q dns.Question) (dns.Message, error) {
	var answer dns.Message
	m := dns.Message{Header: dns.Header{RecursionDesired: true}, Questions: []dns.Question{q}}
	buf, err := m.Pack()
	if err != nil {
		return answer, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", p.url, bytes.NewReader(buf))
	if err != nil {
		return answer, err
	}
	const media = "application/dns-message"
	req.Header.Set("Accept", media)
	req.Header.Set("Content-Type", media)
	res, err := upstream.Do(req)
	if err != nil {
		return answer, err
	}
	defer res.Body.Close()
	typ, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != 200 || typ != media {
		return answer, fmt.Errorf("invalid DoH response")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65536))
	if err != nil || len(raw) >= 65536 || answer.Unpack(raw) != nil || !answer.Response || answer.ID != 0 || answer.OpCode != 0 || len(answer.Questions) != 1 || answer.Questions[0] != q {
		return answer, fmt.Errorf("mismatched DoH reply")
	}
	return answer, nil
}
