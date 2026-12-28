package service

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"panel/internal/panel/domain"
	"panel/internal/panel/store"
	"panel/internal/panel/validate"
)

const (
	domainKey       = "domain"
	domainStatusKey = "domain_status"
	renewBefore     = 30 * 24 * time.Hour

	EventCertIssued = "cert.issued"
	EventCertFailed = "cert.failed"
)

// DomainSettings stores the provider, DNS name and how its A record is kept.
type DomainSettings struct {
	Provider string `json:"provider,omitempty"`
	ZoneID   string `json:"zoneId,omitempty"`
	RecordID string `json:"recordId,omitempty"`
	Wildcard bool   `json:"wildcard,omitempty"`
	Proxied  bool   `json:"proxied,omitempty"`
	Adopt    bool   `json:"-"`
	Name     string `json:"name"`    // "myvpn" for myvpn.duckdns.org
	Token    string `json:"token"`   // never sent back to the UI
	IPMode   string `json:"ipMode"`  // "auto" (the address DuckDNS sees) or "custom"
	IP       string `json:"ip"`      // for "custom", e.g. a LAN address on a test VM
	Staging  bool   `json:"staging"` // Let's Encrypt staging: untrusted test certificates
}

func (d DomainSettings) Domain() string {
	if d.Provider == "cloudflare" {
		return d.Name
	}
	if d.Name == "" {
		return ""
	}
	return d.Name + ".duckdns.org"
}

// DomainStatus is what happened last.
type DomainStatus struct {
	Address     string    `json:"address,omitempty"`
	IPUpdatedAt time.Time `json:"ipUpdatedAt"`
	IPError     string    `json:"ipError"`
	LastAttempt time.Time `json:"lastAttempt"`
	LastError   string    `json:"lastError"`
	Progress    string    `json:"progress"` // while issuing: account, dns, propagation, validation, certificate
}

// Domains owns the domain settings and the certificate. The panel's TLS
// listener asks it for the certificate on every handshake, so a renewal
// takes effect without a restart.
type Domains struct {
	store  *store.Store
	events *Events
	dir    string // <data>/tls/acme
	// onCert is called after a new certificate is stored (to refresh the
	// inbounds that use it).
	onCert func(ctx context.Context, c *domain.Cert)
	log    *slog.Logger
	now    func() time.Time

	mu       sync.Mutex // one issuance at a time
	cert     atomic.Pointer[domainPair]
	progress atomic.Value // string
}

func NewDomains(st *store.Store, events *Events, dataDir string, log *slog.Logger) *Domains {
	d := &Domains{store: st, events: events, dir: filepath.Join(dataDir, "tls", "acme"), log: log, now: time.Now}
	d.progress.Store("")
	d.loadFromDisk()
	return d
}

// OnCert registers the hook run after each new certificate.
func (d *Domains) OnCert(fn func(ctx context.Context, c *domain.Cert)) { d.onCert = fn }

func (d *Domains) loadFromDisk() {
	if err := recoverDomainKey(d.dir); err != nil {
		d.log.Warn("recover domain key", "err", err)
	}
	certPEM, err1 := os.ReadFile(filepath.Join(d.dir, "cert.pem"))
	keyPEM, err2 := os.ReadFile(filepath.Join(d.dir, "key.pem"))
	if err1 != nil || err2 != nil {
		return
	}
	settings, err := d.Get(context.Background())
	if err != nil || settings.Name == "" {
		return
	}
	if c, err := domain.ParseCert(certPEM, keyPEM); err == nil && strings.EqualFold(c.Domain, settings.Domain()) {
		d.setCert(c)
	}
}

type domainPair struct {
	info *domain.Cert
	pair tls.Certificate
}

func (d *Domains) setCert(c *domain.Cert) {
	pair, err := tls.X509KeyPair(c.CertPEM, c.KeyPEM)
	if err != nil {
		d.log.Warn("domain certificate unusable", "err", err)
		return
	}
	d.cert.Store(&domainPair{info: c, pair: pair})
}

