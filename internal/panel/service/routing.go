package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"panel/internal/panel/compile"
	"panel/internal/panel/geo"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
	"panel/internal/panel/validate"
	"panel/internal/panel/warp"
)

const (
	routingKey   = "routing"
	geoStatusKey = "geo_status"
	geoEvery     = 24 * time.Hour

	EventGeoUpdated = "geo.updated"
	EventGeoFailed  = "geo.failed"
)

var ErrNoWarp = errors.New("WARP is not registered")

// GeoStatus is what the panel remembers about database updates.
type GeoStatus struct {
	LastCheck   time.Time `json:"lastCheck"`
	LastUpdate  time.Time `json:"lastUpdate"`
	LastError   string    `json:"lastError"`
	LastSource  string    `json:"lastSource"`
	UpdateCount int       `json:"updateCount"`
}

// Routing owns the routing settings, the WARP device and the geo
// databases, and prepares the routing input for the compilers.
type Routing struct {
	store   *store.Store
	events  *Events
	geoDir  string
	changed func()
	restart func() error // restarts cores that read the geo files at start
	log     *slog.Logger
	now     func() time.Time

	mu        sync.Mutex // serializes settings writes and geo updates
	cacheKey  string
	cacheSite map[string]geo.Site
	cacheIP   map[string][]netip.Prefix
	codesKey  string
	codes     map[string]bool // "geosite:openai", "geoip:ru" present in the databases

	listMu    sync.Mutex
	listKey   string
	listSites []string
	listIPs   []string
}

func NewRouting(st *store.Store, events *Events, geoDir string, changed func(), restart func() error, log *slog.Logger) *Routing {
	if changed == nil {
		changed = func() {}
	}
	if restart == nil {
		restart = func() error { return nil }
	}
	return &Routing{store: st, events: events, geoDir: geoDir, changed: changed, restart: restart, log: log, now: time.Now}
}

func (r *Routing) GeoDir() string { return r.geoDir }

// Get returns the saved settings, or the defaults.
func (r *Routing) Get(ctx context.Context) (routing.Settings, error) {
	s := routing.Defaults()
	if _, err := r.store.GetSetting(ctx, routingKey, &s); err != nil {
		return s, err
	}
	if s.Rules == nil {
		s.Rules = []routing.Rule{}
	}
	if s.Presets.WarpServices == nil {
		s.Presets.WarpServices = []string{}
	}
	return s, nil
}

// Save stores settings from the UI. The WARP device and the bridge are
// managed here, never taken from the request.
func (r *Routing) Save(ctx context.Context, adminID int64, in routing.Settings) (routing.Settings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.saveLocked(ctx, adminID, in)
}
func (r *Routing) saveLocked(ctx context.Context, adminID int64, in routing.Settings) (routing.Settings, error) {
	cur, err := r.Get(ctx)
	if err != nil {
		return cur, err
	}
	users, err := r.store.ListUsers(ctx)
	if err != nil {
		return cur, err
	}
	exists := func(id int64) bool {
		return slices.ContainsFunc(users, func(u store.User) bool { return u.ID == id })
	}
	in.WARP.Account, in.Bridge = cur.WARP.Account, cur.Bridge
	in.WARP.Alternate = cur.WARP.Alternate
	if err := carryOutbounds(&in, cur); err != nil {
		return cur, err
	}
	next, err := routing.Normalize(in, exists)
	if err != nil {
		return cur, err
	}
	next.GroupBridges = nil
	if len(next.Groups) > 0 {
		next.GroupBridges = map[string]routing.Bridge{}
	}
	for _, g := range next.Groups {
		b := cur.GroupBridges[g.ID]
		if b.Port == 0 {
			port, e := freeLoopbackPort()
			if e != nil {
				return cur, e
			}
			b = routing.Bridge{Port: port, User: "group", Password: randomToken(16)}
		}
		next.GroupBridges[g.ID] = b
	}
	if err := r.validateExits(ctx, next); err != nil {
		return cur, err
	}
	if next.WARP.Mode != routing.WarpOff && next.WARP.Account == nil {
		return cur, validate.Fail("warp.mode", "register WARP first")
	}
	r.remember(ctx, cur, next)
	if err := r.store.SetSetting(ctx, routingKey, next); err != nil {
		return cur, err
	}
	r.audit(ctx, adminID, "routing.update", "routing", "", map[string]any{
		"rules": len(next.Rules), "warp": next.WARP.Mode, "dns": next.DNS.Upstream, "geo": next.Geo.Source,
	})
	r.changed()
	return next, nil
}

