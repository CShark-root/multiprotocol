package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"panel/internal/agent"
	"panel/internal/amnezia"
	"panel/internal/nethelper"
	"panel/internal/panel/compile"
	"panel/internal/panel/localdns"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
)

// Syncer keeps the cores in line with the database. After every change and
// once a minute it collects traffic, re-evaluates limits (expiry, quota) and
// pushes freshly compiled configs to the agent. Applying is idempotent, so
// an unchanged state costs nothing.
type Syncer struct {
	localDNS localdns.Server
	store    *store.Store
	agent    *agent.Agent
	events   *Events
	apiAddr  string
	routing  *Routing // nil: defaults (tests)
	hops     HopSetter
	speeds   SpeedSetter
	hopErr   string // last port hopping error, to log each change once
	speedErr string
	log      *slog.Logger
	now      func() time.Time
	trigger  chan struct{}

	mu       sync.Mutex
	lastSync time.Time
	lastErr  string

	rateMu        sync.RWMutex
	ratePending   map[int64]store.TrafficAmount // owned by the collection loop
	rates         map[int64]UserRate
	lastSampleAt  time.Time
	lastRateAt    time.Time
	detailEnabled atomic.Bool
	localTraffic  *store.LocalTraffic

	// What the previous sync saw, to record transitions as events. Only the
	// sync goroutine touches these.
	userStatus map[int64]Status
	coreDown   map[string]bool

	amnezia     AmneziaClients         // nil: без связки с Amnezia
	amneziaSeen *amnezia.Status        // что помощник показал в этом круге
	amneziaFree map[[2]string][2]int64 // прошлые счётчики непривязанных клиентов AmneziaWG

	// Чтобы не гонять docker exec каждую минуту: SetPaused вызываем, только
	// когда набор выключенных ключей контейнера изменился, контейнер
	// перезапустился или прошлый вызов не удался. Перезапуск меняет StartedAt,
	// и подпись сбрасывается — самолечение после рестарта сохраняется.
	amneziaPaused  map[string]string    // container → signature Keys последнего удачного SetPaused
	amneziaStarted map[string]time.Time // container → StartedAt из последнего круга

	nodes     *Nodes // nil: только этот сервер
	panelPort int
	mainHost  string // адрес главного сервера для каскадов
}

func NewSyncer(st *store.Store, ag *agent.Agent, events *Events, xrayAPIAddr string, log *slog.Logger) *Syncer {
	return &Syncer{
		store: st, agent: ag, events: events, apiAddr: xrayAPIAddr, log: log, now: time.Now,
		trigger: make(chan struct{}, 1), coreDown: map[string]bool{}, rates: map[int64]UserRate{}, lastSampleAt: time.Now(),
		amneziaPaused: map[string]string{}, amneziaStarted: map[string]time.Time{},
	}
}

// HopSetter applies UDP port hopping ranges (the root network helper).
type HopSetter interface {
	SetHops(ctx context.Context, hops []nethelper.Hop) error
}

// SetHops gives the syncer the network helper for Hysteria port hopping.
func (s *Syncer) SetHops(h HopSetter) { s.hops = h }

type SpeedSetter interface {
	SetSpeedLimits(ctx context.Context, limits []nethelper.SpeedLimit) error
}

func (s *Syncer) SetSpeeds(setter SpeedSetter) { s.speeds = setter }

// SetRouting gives the syncer the routing settings to compile with.
func (s *Syncer) SetRouting(r *Routing) { s.routing = r }

// Trigger schedules a sync soon; calls coalesce.
func (s *Syncer) Trigger() {
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

func (s *Syncer) InspectDNS(name string) string { return s.localDNS.Inspect(name) }

func (s *Syncer) DNSStats() localdns.Stats { return s.localDNS.Stats() }

func (s *Syncer) Run(ctx context.Context) {
	defer s.localDNS.Close()
	var settings TrafficSettings
	if _, err := s.store.GetSetting(ctx, TrafficSettingsKey, &settings); err != nil {
		s.log.Warn("load traffic settings", "err", err)
	}
	s.detailEnabled.Store(settings.Detailed)
	if err := s.store.PruneTrafficMinutes(ctx, s.now().Add(-7*24*time.Hour).Unix()); err != nil {
		s.log.Warn("prune minute traffic", "err", err)
	}
	s.sync(ctx)
	sample := time.NewTicker(5 * time.Second)
	apply := time.NewTicker(time.Minute)
	prune := time.NewTicker(time.Hour)
	defer sample.Stop()
	defer apply.Stop()
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sample.C:
			if err := s.collect(ctx, true); err != nil {
				s.log.Warn("collect traffic", "err", err)
			}
		case <-apply.C:
			s.sync(ctx)
		case <-s.store.QuotaReached():
			s.sync(ctx)
		case <-prune.C:
			if err := s.store.PruneTrafficMinutes(ctx, s.now().Add(-7*24*time.Hour).Unix()); err != nil {
				s.log.Warn("prune minute traffic", "err", err)
			}
		case <-s.trigger:
			// Let a burst of edits (e.g. toggling several users) land first.
			sleep(ctx, 300*time.Millisecond)
			if ctx.Err() != nil {
				return
			}
			s.sync(ctx)
		}
	}
}

