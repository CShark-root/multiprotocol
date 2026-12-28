package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"panel/internal/agent"
	"panel/internal/nethelper"
	"panel/internal/nodeproto"
	"panel/internal/panel/compile"
	"panel/internal/panel/store"
	"panel/internal/panel/validate"
)

// Узлы — другие наши серверы. Панель хранит для каждого желаемое состояние
// (конфиги ядер), а агент забирает его сам через sync и приносит трафик,
// кто онлайн и состояние ядер.

const (
	EventNodeDown = "node.down"
	EventNodeUp   = "node.up"
)

// nodeOffline — сколько без связи, чтобы считать узел недоступным.
const nodeOffline = 2 * time.Minute

type nodeState struct {
	localDNS bool
	hash     string
	configs  map[string][]byte
	limits   []nethelper.SpeedLimit
	files    map[string]string // путь относительно dataDir → sha256
	ready    bool              // желаемое состояние уже собрано

	rates         map[string]UserRate
	rateSampleAt  time.Time
	online        map[string]agent.OnlineEntry
	onlinePartial bool
	health        agent.NodeHealth
	version       string
	xrayAPI       string
	applied       string
	applyErr      string
	seen          time.Time
	down          bool // уже сообщили, что узел пропал

	wake chan struct{} // будит ждущий sync
}

type Nodes struct {
	store   *store.Store
	events  *Events
	dataDir string
	log     *slog.Logger
	now     func() time.Time
	changed func() // попросить синхронизацию собрать конфиги

	registration sync.RWMutex // serializes token changes with report ingestion, never with long polling
	mu           sync.Mutex
	states       map[int64]*nodeState
	sums         map[string]fileSum // кэш sha256 файлов по пути
}

type fileSum struct {
	size int64
	mod  time.Time
	sum  string
}

func NewNodes(st *store.Store, events *Events, dataDir string, log *slog.Logger) *Nodes {
	return &Nodes{store: st, events: events, dataDir: dataDir, log: log, now: time.Now, changed: func() {},
		states: map[int64]*nodeState{}, sums: map[string]fileSum{}}
}

// SetChanged задаёт, как попросить пересобрать конфиги (Syncer.Trigger).
func (n *Nodes) SetChanged(fn func()) { n.changed = fn }

func (n *Nodes) state(id int64) *nodeState {
	s := n.states[id]
	if s == nil {
		s = &nodeState{wake: make(chan struct{}, 1), online: map[string]agent.OnlineEntry{}}
		n.states[id] = s
	}
	return s
}

func newToken() (token, hash string) {
	b := make([]byte, 32)
	rand.Read(b)
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token)
}

func hashToken(t string) string {
	s := sha256.Sum256([]byte(t))
	return hex.EncodeToString(s[:])
}

func checkNodeFields(name, host string) (string, string, error) {
	name, host = strings.TrimSpace(name), strings.TrimSpace(host)
	if name == "" || len(name) > 64 || strings.ContainsAny(name, "\x00\r\n") {
		return "", "", validate.Fail("name", "1–64 characters")
	}
	if host == "" || len(host) > 253 || strings.ContainsAny(host, " /\\\"'\x00\r\n") {
		return "", "", validate.Fail("host", "an IP address or a domain")
	}
	return name, host, nil
}

// Create добавляет узел и возвращает токен — он показывается один раз.
func (n *Nodes) Create(ctx context.Context, name, host string) (store.Node, string, error) {
	name, host, err := checkNodeFields(name, host)
	if err != nil {
		return store.Node{}, "", err
	}
	token, hash := newToken()
	node, err := n.store.CreateNode(ctx, name, host, hash, n.now())
	return node, token, err
}

func (n *Nodes) Update(ctx context.Context, id int64, name, host string) (store.Node, error) {
	name, host, err := checkNodeFields(name, host)
	if err != nil {
		return store.Node{}, err
	}
	node, err := n.store.UpdateNode(ctx, id, name, host)
	if err == nil {
		n.changed() // адрес узла попадает в ссылки
	}
	return node, err
}

// NewToken выдаёт узлу новый токен (старый перестаёт работать).
func (n *Nodes) NewToken(ctx context.Context, id int64) (string, error) {
	n.registration.Lock()
	defer n.registration.Unlock()
	token, hash := newToken()
	if err := n.store.SetNodeToken(ctx, id, hash); err != nil {
		return "", err
	}
	n.forgetNode(id)
	return token, nil
}