// RegisterWarp switches devices, or reissues only the selected transport.
func (r *Routing) RegisterWarp(ctx context.Context, adminID int64, transport string) (routing.Settings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.Get(ctx)
	if err != nil {
		return s, err
	}
	old := s.WARP.Account
	if transport == "" {
		transport = "wireguard"
		if old != nil && old.Masque != "" {
			transport = "masque"
		}
	}
	if transport != "masque" && transport != "wireguard" {
		return s, validate.Fail("transport", "wireguard or masque")
	}
	masque := transport == "masque"
	switching := old != nil && (old.Masque != "") != masque
	if s.WARP.Mode == routing.WarpOff {
		s.WARP.Mode = routing.WarpRules
	}
	if s.Bridge.Port == 0 {
		port, err := freeLoopbackPort()
		if err != nil {
			return s, err
		}
		s.Bridge = routing.Bridge{Port: port, User: "warp", Password: randomToken(16)}
	}
	var acc *routing.WarpAccount
	reuse := switching && s.WARP.Alternate != nil
	switch {
	case reuse:
		acc = s.WARP.Alternate
	case masque:
		acc, err = warp.RegisterMasque(ctx)
	default:
		acc, err = warp.Register(ctx)
	}
	if err != nil {
		return s, err
	}
	if switching {
		s.WARP.Alternate = old
	}
	s.WARP.Account = acc
	if err := r.store.SetSetting(ctx, routingKey, s); err != nil {
		if !reuse && (old == nil || old.ID != acc.ID) {
			revokeDevice(ctx, acc)
		}
		return s, err
	}
	if !switching && old != nil && old.ID != acc.ID {
		revokeDevice(ctx, old)
	}
	r.audit(ctx, adminID, "warp.register", "warp", acc.ID, map[string]any{"transport": transport, "reused": reuse})
	r.changed()
	return s, nil
}

// SetWarpLicense applies a WARP+ key.
func (r *Routing) SetWarpLicense(ctx context.Context, adminID int64, license string) (routing.Settings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.Get(ctx)
	if err != nil {
		return s, err
	}
	if s.WARP.Account == nil || s.WARP.Account.Masque != "" {
		return s, ErrNoWarp
	}
	if len(license) < 8 || len(license) > 64 {
		return s, validate.Fail("license", "a WARP+ key looks like xxxxxxxx-xxxxxxxx-xxxxxxxx")
	}
	plus, err := warp.SetLicense(ctx, s.WARP.Account, license)
	if err != nil {
		return s, err
	}
	s.WARP.Account.License, s.WARP.Account.WarpPlus = license, plus
	if err := r.store.SetSetting(ctx, routingKey, s); err != nil {
		return s, err
	}
	r.audit(ctx, adminID, "warp.license", "warp", s.WARP.Account.ID, nil)
	return s, nil
}

// DeleteWarp forgets the device and turns WARP off.
func (r *Routing) DeleteWarp(ctx context.Context, adminID int64) (routing.Settings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.Get(ctx)
	if err != nil {
		return s, err
	}
	old := s.WARP.Account
	s.WARP = routing.WarpSettings{Mode: routing.WarpOff, Account: s.WARP.Alternate}
	if err := r.store.SetSetting(ctx, routingKey, s); err != nil {
		return s, err
	}
	if old != nil {
		revokeDevice(ctx, old)
	}
	r.audit(ctx, adminID, "warp.delete", "warp", "", nil)
	r.changed()
	return s, nil
}

// CheckWarp fetches Cloudflare's trace through WARP, and directly for
// comparison.
func (r *Routing) CheckWarp(ctx context.Context) (through, direct warp.Trace, err error) {
	s, err := r.Get(ctx)
	if err != nil {
		return
	}

	if !s.WarpUsable() || s.Bridge.Port == 0 {
		return through, direct, ErrNoWarp
	}
	through, err = warp.CheckWARP(ctx, &s.Bridge)
	direct, _ = warp.Check(ctx, nil)
	return through, direct, err
}