// Status reports when the last sync ran and why it failed, if it did.
func (s *Syncer) Status() (time.Time, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastSync, s.lastErr
}

func (s *Syncer) sync(ctx context.Context) {
	// Traffic first: counters reset when a core restarts with a new config.
	if err := s.collect(ctx, false); err != nil {
		s.log.Warn("collect traffic", "err", err)
	}
	if err := s.collectAmnezia(ctx); err != nil {
		s.log.Warn("collect amnezia traffic", "err", err)
	}
	err := s.apply(ctx)
	if err != nil {
		s.log.Error("apply config", "err", err)
	}
	if s.agent != nil {
		s.watchCores(ctx)
	}
	s.mu.Lock()
	s.lastSync = s.now()
	s.lastErr = ""
	if err != nil {
		s.lastErr = err.Error()
	}
	s.mu.Unlock()
}

// recordUserChanges writes an event when a user runs out of traffic or time,
// or gets access back. Admin toggles are in the audit log, not here.
func (s *Syncer) recordUserChanges(ctx context.Context, users []store.User, now map[int64]Status) {
	prev := s.userStatus
	s.userStatus = now
	if prev == nil {
		return // first sync after start: nothing to compare with
	}
	for _, u := range users {
		was, ok := prev[u.ID]
		cur := now[u.ID]
		if !ok || was == cur {
			continue
		}
		data := map[string]any{"name": u.Name}
		switch {
		case cur == StatusThrottled:
			data["speedMbps"] = u.EffectiveSpeedMbps()
			s.events.Add(ctx, EventUserThrottled, "warning", u.ID, "", data)
		case cur == StatusLimited:
			s.events.Add(ctx, EventUserLimited, "warning", u.ID, "", data)
		case cur == StatusExpired:
			s.events.Add(ctx, EventUserExpired, "warning", u.ID, "", data)
		case cur == StatusActive && (was == StatusLimited || was == StatusThrottled || was == StatusExpired):
			s.events.Add(ctx, EventUserRestored, "info", u.ID, "", data)
		}
	}
}

// watchCores records a core going down (not running, or reporting an error)
// and coming back.
func (s *Syncer) watchCores(ctx context.Context) {
	for _, c := range s.agent.Health(ctx).Cores {
		if !c.Installed {
			continue
		}
		down := c.Message != ""
		if down && !s.coreDown[c.Name] {
			s.events.Add(ctx, EventCoreDown, "danger", 0, c.Message, map[string]any{"core": c.Name})
		}
		if !down && s.coreDown[c.Name] && c.Running {
			s.events.Add(ctx, EventCoreUp, "info", 0, "", map[string]any{"core": c.Name, "version": c.Version})
		}
		s.coreDown[c.Name] = down
	}
}

func trafficAmounts(deltas []agent.TrafficDelta) map[int64]store.TrafficAmount {
	byUser := map[int64]store.TrafficAmount{}
	for _, d := range deltas {
		if id, ok := compile.UserIDFromEmail(d.Email); ok {
			a := byUser[id]
			a.Up += d.Up
			a.Down += d.Down
			byUser[id] = a
		}
	}
	return byUser
}

func (s *Syncer) collect(ctx context.Context, measureRate bool) error {
	var deltas []agent.TrafficDelta
	var err error
	if s.agent != nil {
		deltas, err = s.agent.Traffic(ctx)
	}
	byUser := trafficAmounts(deltas)
	now := s.now()
	s.sampleRates(byUser, now, measureRate && err == nil)
	if s.localTraffic != nil {
		return errors.Join(err, s.localTraffic.Record(ctx, byUser, now, s.detailEnabled.Load()))
	}
	if len(byUser) > 0 {
		return errors.Join(err, s.store.AddTrafficSample(ctx, byUser, now, s.detailEnabled.Load()))
	}
	return err
}

func (s *Syncer) SetLocalTraffic(l *store.LocalTraffic) { s.localTraffic = l }