func (n *Nodes) forgetNode(id int64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if s := n.states[id]; s != nil {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	delete(n.states, id)
}

var ErrNodeInUse = errors.New("node is used by a cascade")

func (n *Nodes) Delete(ctx context.Context, id int64, rt *Routing) error {
	if rt != nil {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		settings, err := rt.Get(ctx)
		if err != nil {
			return err
		}
		for _, exit := range settings.Outbounds {
			if exit.Server == strconv.FormatInt(id, 10) {
				return ErrNodeInUse
			}
		}
	}
	n.registration.Lock()
	defer n.registration.Unlock()
	if err := n.store.DeleteNode(ctx, id); err != nil {
		return err
	}
	n.forgetNode(id)
	n.changed()
	return nil
}

// Authenticate находит узел по токену из заголовка Authorization.
func (n *Nodes) Authenticate(ctx context.Context, token string) (store.Node, error) {
	if len(token) < 40 || len(token) > 100 {
		return store.Node{}, store.ErrNotFound
	}
	return n.store.NodeByToken(ctx, hashToken(token))
}

// SetDesired задаёт состояние узла: конфиги ядер и файлы (абсолютные пути
// внутри dataDir), которые ему нужны.
func (n *Nodes) SetDesired(id int64, api string, supportsDNS bool, configs map[string][]byte, files []string, limits []nethelper.SpeedLimit) {
	sums := map[string]string{}
	for _, abs := range files {
		rel, err := filepath.Rel(n.dataDir, abs)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		if sum := n.fileSum(abs); sum != "" {
			sums[filepath.ToSlash(rel)] = sum
		}
	}
	h := sha256.New()
	for _, k := range slices.Sorted(maps.Keys(configs)) {
		h.Write([]byte(k + "\x00"))
		h.Write(configs[k])
		h.Write([]byte{0})
	}
	for _, k := range slices.Sorted(maps.Keys(sums)) {
		h.Write([]byte(k + "=" + sums[k] + "\x00"))
	}
	encodedLimits, _ := json.Marshal(limits)
	h.Write(encodedLimits)
	hash := hex.EncodeToString(h.Sum(nil))[:16]
	n.mu.Lock()
	s := n.states[id]
	if s == nil || s.xrayAPI != api || s.localDNS != supportsDNS || (!supportsDNS && configs["localdns"] != nil) {
		n.mu.Unlock()
		return // node disappeared or changed capabilities during compilation
	}
	changed := !s.ready || s.hash != hash
	s.hash, s.configs, s.limits, s.files, s.ready = hash, configs, limits, sums, true
	n.mu.Unlock()
	if changed {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (n *Nodes) fileSum(abs string) string {
	st, err := os.Stat(abs)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	n.mu.Lock()
	c, ok := n.sums[abs]
	n.mu.Unlock()
	if ok && c.size == st.Size() && c.mod.Equal(st.ModTime()) {
		return c.sum
	}
	f, err := os.Open(abs)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	sum := hex.EncodeToString(h.Sum(nil))
	n.mu.Lock()
	n.sums[abs] = fileSum{size: st.Size(), mod: st.ModTime(), sum: sum}
	n.mu.Unlock()
	return sum
}

// FilePath — абсолютный путь файла, если этот файл узлу положен.
func (n *Nodes) FilePath(id int64, rel string) (string, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.states[id]
	if s == nil {
		return "", false
	}
	if _, ok := s.files[rel]; !ok {
		return "", false
	}
	return filepath.Join(n.dataDir, filepath.FromSlash(rel)), true
}

// XrayAPI — адрес API Xray, который сообщил узел ("" — ещё не приходил).
func (n *Nodes) SupportsDNS(id int64) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.states[id] != nil && n.states[id].localDNS
}
func (n *Nodes) XrayAPI(id int64) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if s := n.states[id]; s != nil {
		return s.xrayAPI
	}
	return ""
}

// Only use a fresh report from the node that actually hosts the inbound.
func (n *Nodes) XrayVersion(id int64) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.states[id]
	if s == nil || n.now().Sub(s.seen) > nodeOffline {
		return ""
	}
	for _, c := range s.health.Cores {
		if c.Name == "xray" && c.Running {
			return c.Version
		}
	}
	return ""
}