func (r *Routing) GeoStatus(ctx context.Context) GeoStatus {
	var st GeoStatus
	r.store.GetSetting(ctx, geoStatusKey, &st)
	return st
}

// UpdateGeo downloads the databases from the configured source now.
func (r *Routing) UpdateGeo(ctx context.Context) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.Get(ctx)
	if err != nil {
		return false, err
	}
	ipURL, siteURL := s.Geo.GeoIPURL, s.Geo.GeoSiteURL
	if src, ok := routing.GeoSources[s.Geo.Source]; ok {
		ipURL, siteURL = src[0], src[1]
	}
	st := r.GeoStatus(ctx)
	st.LastCheck = r.now().UTC()
	changed, err := geo.Update(ctx, r.geoDir, ipURL, siteURL)
	if err != nil {
		st.LastError = err.Error()
		r.store.SetSetting(ctx, geoStatusKey, st)
		r.events.Add(ctx, EventGeoFailed, "warning", 0, "", map[string]any{"error": err.Error()})
		return false, err
	}
	st.LastError = ""
	if changed || st.LastSource != s.Geo.Source {
		st.LastUpdate, st.LastSource = st.LastCheck, s.Geo.Source
		st.UpdateCount++
	}
	r.store.SetSetting(ctx, geoStatusKey, st)
	if changed {
		r.cacheKey = ""
		r.events.Add(ctx, EventGeoUpdated, "info", 0, "", map[string]any{"source": s.Geo.Source})
		if err := r.restart(); err != nil {
			r.log.Warn("restart cores after geo update", "err", err)
		}
		r.changed() // sing-box gets the new lists inlined
	}
	return changed, nil
}

// RunGeoUpdates keeps the databases fresh: shortly after start, then daily.
func (r *Routing) RunGeoUpdates(ctx context.Context) {
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s, err := r.Get(ctx)
		st := r.GeoStatus(ctx)
		if err == nil && s.Geo.AutoUpdate && r.now().Sub(st.LastCheck) >= geoEvery-time.Minute {
			if _, err := r.UpdateGeo(ctx); err != nil {
				r.log.Warn("geo update failed", "err", err)
			}
		}
		t.Reset(time.Hour)
	}
}

// GeoCodes lists the categories of the installed databases, read once per
// database version (runetfreedom's geosite.dat alone is ~86 MB).
func (r *Routing) GeoCodes() (sites, ips []string) {
	files := r.fileKey()
	r.listMu.Lock()
	defer r.listMu.Unlock()
	if files != r.listKey {
		var err1, err2 error
		r.listSites, err1 = geo.Codes(filepath.Join(r.geoDir, "geosite.dat"))
		r.listIPs, err2 = geo.Codes(filepath.Join(r.geoDir, "geoip.dat"))
		r.listKey = files
		if err1 != nil || err2 != nil {
			r.listKey = ""
		}
		debug.FreeOSMemory()
	}
	return r.listSites, r.listIPs
}

// hysteriaGeo writes (once per database version and set of categories) a
// directory with geo files trimmed to what the rules use, and returns it.
// The name changes with the content, so Hysteria restarts by itself.
func (r *Routing) hysteriaGeo(key string, sites, ips []string) string {
	if len(sites)+len(ips) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	name := "hysteria-" + hex.EncodeToString(sum[:6])
	dir := filepath.Join(r.geoDir, name)
	if _, err := os.Stat(filepath.Join(dir, "geoip.dat")); err != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			r.log.Warn("hysteria geo subset", "err", err)
			return r.geoDir
		}
		err1 := geo.Subset(filepath.Join(r.geoDir, "geosite.dat"), filepath.Join(dir, "geosite.dat"), sites)
		err2 := geo.Subset(filepath.Join(r.geoDir, "geoip.dat"), filepath.Join(dir, "geoip.dat"), ips)
		if err := errors.Join(err1, err2); err != nil {
			r.log.Warn("hysteria geo subset", "err", err)
			os.RemoveAll(dir)
			return r.geoDir
		}
		debug.FreeOSMemory()
	}
	// Older subsets go once they cannot be needed for a rollback any more.
	if old, _ := filepath.Glob(filepath.Join(r.geoDir, "hysteria-*")); len(old) > 0 {
		for _, o := range old {
			if st, err := os.Stat(o); err == nil && filepath.Base(o) != name && time.Since(st.ModTime()) > time.Hour {
				os.RemoveAll(o)
			}
		}
	}
	return dir
}