// Cert returns the current certificate, or nil.
func (d *Domains) Cert() *domain.Cert {
	if c := d.cert.Load(); c != nil {
		return c.info
	}
	return nil
}

func (d *Domains) activePair(sni string) *domainPair {
	c := d.cert.Load()
	if c == nil || sni == "" {
		return nil
	}
	now := d.now()
	leaf := c.pair.Leaf
	if leaf == nil || leaf.VerifyHostname(sni) != nil || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return nil
	}
	return c
}

// CertFor returns the certificate when it covers sni, for inbounds whose
// server name is the panel's domain.
func (d *Domains) CertFor(sni string) *domain.Cert {
	if c := d.activePair(sni); c != nil {
		return c.info
	}
	return nil
}

// GetCertificate picks the domain certificate when the client asked for the
// domain, and the fallback (self-signed) one otherwise, e.g. for an IP.
func (d *Domains) GetCertificate(fallback tls.Certificate) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if c := d.activePair(h.ServerName); c != nil {
			return &c.pair, nil
		}
		return &fallback, nil
	}
}

func (d *Domains) Get(ctx context.Context) (DomainSettings, error) {
	s := DomainSettings{Provider: "duckdns", IPMode: "auto"}
	_, err := d.store.GetSetting(ctx, domainKey, &s)
	return s, err
}

func (d *Domains) Status(ctx context.Context) DomainStatus {
	var st DomainStatus
	d.store.GetSetting(ctx, domainStatusKey, &st)
	st.Progress, _ = d.progress.Load().(string)
	return st
}

// Save stores the settings. An empty token keeps the saved one; changing the
// name or the IP updates the DNS record right away.
func (d *Domains) Save(ctx context.Context, adminID int64, in DomainSettings) (DomainSettings, error) {
	if !d.mu.TryLock() {
		return DomainSettings{}, store.ErrConflict
	}
	defer d.mu.Unlock()
	cur, err := d.Get(ctx)
	if err != nil {
		return cur, err
	}

	if in.Provider == "" {
		in.Provider = "duckdns"
	}
	in.Token = strings.TrimSpace(in.Token)
	if in.Token == "" && in.Provider == cur.Provider {
		in.Token = cur.Token
	}
	in.RecordID = ""
	switch in.Provider {
	case "cloudflare":
		in.Name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in.Name)), ".")
		in.ZoneID = strings.ToLower(strings.TrimSpace(in.ZoneID))
		if !domain.ValidName(in.Name) {
			return cur, validate.Fail("name", "Expected a full DNS name")
		}
		if len(in.ZoneID) != 32 {
			return cur, validate.Fail("zoneId", "Expected a 32-character zone ID")
		}
		if !in.cloudflare().Valid() {
			return cur, validate.Fail("token", "Invalid Cloudflare API token or zone ID")
		}
		if cur.Provider == in.Provider && cur.ZoneID == in.ZoneID && cur.Name == in.Name {
			in.RecordID = cur.RecordID
		}
	case "duckdns":
		name, ok := domain.DuckName(in.Name)
		if !ok {
			return cur, validate.Fail("name", "letters, digits and dashes, as on duckdns.org")
		}
		in.Name = name
		in.Token = strings.ToLower(in.Token)
		if !domain.ValidDuckToken(in.Token) {
			return cur, validate.Fail("token", "Invalid DuckDNS token")
		}
		in.ZoneID, in.Proxied, in.Wildcard = "", false, false
	default:
		return cur, validate.Fail("provider", "Unknown DNS provider")
	}
	switch in.IPMode {
	case "auto":
		in.IP = ""
	case "custom":
		if ip := net.ParseIP(strings.TrimSpace(in.IP)); ip == nil || ip.To4() == nil {
			return cur, validate.Fail("ip", "an IPv4 address")
		}
		in.IP = strings.TrimSpace(in.IP)
	default:
		return cur, validate.Fail("ipMode", "auto or custom")
	}
	var address string
	if cf := in.cloudflare(); cf != nil {
		in.RecordID, address, err = cf.Sync(ctx, in.Name, in.IP, in.RecordID, in.Proxied, in.Adopt)
		if err != nil {
			if errors.Is(err, domain.ErrExisting) {
				return cur, validate.Fail("adopt", err.Error())
			}
			return cur, validate.Fail("form", err.Error())
		}
		in.Adopt = false
	}
	if err := d.store.SetSetting(ctx, domainKey, in); err != nil {
		return cur, err
	}
	if cur.Domain() != in.Domain() {
		d.cert.Store(nil)
		d.store.SetSetting(ctx, domainStatusKey, DomainStatus{})
		if d.onCert != nil {
			d.onCert(ctx, nil)
		}
	}
	writeAudit(ctx, d.store, d.now(), adminID, "domain.update", "domain", 0, map[string]any{"name": in.Domain(), "ipMode": in.IPMode, "staging": in.Staging})
	if address != "" {
		st := d.Status(ctx)
		st.Address, st.IPUpdatedAt, st.IPError = address, d.now().UTC(), ""
		d.store.SetSetting(ctx, domainStatusKey, st)
	} else {
		d.updateIP(ctx, in)
	}
	return in, nil
}