func (s *Syncer) apply(ctx context.Context) error {
	inbounds, err := s.store.ListInbounds(ctx)
	if err != nil {
		return err
	}
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	s.applyResets(ctx, users, now)
	active := users[:0:0]
	statuses := make(map[int64]Status, len(users))
	for _, u := range users {
		st := StatusOf(u, now)
		statuses[u.ID] = st
		if st == StatusActive || st == StatusThrottled {
			active = append(active, u)
		}
	}
	s.recordUserChanges(ctx, users, statuses)
	s.applyAmnezia(ctx, statuses)
	rt := compile.DefaultRouting()
	if s.routing != nil {
		if rt, err = s.routing.Compile(ctx); err != nil {
			return err
		}
	}
	all := inbounds
	inbounds = onNode(all, 0)
	nodes, err := s.store.ListNodes(ctx)
	if err != nil {
		return fmt.Errorf("list nodes: %w", err)
	}
	hostOf := s.serverHosts(nodes)
	nodeErr := s.applyNodes(nodes, all, active, rt, hostOf)
	if s.agent == nil {
		return nodeErr
	}
	rt = rt.ForServer(routing.MainServer, s.mainHost, hostOf)
	return errors.Join(nodeErr, s.applyLocal(ctx, inbounds, active, rt))
}

func (s *Syncer) applyLocal(ctx context.Context, inbounds []store.Inbound, active []store.User, rt compile.Routing) error {
	if rt.DNS.Local {
		if s.routing != nil {
			s.localDNS.Dir = s.routing.GeoDir()
		}
		port, release, err := s.localDNS.Reserve()
		if err != nil {
			return fmt.Errorf("local DNS: %w", err)
		}
		defer release()
		rt.DNS.LocalPort = port
	}
	// Один 443 на Reality Xray и sing-box — через распределитель по SNI.
	inbounds, sniCfg, err := compile.SharePorts(inbounds, rt, s.apiAddr, s.panelPort)
	if err != nil {
		return err
	}
	xrayCfg, err := compile.Xray(inbounds, active, s.apiAddr, rt)
	if err != nil {
		return err
	}
	hyCfg, err := compile.Hysteria(inbounds, hysteriaUsers(active), rt)
	if err != nil {
		return err
	}
	sbCfg, err := compile.SingBox(inbounds, active, rt)
	if err != nil {
		return err
	}
	if rt.DNS.Local {
		if _, err := s.localDNS.Configure(rt.DNS, rt.Sites["category-ads-all"]); err != nil {
			return fmt.Errorf("local DNS: %w", err)
		}
	}
	err = s.agent.Apply(ctx, agent.NodeState{Configs: map[string][]byte{
		"xray": xrayCfg, "hysteria": hyCfg, "singbox": sbCfg, "sniproxy": sniCfg,
	}})
	if err == nil && !rt.DNS.Local {
		s.localDNS.Close()
	}
	s.applyHops(ctx, inbounds)
	s.applySpeeds(ctx, active)
	return err
}

func hysteriaUsers(users []store.User) []store.User {
	out := users[:0:0]
	for _, u := range users {
		if u.QuotaExceeded() && u.QuotaAction == "throttle" {
			continue
		}
		out = append(out, u)
	}
	return out
}

