package service

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"panel/internal/panel/domain"
	"panel/internal/panel/store"
	"panel/internal/panel/subscription"
	"panel/internal/panel/tlsutil"
)

func TestSplitLifecycle(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "split.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewInbounds(db, nil, 1234)
	s.portFree = func(string, int) error { return nil }
	const host = "cdn.example.org"
	input := InboundInput{Protocol: "vless", Transport: "xhttp", Remark: "split", Target: "www.microsoft.com", Port: 443, Address: "192.0.2.1", SplitHost: host, Enabled: true}
	var active *domain.Cert
	s.UseDomainCerts(func(sni string) *domain.Cert {
		if sni == host {
			return active
		}
		return nil
	}, func() string { return "" })
	if _, err = s.Create(ctx, 0, input); err == nil {
		t.Fatal("missing certificate accepted")
	}
	issue := func() {
		cert, key, _, err := tlsutil.SelfSignedFor(host)
		if err != nil {
			t.Fatal(err)
		}
		active, err = domain.ParseCert([]byte(cert), []byte(key))
		if err != nil {
			t.Fatal(err)
		}
	}
	issue()
	for _, change := range []func(*InboundInput){
		func(i *InboundInput) { i.Address = host },
		func(i *InboundInput) { i.Address = "" },
		func(i *InboundInput) { i.ServerName = host },
		func(i *InboundInput) { i.Protocol = "trojan" },
		func(i *InboundInput) { i.Transport = "tcp" },
		func(i *InboundInput) { i.XHTTPMode = "stream-one" },
		func(i *InboundInput) { i.XHTTPMode = "stream-up" },
	} {
		bad := input
		change(&bad)
		if _, err = s.Create(ctx, 0, bad); err == nil {
			t.Fatal("accepted incompatible settings")
		}
	}
	ib, err := s.Create(ctx, 0, input)
	if err != nil {
		t.Fatal(err)
	}
	audit, err := json.Marshal(redacted(ib.Settings))
	if err != nil || strings.Contains(string(audit), "PRIVATE KEY") || strings.Contains(string(audit), ib.Settings.Reality.PrivateKey) {
		t.Fatal("secret in audit")
	}
	if _, err = s.Create(ctx, 0, InboundInput{Protocol: "vless-sb", Transport: "tcp", Port: 443, Target: host, Remark: "duplicate", Enabled: true}); err == nil {
		t.Fatal("conflicting upload SNI")
	}
	check := func(split bool) {
		t.Helper()
		if err = s.RefreshDomainCerts(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := s.Get(ctx, ib.ID)
		if err != nil {
			t.Fatal(err)
		}
		tls := got.Settings.SplitHTTP
		if tls == nil || tls.DomainCert != split || got.Settings.Reality.PrivateKey != ib.Settings.Reality.PrivateKey {
			t.Fatal("rotation changed Reality or lost upload name")
		}
		if split && tls.KeyPEM != string(active.KeyPEM) || !split && tls.KeyPEM != "" {
			t.Fatal("stale TLS key")
		}
		user := store.User{ID: 1, Name: "test", UUID: "11111111-2222-4333-8444-555555555555", Enabled: true}
		link := subscription.VLESSLink(got, user, "unused")
		if strings.Contains(link, "downloadSettings") != split {
			t.Fatal("unexpected subscription mode")
		}
		mh, err := subscription.MihomoConfig([]store.Inbound{got}, user, "unused", "")
		if err != nil || !strings.Contains(string(mh), input.Address) || strings.Contains(string(mh), host) {
			t.Fatal("invalid direct profile", err)
		}
	}
	issue()
	check(true)
	active = nil
	check(false)
	issue()
	check(true)
	input.SplitHost = ""
	normal, err := s.Update(ctx, 0, ib.ID, input)
	if err != nil || normal.Settings.SplitHTTP != nil || normal.Settings.Reality.PrivateKey != ib.Settings.Reality.PrivateKey {
		t.Fatal("disable split", err)
	}
}