// Delete forgets the domain and its certificate.
func (d *Domains) Delete(ctx context.Context, adminID int64) error {
	if !d.mu.TryLock() {
		return store.ErrConflict
	}
	defer d.mu.Unlock()
	if err := d.store.SetSetting(ctx, domainKey, DomainSettings{IPMode: "auto"}); err != nil {
		return err
	}
	d.store.SetSetting(ctx, domainStatusKey, DomainStatus{})
	os.Remove(filepath.Join(d.dir, "cert.pem"))
	os.Remove(filepath.Join(d.dir, "key.pem"))
	os.Remove(filepath.Join(d.dir, "key.pending"))
	d.cert.Store(nil)
	writeAudit(ctx, d.store, d.now(), adminID, "domain.delete", "domain", 0, nil)
	if d.onCert != nil {
		d.onCert(ctx, nil)
	}
	return nil
}

func (s DomainSettings) cloudflare() *domain.Cloudflare {
	if s.Provider != "cloudflare" {
		return nil
	}
	return &domain.Cloudflare{ZoneID: s.ZoneID, Token: s.Token}
}

func (d *Domains) updateIP(ctx context.Context, s DomainSettings) error {
	st := d.Status(ctx)
	var err error
	if cf := s.cloudflare(); cf != nil {
		var id, ip string
		id, ip, err = cf.Sync(ctx, s.Name, s.IP, s.RecordID, s.Proxied, false)
		if err == nil {
			st.Address = ip
			if id != s.RecordID {
				s.RecordID = id
				err = d.store.SetSetting(ctx, domainKey, s)
			}
		}
	} else {
		err = domain.DuckSetIP(ctx, s.Name, s.Token, s.IP)
	}
	if err != nil {
		st.IPError = err.Error()
	} else {
		st.IPError, st.IPUpdatedAt = "", d.now().UTC()
	}
	st.Progress = ""
	d.store.SetSetting(ctx, domainStatusKey, st)
	return err
}

var ErrNoDomain = errors.New("set up the domain first")

// PrepareIssue reserves the configured domain before the API accepts a job.
// The caller must run the returned task once.
func (d *Domains) PrepareIssue(ctx context.Context, adminID int64) (func(context.Context) error, error) {
	if !d.mu.TryLock() {
		return nil, store.ErrConflict
	}
	s, err := d.Get(ctx)
	if err == nil && (s.Name == "" || s.Token == "") {
		err = ErrNoDomain
	}
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.progress.Store("account")
	return func(parent context.Context) error {
		defer d.mu.Unlock()
		ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
		defer cancel()
		return d.issueLocked(ctx, adminID, s)
	}, nil
}