// Sync обрабатывает приход агента: забирает отчёт и отдаёт желаемое
// состояние. Если отдавать нечего, ждёт изменений до MaxWait.
func (n *Nodes) Sync(ctx context.Context, token string, req nodeproto.SyncRequest) (nodeproto.SyncResponse, error) {
	n.registration.RLock()
	node, err := n.Authenticate(ctx, token)
	if err != nil {
		n.registration.RUnlock()
		return nodeproto.SyncResponse{}, err
	}
	now := n.now()
	accepted := true
	if len(req.Traffic) > 0 {
		var err error
		accepted, err = n.store.RecordNodeTraffic(ctx, node.ID, req.TrafficID, trafficAmounts(req.Traffic), now, TrafficSettingsOf(ctx, n.store).Detailed)
		if err != nil {
			n.registration.RUnlock()
			return nodeproto.SyncResponse{}, err
		}
	}
	n.mu.Lock()
	s := n.state(node.ID)
	if accepted {
		s.sampleRates(req.Traffic, now)
	}
	if req.Online != nil {
		s.online = req.Online
		s.onlinePartial = req.OnlinePartial
	}
	s.health, s.version, s.applied, s.applyErr = req.Health, req.AgentVersion, req.Applied, req.ApplyError
	newAPI := req.XrayAPI != s.xrayAPI || req.LocalDNS != s.localDNS
	s.localDNS = req.LocalDNS
	if newAPI {
		s.ready = false
		s.hash, s.configs, s.files, s.limits = "", nil, nil, nil
	}
	s.xrayAPI = req.XrayAPI
	wasDown := s.down
	s.seen, s.down = now, false
	n.mu.Unlock()
	n.store.TouchNode(ctx, node.ID, now)
	n.registration.RUnlock()
	if wasDown {
		n.events.Add(ctx, EventNodeUp, "info", 0, "", map[string]any{"node": node.Name})
	}
	if newAPI {
		n.changed()
	}

	if req.CommandAck != "" {
		if err := n.store.AckNodeCommand(ctx, node.ID, req.CommandAck); err != nil {
			return nodeproto.SyncResponse{}, err
		}
	}
	wait := time.NewTimer(nodeproto.MaxWait * time.Second)
	defer wait.Stop()
	for {
		cmd, receipt, err := n.store.NextNodeCommand(ctx, node.ID)
		if err != nil {
			return nodeproto.SyncResponse{}, err
		}
		n.mu.Lock()
		if n.states[node.ID] != s {
			n.mu.Unlock()
			return nodeproto.SyncResponse{}, store.ErrNotFound
		}
		if s.xrayAPI != req.XrayAPI || s.localDNS != req.LocalDNS {
			n.mu.Unlock()
			return nodeproto.SyncResponse{}, nil
		}
		ready := s.ready
		resp := nodeproto.SyncResponse{Hash: s.hash, Files: maps.Clone(s.files)}
		// Older agents can report the desired hash even on failure. Retry
		// at the normal long-poll interval to avoid a tight error loop.
		if ready && (s.hash != req.Applied || req.ApplyError != "") {
			resp.Configs = s.configs
			resp.Limits = slices.Clone(s.limits)
		}
		filesMissing := false
		for k, v := range s.files {
			if req.Files[k] != v {
				filesMissing = true
			}
		}
		send := req.Fresh || cmd != "" || (ready && (s.hash != req.Applied || filesMissing))
		n.mu.Unlock()
		if cmd != "" {
			resp.Commands = []string{cmd}
			if req.CommandReceipts {
				resp.CommandID = receipt
			} else if err := n.store.AckNodeCommand(ctx, node.ID, receipt); err != nil {
				return nodeproto.SyncResponse{}, err
			}
		}
		if send {
			return resp, nil
		}
		select {
		case <-ctx.Done():
			return resp, nil
		case <-wait.C:
			return resp, nil
		case <-s.wake:
		}
	}
}

// Command ставит команду в очередь узла и будит его sync.
func (n *Nodes) Command(ctx context.Context, id int64, cmd string) error {
	if err := n.store.QueueNodeCommand(ctx, id, cmd); err != nil {
		return err
	}
	n.mu.Lock()
	s := n.state(id)
	n.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *nodeState) sampleRates(deltas []agent.TrafficDelta, now time.Time) {
	seconds := now.Sub(s.rateSampleAt).Seconds()
	s.rates = nil
	if !s.rateSampleAt.IsZero() && seconds > 0 && seconds < 5*60 {
		s.rates = calculateNodeRates(deltas, seconds)
	}
	s.rateSampleAt = now
}

func calculateNodeRates(deltas []agent.TrafficDelta, seconds float64) map[string]UserRate {
	rates := map[string]UserRate{}
	for _, d := range deltas {
		rate := rates[d.Email]
		rate.UpBps += d.Up
		rate.DownBps += d.Down
		rates[d.Email] = rate
	}
	for email, total := range rates {
		rates[email] = UserRate{UpBps: int64(float64(total.UpBps) / seconds), DownBps: int64(float64(total.DownBps) / seconds)}
	}
	return rates
}