// Compile prepares the routing input for the compilers. The geo categories
// sing-box needs are extracted once per database version.
func (r *Routing) Compile(ctx context.Context) (compile.Routing, error) {
	s, err := r.Get(ctx)
	if err != nil {
		return compile.Routing{}, err
	}
	files := r.fileKey()
	r.mu.Lock()
	if files != r.codesKey {
		siteCodes, ipCodes := r.GeoCodes()
		set := make(map[string]bool, len(siteCodes)+len(ipCodes))
		for _, c := range siteCodes {
			set["geosite:"+c] = true
		}
		for _, c := range ipCodes {
			set["geoip:"+c] = true
		}
		r.codesKey, r.codes = files, set
	}
	codes := r.codes
	r.mu.Unlock()
	has := func(entry string) bool {
		name, _, _ := strings.Cut(entry, "@")
		return codes[name]
	}
	rules, _ := s.Expand(compile.Email, has)
	sites, ips := routing.GeoNames(rules)
	for _, n := range s.DNS.DNSGeoNames() {
		if has("geosite:"+n) && !slices.Contains(sites, n) {
			sites = append(sites, n)
		}
	}
	key := files + "|" + joinKey(sites, ips)
	r.mu.Lock()
	if key != r.cacheKey {
		siteMap, err1 := geo.Sites(filepath.Join(r.geoDir, "geosite.dat"), sites)
		ipMap, err2 := geo.IPs(filepath.Join(r.geoDir, "geoip.dat"), ips)
		if err := errors.Join(err1, err2); err != nil && len(sites)+len(ips) > 0 {
			r.log.Warn("read geo databases", "err", err)
		}
		r.cacheKey, r.cacheSite, r.cacheIP = key, siteMap, ipMap
		if err1 != nil && len(sites) > 0 || err2 != nil && len(ips) > 0 {
			r.cacheKey = ""
		}
		// The databases are read whole (tens of MB) to keep a few categories;
		// hand that memory back now rather than at the next GC cycle.
		debug.FreeOSMemory()
	}
	siteMap, ipMap := r.cacheSite, r.cacheIP
	r.mu.Unlock()
	return compile.NewRouting(s, r.hysteriaGeo(key, sites, ips), has, siteMap, ipMap), nil
}

// PreviewRouting borrows only current, immutable geo tables. A draft can
// reference new categories. Leave those unknown instead of guessing a match
// or rebuilding the production cache and the Hysteria files on each click.
func (r *Routing) PreviewRouting(s routing.Settings) compile.Routing {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cacheKey != "" && strings.HasPrefix(r.cacheKey, r.fileKey()+"|") {
		return compile.NewRouting(s, "", nil, r.cacheSite, r.cacheIP)
	}
	return compile.NewRouting(s, "", nil, nil, nil)
}

func joinKey(sites, ips []string) string {
	k := ""
	for _, s := range sites {
		k += "s:" + s + ","
	}
	for _, s := range ips {
		k += "i:" + s + ","
	}
	return k
}

func (r *Routing) fileKey() string {
	k := ""
	for _, i := range geo.Installed(r.geoDir) {
		k += i.Name + strconv.FormatInt(i.Modified.UnixNano(), 10) + strconv.FormatInt(i.Size, 10)
	}
	return k
}

func freeLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func randomToken(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (r *Routing) audit(ctx context.Context, adminID int64, action, targetType, targetID string, diff any) {
	r.store.AddAudit(ctx, store.AuditEntry{AdminID: adminID, Action: action, TargetType: targetType, TargetID: targetID, Diff: diff}, r.now())
}

// Country is a country the geoip database knows, for the country picker.
type Country struct {
	Code    string `json:"code"`
	HasSite bool   `json:"hasSite"` // a geosite category-<code> exists too
}

// Countries lists two-letter geoip codes and whether the ru-blocked lists
// are installed.
func (r *Routing) Countries() (list []Country, ruBlocked bool) {
	sites, ips := r.GeoCodes()
	list = []Country{}
	for _, c := range ips {
		if len(c) == 2 && c[0] >= 'a' && c[0] <= 'z' && c[1] >= 'a' && c[1] <= 'z' {
			list = append(list, Country{Code: c, HasSite: slices.Contains(sites, "category-"+c)})
		}
	}
	return list, slices.Contains(sites, routing.RuBlocked) || slices.Contains(ips, routing.RuBlocked)
}

// carryOutbounds keeps the stored link and bridge of exits the UI sends back
// by id (it never receives links, which hold passwords) and gives new exits
// an id and a bridge.
func carryOutbounds(in *routing.Settings, cur routing.Settings) error {
	for i := range in.Outbounds {
		o := &in.Outbounds[i]
		// Ключи каскада — только с сервера, не из запроса.
		o.Cascade = nil
		if old := findOutbound(cur, o.ID); old != nil {
			// Older web clients only send the ID and name on unrelated edits.
			if o.Server == "" && o.Link == "" {
				o.Server = old.Server
			}
			if old.Server == o.Server {
				o.Cascade = old.Cascade
			}
		}
		if o.Server != "" && o.Cascade == nil {
			c, err := newCascade()
			if err != nil {
				return err
			}
			o.Cascade = c
		}
		if old := findOutbound(cur, o.ID); old != nil {
			if o.Link == "" {
				o.Link = old.Link
			}
			o.Bridge = old.Bridge
			continue
		}
		// A brand new exit gets an id; one coming back with a rollback keeps
		// its id (rules refer to it) and its bridge.
		if o.ID == "" {
			o.ID = strings.ToLower(randomToken(4))
		}
		if o.Bridge.Port == 0 {
			port, err := freeLoopbackPort()
			if err != nil {
				return err
			}
			o.Bridge = routing.Bridge{Port: port, User: "out", Password: randomToken(16)}
		}
	}
	return nil
}

func findOutbound(s routing.Settings, id string) *routing.CustomOutbound {
	for i := range s.Outbounds {
		if id != "" && s.Outbounds[i].ID == id {
			return &s.Outbounds[i]
		}
	}
	return nil
}

// CheckOutbound fetches Cloudflare's trace through a custom exit.
func (r *Routing) CheckOutbound(ctx context.Context, id string) (warp.Trace, error) {
	s, err := r.Get(ctx)
	if err != nil {
		return warp.Trace{}, err
	}
	o := findOutbound(s, id)
	if o == nil {
		return warp.Trace{}, store.ErrNotFound
	}
	// ForServer resolves the local destination to direct and creates no
	// SOCKS bridge for it. Never fall back to direct for a remote exit.
	if o.Server == routing.MainServer {
		return warp.Check(ctx, nil)
	}
	return warp.Check(ctx, &o.Bridge)
}

const routingHistoryKey = "routing_history"
const historyKeep = 20

// RoutingVersion is a previous state of the routing settings.
type RoutingVersion struct {
	At       time.Time        `json:"at"`
	Changed  []string         `json:"changed"` // sections that differ from the version after it
	Settings routing.Settings `json:"settings"`
}

// ID also works for snapshots written before version checks were introduced.
// Include the contents because two saves can share a timestamp.
func (v RoutingVersion) ID() string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

var ErrHistoryChanged = errors.New("routing history changed")

// sections compares the parts of the settings an admin edits.
func sections(a, b routing.Settings) []string {
	var out []string
	eq := func(x, y any) bool {
		bx, _ := json.Marshal(x)
		by, _ := json.Marshal(y)
		return bytes.Equal(bx, by)
	}
	for _, c := range []struct {
		name string
		x, y any
	}{
		{"protection", []bool{a.Presets.BlockPrivate, a.Presets.BlockSMTP, a.Presets.BlockBittorrent, a.Presets.BlockAds, a.Presets.GoogleIPv4}, []bool{b.Presets.BlockPrivate, b.Presets.BlockSMTP, b.Presets.BlockBittorrent, b.Presets.BlockAds, b.Presets.GoogleIPv4}},
		{"countries", a.Presets.Countries, b.Presets.Countries},
		{"warp", []any{a.WARP.Mode, a.Presets.WarpServices}, []any{b.WARP.Mode, b.Presets.WarpServices}},
		{"rules", a.Rules, b.Rules},
		{"outbounds", a.Outbounds, b.Outbounds},
		{"groups", a.Groups, b.Groups},
		{"dns", a.DNS, b.DNS},
		{"geo", a.Geo, b.Geo},
		{"client", a.Client, b.Client},
	} {
		if !eq(c.x, c.y) {
			out = append(out, c.name)
		}
	}
	return out
}

// remember keeps cur as a version when next changes something.
func (r *Routing) remember(ctx context.Context, cur, next routing.Settings) {
	changed := sections(cur, next)
	if len(changed) == 0 {
		return
	}
	var list []RoutingVersion
	r.store.GetSetting(ctx, routingHistoryKey, &list)
	// Rollback always preserves live devices. Never archive their credentials.
	cur.WARP.Account, cur.WARP.Alternate = nil, nil
	list = append([]RoutingVersion{{At: r.now().UTC(), Changed: changed, Settings: cur}}, list...)
	if len(list) > historyKeep {
		list = list[:historyKeep]
	}
	r.store.SetSetting(ctx, routingHistoryKey, list)
}

// History lists previous versions, newest first.
func (r *Routing) History(ctx context.Context) []RoutingVersion {
	var list []RoutingVersion
	r.store.GetSetting(ctx, routingHistoryKey, &list)
	if list == nil {
		list = []RoutingVersion{}
	}
	return list
}

// Rollback brings version i back. WARP and the bridges are live resources,
// not settings, so they stay as they are now.
func (r *Routing) Rollback(ctx context.Context, adminID int64, i int, expectedID string) (routing.Settings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.History(ctx)
	if i < 0 || i >= len(list) {
		return routing.Settings{}, store.ErrNotFound
	}
	// Check under the same lock as the write, never against a stale list.
	if list[i].ID() != expectedID {
		return routing.Settings{}, ErrHistoryChanged
	}
	old := list[i].Settings
	cur, err := r.Get(ctx)
	if err != nil {
		return cur, err
	}
	old.WARP.Account, old.WARP.Alternate = cur.WARP.Account, cur.WARP.Alternate
	if old.WARP.Account == nil {
		old.WARP.Mode = routing.WarpOff
	}
	next, err := r.saveLocked(ctx, adminID, old)
	if err == nil {
		r.audit(ctx, adminID, "routing.rollback", "routing", "", map[string]any{"to": list[i].At})
	}
	return next, err
}

const (
	EventWarpRestarted = "warp.restarted"
	EventWarpRecovered = "warp.recovered"
)

// RunWarpWatch раз в 5 минут проверяет WARP через мост. После двух неудач
// подряд переводит WARP на следующий порт (новый конфиг перезапускает Xray,
// который держит сессию WireGuard). Когда WARP снова ответил — сообщает.
func (r *Routing) RunWarpWatch(ctx context.Context, restartXray func() error) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	fails := 0
	var accountID string
	var downSince time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s, err := r.Get(ctx)
		if err != nil || !s.WarpUsable() || s.Bridge.Port == 0 {
			fails, downSince = 0, time.Time{}
			continue
		}
		c, cancel := context.WithTimeout(ctx, 20*time.Second)
		if accountID != s.WARP.Account.ID {
			accountID = s.WARP.Account.ID
			fails = 0
			downSince = time.Time{}
		}
		_, err = warp.CheckWARP(c, &s.Bridge)
		cancel()
		if err == nil {
			fails = 0
			if !downSince.IsZero() {
				mins := int(r.now().Sub(downSince).Minutes())
				r.events.Add(ctx, EventWarpRecovered, "info", 0, "", map[string]any{"endpoint": s.WARP.Account.Endpoint, "minutes": mins})
				downSince = time.Time{}
			}
			continue
		}
		fails++
		r.log.Warn("warp check failed", "err", err, "in_a_row", fails)
		if fails < 2 {
			continue
		}
		fails = 0
		if downSince.IsZero() {
			downSince = r.now()
		}
		ep, rerr := r.rotateWarp(ctx, accountID, s.WARP.Account.Endpoint)
		if rerr == ErrNoWarp || ctx.Err() != nil {
			continue
		}
		if rerr != nil || s.WARP.Account.Masque != "" {
			// MASQUE stays on UDP 443. Only WireGuard rotates ports.
			if rerr != nil {
				r.log.Warn("rotate warp endpoint", "err", rerr)
			}
			if rerr := restartXray(); rerr != nil {
				r.log.Warn("restart xray for warp", "err", rerr)
			}
		}
		r.events.Add(ctx, EventWarpRestarted, "warning", 0, err.Error(), map[string]any{"endpoint": ep})
	}
}