func (d *Domains) issueLocked(ctx context.Context, adminID int64, s DomainSettings) error {
	defer d.progress.Store("")
	st := d.Status(ctx)
	st.LastAttempt = d.now().UTC()
	d.store.SetSetting(ctx, domainStatusKey, st)
	c, err := domain.Issue(ctx, d.dir, s.Staging, s.Domain(), s.Token, s.cloudflare(), s.Wildcard, func(p string) { d.progress.Store(p) })
	if err == nil && (!strings.EqualFold(c.Domain, s.Domain()) || c.Wildcard != s.Wildcard) {
		err = errors.New("certificate does not match the requested domain")
	}
	if err == nil {
		err = saveDomainPair(d.dir, c)
	}
	if err != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		st.LastError, st.Progress = err.Error(), ""
		d.store.SetSetting(ctx, domainStatusKey, st)
		d.events.Add(ctx, EventCertFailed, "warning", 0, "", map[string]any{"domain": s.Domain(), "error": err.Error()})
		return err
	}
	d.setCert(c)
	st.LastError, st.Progress = "", ""
	d.store.SetSetting(ctx, domainStatusKey, st)
	if adminID != 0 {
		writeAudit(ctx, d.store, d.now(), adminID, "cert.issue", "domain", 0, map[string]any{"domain": c.Domain, "staging": s.Staging})
	}
	d.events.Add(ctx, EventCertIssued, "info", 0, "", map[string]any{"domain": c.Domain, "until": c.NotAfter.Format(time.DateOnly)})
	if d.onCert != nil {
		d.onCert(ctx, c)
	}
	return nil
}

func (s DomainSettings) ipInterval() time.Duration {
	if s.Provider == "cloudflare" && s.IPMode == "auto" {
		return 5 * time.Minute
	}
	return 12 * time.Hour
}

func (d *Domains) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	var lastCheck time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		lastCheck = d.maintain(ctx, lastCheck)
	}
}

func (d *Domains) maintain(ctx context.Context, lastCheck time.Time) time.Time {
	if !d.mu.TryLock() {
		return lastCheck
	}
	defer d.mu.Unlock()
	s, err := d.Get(ctx)
	if err != nil || s.Name == "" || s.Token == "" {
		return time.Time{}
	}
	now := d.now()
	if !lastCheck.IsZero() && now.Sub(lastCheck) < s.ipInterval() {
		return lastCheck
	}
	if err := d.updateIP(ctx, s); err != nil {
		d.log.Warn("DNS update", "err", err)
	}
	c := d.Cert()
	last := d.Status(ctx).LastAttempt
	// Never start without a manual attempt, or hammer ACME when DDNS polls frequently.
	if (c == nil && last.IsZero()) || (c != nil && c.NotAfter.Sub(now) > renewBefore) || (!last.IsZero() && now.Sub(last) < 12*time.Hour) {
		return now
	}
	ictx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := d.issueLocked(ictx, 0, s); err != nil {
		d.log.Warn("certificate renewal", "err", err)
	}
	return now
}

// Keep the old key until the new certificate is in place. If interrupted
// between renames, the certificate identifies which key belongs to it.
func saveDomainPair(dir string, c *domain.Cert) error {
	if err := recoverDomainKey(dir); err != nil {
		return err
	}
	pending := filepath.Join(dir, "key.pending")
	if err := writeFileAtomic(pending, c.KeyPEM, 0600); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "cert.pem"), c.CertPEM, 0600); err != nil {
		return errors.Join(err, os.Remove(pending))
	}
	return os.Rename(pending, filepath.Join(dir, "key.pem"))
}

func recoverDomainKey(dir string) error {
	pending := filepath.Join(dir, "key.pending")
	key, err := os.ReadFile(pending)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	cert, err := os.ReadFile(filepath.Join(dir, "cert.pem"))
	if errors.Is(err, os.ErrNotExist) {
		return os.Remove(pending)
	}
	if err != nil {
		return err
	}
	if _, err := tls.X509KeyPair(cert, key); err != nil {
		return os.Remove(pending)
	}
	return os.Rename(pending, filepath.Join(dir, "key.pem"))
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, path)
}