// Rates сохраняет скорость узла между его отчётами раз в MaxWait секунд.
func (n *Nodes) Rates() map[int64]UserRate {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := map[int64]UserRate{}
	now := n.now()
	for _, s := range n.states {
		if now.Sub(s.rateSampleAt) > (2*nodeproto.MaxWait+10)*time.Second {
			continue
		}
		for email, rate := range s.rates {
			id, ok := compile.UserIDFromEmail(email)
			if !ok {
				continue
			}
			total := out[id]
			total.UpBps += rate.UpBps
			total.DownBps += rate.DownBps
			out[id] = total
		}
	}
	return out
}

// Online — кто подключён к узлам, которые сейчас на связи.
func (n *Nodes) Online() map[string]agent.OnlineEntry {
	out, _ := MergeOnlineStatus(nil, n)
	return out
}

// MergeOnlineStatus takes entries and completeness from the same locked snapshot.
func MergeOnlineStatus(out map[string]agent.OnlineEntry, n *Nodes) (map[string]agent.OnlineEntry, bool) {
	if n == nil {
		return out, false
	}
	if out == nil {
		out = map[string]agent.OnlineEntry{}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	partial := false
	for _, s := range n.states {
		if n.now().Sub(s.seen) > nodeOffline {
			continue
		}
		partial = partial || s.onlinePartial
		for k, e := range s.online {
			cur := out[k]
			cur.Email = e.Email
			cur.Connections += e.Connections
			for _, ip := range e.IPs {
				if !slices.Contains(cur.IPs, ip) {
					cur.IPs = append(cur.IPs, ip)
				}
			}
			out[k] = cur
		}
	}
	return out, partial
}

// NodeStatus — узел для вкладки «Серверы».
type NodeStatus struct {
	store.Node
	Online        bool              `json:"online"`
	AgentVersion  string            `json:"agentVersion,omitempty"`
	Health        *agent.NodeHealth `json:"health,omitempty"`
	InSync        bool              `json:"inSync"`
	ApplyError    string            `json:"applyError,omitempty"`
	Users         int               `json:"users"` // сколько пользователей подключено
	OnlinePartial bool              `json:"onlinePartial,omitempty"`
}

func (n *Nodes) List(ctx context.Context) ([]NodeStatus, error) {
	list, err := n.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]NodeStatus, 0, len(list))
	for _, node := range list {
		ns := NodeStatus{Node: node}
		if s := n.states[node.ID]; s != nil && !s.seen.IsZero() {
			ns.Online = n.now().Sub(s.seen) <= nodeOffline
			ns.AgentVersion = s.version
			h := s.health
			if h.Cores == nil {
				h.Cores = []agent.CoreHealth{}
			}
			ns.Health = &h
			ns.InSync = ns.Online && s.ready && s.applied == s.hash && s.applyErr == ""
			ns.ApplyError = s.applyErr
			ns.Users = len(s.online)
			ns.OnlinePartial = ns.Online && s.onlinePartial
		}
		out = append(out, ns)
	}
	return out, nil
}

// RunWatch сообщает, когда узел пропал со связи.
func (n *Nodes) RunWatch(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		list, err := n.store.ListNodes(ctx)
		if err != nil {
			continue
		}
		for _, node := range list {
			n.mu.Lock()
			s := n.states[node.ID]
			lost := s != nil && !s.seen.IsZero() && !s.down && n.now().Sub(s.seen) > nodeOffline
			if lost {
				s.down = true
			}
			n.mu.Unlock()
			if lost {
				n.events.Add(ctx, EventNodeDown, "danger", 0, "", map[string]any{"node": node.Name})
			}
		}
	}
}

// joinData — то, что узнаёт агент при установке (зашито в команду).
type joinData struct {
	URL   string `json:"url"`   // https://host:port/<secret>
	Token string `json:"token"` // токен узла
	Pin   string `json:"pin"`   // SHA-256 сертификата панели (hex), если он самоподписанный
}

// JoinCode — строка для команды установки агента.
func JoinCode(url, token, pin string) string {
	b, _ := json.Marshal(joinData{URL: url, Token: token, Pin: pin})
	return base64.RawURLEncoding.EncodeToString(b)
}

// MergeOnline добавляет к m тех, кто подключён к узлам.
func MergeOnline(m map[string]agent.OnlineEntry, nodes *Nodes) map[string]agent.OnlineEntry {
	m, _ = MergeOnlineStatus(m, nodes)
	return m
}