// rotateWarp переводит WARP на следующий порт и применяет конфиг.
func (r *Routing) rotateWarp(ctx context.Context, id, endpoint string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.Get(ctx)
	if err != nil {
		return "", err
	}
	if !s.WarpUsable() || s.WARP.Account.ID != id || s.WARP.Account.Endpoint != endpoint {
		return "", ErrNoWarp
	}
	if s.WARP.Account.Masque != "" {
		return endpoint, nil
	}
	s.WARP.Account.Endpoint = warp.NextEndpoint(s.WARP.Account.Endpoint)
	if err := r.store.SetSetting(ctx, routingKey, s); err != nil {
		return "", err
	}
	r.changed()
	return s.WARP.Account.Endpoint, nil
}

// newCascade — ключи скрытого подключения для выхода через наш сервер.
func newCascade() (*routing.Cascade, error) {
	priv, pub, err := NewRealityKeys()
	if err != nil {
		return nil, err
	}
	return &routing.Cascade{
		Port: 20000 + int(randomUint16()%40000), UUID: NewUUID(),
		PrivateKey: priv, PublicKey: pub, ShortID: randomHex(8), SNI: "www.microsoft.com",
	}, nil
}
func revokeDevice(ctx context.Context, acc *routing.WarpAccount) {
	if acc.Token == "" {
		return
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_ = warp.Delete(c, acc)
}
func routingPort(s routing.Settings, node int64, port int) bool {
	for _, b := range s.GroupBridges {
		if b.Port == port {
			return true
		}
	}
	server := strconv.FormatInt(node, 10)
	if node == 0 {
		server = routing.MainServer
		if s.Bridge.Port == port {
			return true
		}
	}
	for _, o := range s.Outbounds {
		if o.Bridge.Port == port || o.Server == server && o.Cascade != nil && o.Cascade.Port == port {
			return true
		}
	}
	return false
}

func (r *Routing) validateExits(ctx context.Context, s routing.Settings) error {
	if len(s.Outbounds) == 0 && len(s.Groups) == 0 {
		return nil
	}
	nodes, err := r.store.ListNodes(ctx)
	if err != nil {
		return err
	}
	servers := map[string]bool{routing.MainServer: true}
	for _, n := range nodes {
		servers[strconv.FormatInt(n.ID, 10)] = true
	}
	bridges := map[int]bool{s.Bridge.Port: true}
	for _, g := range s.Groups {
		p := s.GroupBridges[g.ID].Port
		if p == 0 || bridges[p] {
			return validate.Fail("groups", "invalid bridge port")
		}
		bridges[p] = true
	}
	for _, o := range s.Outbounds {
		if bridges[o.Bridge.Port] {
			return validate.Fail("outbounds", "duplicate bridge port")
		}
		bridges[o.Bridge.Port] = true
	}
	used := map[string]bool{}
	for _, o := range s.Outbounds {
		if o.Server == "" {
			continue
		}
		if !servers[o.Server] || o.Cascade == nil {
			return validate.Fail("outbounds", "unknown cascade server")
		}
		port := o.Cascade.Port
		key := o.Server + ":" + strconv.Itoa(port)
		if used[key] || bridges[port] {
			return validate.Fail("outbounds", "cascade port already in use")
		}
		used[key] = true
	}
	ins, err := r.store.ListInbounds(ctx)
	if err != nil {
		return err
	}
	for _, ib := range ins {
		if ib.Enabled && slices.Contains(Networks(ib.Protocol), "tcp") && routingPort(s, ib.NodeID, ib.Port) {
			return validate.Fail("outbounds", "TCP port already used by inbound: "+strconv.Itoa(ib.Port))
		}
	}
	return nil
}