// applyHops sends the port hopping ranges of enabled Hysteria2 inbounds to
// the network helper (which ignores an unchanged list).
func (s *Syncer) applyHops(ctx context.Context, inbounds []store.Inbound) {
	if s.hops == nil || ctx.Err() != nil {
		return
	}
	hops := []nethelper.Hop{}
	for _, ib := range inbounds {
		if h, ok := hopFor(ib.Settings.Hysteria, ib.Port); ib.Enabled && ok {
			hops = append(hops, h)
		}
	}
	err := s.hops.SetHops(ctx, hops)
	// Shutdown cancels the HTTP request even if the helper is healthy.
	if ctx.Err() != nil {
		return
	}
	if errors.Is(err, nethelper.ErrNoHelper) && len(hops) == 0 {
		err = nil // nothing asked for; a missing helper does not matter
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg != s.hopErr {
		s.hopErr = msg
		if msg != "" {
			s.log.Warn("port hopping", "err", msg)
			s.events.Add(ctx, EventHopFailed, "warning", 0, "", map[string]any{"error": msg})
		}
	}
}

const EventHopFailed = "hop.failed"
const EventSpeedFailed = "speed.failed"

func (s *Syncer) applySpeeds(ctx context.Context, users []store.User) {
	if s.speeds == nil || ctx.Err() != nil {
		return
	}
	limits := speedLimits(users)
	err := s.speeds.SetSpeedLimits(ctx, limits)
	if ctx.Err() != nil {
		return
	}
	if errors.Is(err, nethelper.ErrNoHelper) && len(limits) == 0 {
		err = nil
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg == s.speedErr {
		return
	}
	s.speedErr = msg
	if msg != "" {
		s.log.Warn("speed limits", "err", msg)
		s.events.Add(ctx, EventSpeedFailed, "warning", 0, "", map[string]any{"error": msg})
	}
}

func speedLimits(users []store.User) []nethelper.SpeedLimit {
	limits := []nethelper.SpeedLimit{}
	for _, u := range users {
		mbps := u.EffectiveSpeedMbps()
		if mark := compile.SpeedMark(u.ID); mbps > 0 && mark != 0 {
			limits = append(limits, nethelper.SpeedLimit{Mark: mark, Mbps: mbps})
		}
	}
	return limits
}

// SetNodes подключает другие наши серверы. Вызывать до Run.
func (s *Syncer) SetNodes(n *Nodes) { s.nodes = n }

func onNode(list []store.Inbound, node int64) []store.Inbound {
	out := []store.Inbound{}
	for _, ib := range list {
		if ib.NodeID == node {
			out = append(out, ib)
		}
	}
	return out
}

// applyNodes собирает конфиги для каждого узла. Узел, который ещё ни разу
// не приходил, ждёт: без адреса его API Xray конфиг не собрать.
func (s *Syncer) applyNodes(nodes []store.Node, all []store.Inbound, active []store.User, rt compile.Routing, hostOf func(string) string) error {
	if s.nodes == nil {
		return nil
	}
	var failures []error
	nrt := rt.ForNode()
	var files []string
	if s.routing != nil {
		g := s.routing.GeoDir()
		files = append(files, filepath.Join(g, "geoip.dat"), filepath.Join(g, "geosite.dat"))
		if nrt.GeoDir != "" && nrt.GeoDir != g {
			files = append(files, filepath.Join(nrt.GeoDir, "geoip.dat"), filepath.Join(nrt.GeoDir, "geosite.dat"))
		}
	}
	for _, node := range nodes {
		api := s.nodes.XrayAPI(node.ID)
		if api == "" {
			continue
		}
		nodeRouting := nrt
		var dnsConfig []byte
		supportsDNS := s.nodes.SupportsDNS(node.ID)
		if rt.DNS.Local && supportsDNS {
			nodeRouting.DNS = rt.DNS
			nodeRouting.DNS.LocalPort = localdns.NodePort
			// Only resolver settings travel to the agent. Its journal stays off.
			d := nodeRouting.DNS
			d.QueryLog = false
			dnsConfig, _ = json.Marshal(d)
		}
		srt := nodeRouting.ForServer(strconv.FormatInt(node.ID, 10), node.Host, hostOf)
		ibs, sniCfg, err := compile.SharePorts(onNode(all, node.ID), srt, api)
		if err != nil {
			failures = append(failures, fmt.Errorf("node %d (%s): allocate ports: %w", node.ID, node.Name, err))
			continue
		}
		xr, err1 := compile.Xray(ibs, active, api, srt)
		hy, err2 := compile.Hysteria(ibs, hysteriaUsers(active), srt)
		sb, err3 := compile.SingBox(ibs, active, srt)
		if err := errors.Join(err1, err2, err3); err != nil {
			failures = append(failures, fmt.Errorf("node %d (%s): compile config: %w", node.ID, node.Name, err))
			continue
		}
		configs := map[string][]byte{"xray": xr, "hysteria": hy, "singbox": sb, "sniproxy": sniCfg}
		if dnsConfig != nil {
			configs["localdns"] = dnsConfig
		}
		s.nodes.SetDesired(node.ID, api, supportsDNS, configs, files, speedLimits(active))
	}
	return errors.Join(failures...)
}

func (s *Syncer) SetPanelPort(port int) { s.panelPort = port }

// SetMainHost — адрес этого сервера, на который другие наши серверы
// отправляют каскадный трафик. Вызывать до Run.
func (s *Syncer) SetMainHost(h string) { s.mainHost = h }

// serverHosts — адрес сервера по его имени в выходах ("main" или id узла).
func (s *Syncer) serverHosts(nodes []store.Node) func(string) string {
	hosts := map[string]string{routing.MainServer: s.mainHost}
	for _, n := range nodes {
		hosts[strconv.FormatInt(n.ID, 10)] = n.Host
	}
	return func(server string) string { return hosts[server] }
}
