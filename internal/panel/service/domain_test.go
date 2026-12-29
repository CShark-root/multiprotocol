package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"panel/internal/panel/domain"
	"panel/internal/panel/store"
	"panel/internal/panel/subscription"
	"panel/internal/panel/tlsutil"
)

func TestDomainKeyRecoveryAndTLS(t *testing.T) {
	dir := t.TempDir()
	const host = "vpn.duckdns.org"
	create := func(name string) *domain.Cert {
		t.Helper()
		pem, key, _, err := tlsutil.SelfSignedFor(name)
		if err != nil {
			t.Fatal(err)
		}
		c, err := domain.ParseCert([]byte(pem), []byte(key))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	old, next := create(host), create(host)
	if err := saveDomainPair(dir, old); err != nil {
		t.Fatal(err)
	}
	// Block the final rename after the pending key has been staged.
	block := filepath.Join(dir, "cert.pem")
	if err := os.Rename(block, block+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	if err := saveDomainPair(dir, next); err == nil {
		t.Fatal("expected blocked certificate write")
	}
	if _, err := os.Stat(filepath.Join(dir, "key.pending")); !os.IsNotExist(err) {
		t.Fatal("pending key not cleaned up")
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(block+".saved", block); err != nil {
		t.Fatal(err)
	}
	if _, err := tls.LoadX509KeyPair(block, filepath.Join(dir, "key.pem")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "key.pending"), next.KeyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), next.CertPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := recoverDomainKey(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := tls.LoadX509KeyPair(filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")); err != nil {
		t.Fatal(err)
	}
	fallback := create("fallback.example.org")
	pair, err := tls.X509KeyPair(fallback.CertPEM, fallback.KeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	d := &Domains{log: slog.Default(), now: time.Now}
	d.setCert(old)
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{GetCertificate: d.GetCertificate(pair)}
	srv.StartTLS()
	defer srv.Close()
	check := func(want *domain.Cert) {
		t.Helper()
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM(want.CertPEM)
		conn, err := tls.Dial("tcp", srv.Listener.Addr().String(), &tls.Config{RootCAs: roots, ServerName: want.Domain})
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}
	check(old)
	d.setCert(next)
	check(next)
	check(fallback)
}

func TestDomainCertificateSelection(t *testing.T) {
	const name = "vpn.duckdns.org"
	pem, key, _, err := tlsutil.SelfSignedFor(name)
	if err != nil {
		t.Fatal(err)
	}
	other, otherKey, _, err := tlsutil.SelfSignedFor("other.duckdns.org")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := domain.ParseCert([]byte(pem), []byte(otherKey)); err == nil {
		t.Fatal("mismatched key accepted")
	}
	fallback, err := tls.X509KeyPair([]byte(other), []byte(otherKey))
	if err != nil {
		t.Fatal(err)
	}
	c, err := domain.ParseCert([]byte(pem), []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	d := &Domains{log: slog.Default()}
	d.setCert(c)
	choose := d.GetCertificate(fallback)
	leaf := d.cert.Load().pair.Leaf
	for _, tc := range []struct {
		name  string
		now   time.Time
		match bool
	}{
		{name, leaf.NotBefore.Add(-time.Second), false},
		{strings.ToUpper(name), leaf.NotBefore, true},
		{name, leaf.NotAfter.Add(-time.Second), true},
		{name, leaf.NotAfter, false},
		{"other.duckdns.org", leaf.NotBefore, false},
		{"", leaf.NotBefore, false},
	} {
		d.now = func() time.Time { return tc.now }
		got, err := choose(&tls.ClientHelloInfo{ServerName: tc.name})
		if err != nil || got == nil || got.Leaf.Equal(leaf) != tc.match || (d.CertFor(tc.name) != nil) != tc.match {
			t.Fatalf("wrong selection for %q at %v", tc.name, tc.now)
		}
	}
}

func TestDomainCertForInbounds(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	certPEM, keyPEM, _, _ := tlsutil.SelfSignedFor("myvpn.duckdns.org")
	cert, err := domain.ParseCert([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		t.Fatal(err)
	}
	var current *domain.Cert
	svc := NewInbounds(st, nil, 1)
	svc.portFree = func(string, int) error { return nil }
	svc.UseDomainCerts(func(sni string) *domain.Cert {
		if current != nil && sni == current.Domain {
			return current
		}
		return nil
	}, func() string { return "" })

	// Created before the certificate exists: self-signed, pinned.
	ib, err := svc.Create(ctx, 0, InboundInput{Remark: "hy", Protocol: "hysteria2", Port: 8443, ServerName: "myvpn.duckdns.org", Masquerade: "https://www.bing.com", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if ib.Settings.Hysteria.DomainCert || ib.Settings.Hysteria.PinSHA256 == "" {
		t.Fatalf("before the certificate: %+v", ib.Settings.Hysteria.DomainCert)
	}
	other, _ := svc.Create(ctx, 0, InboundInput{Remark: "any", Protocol: "anytls", Port: 9443, ServerName: "www.bing.com", Enabled: true})

	// The certificate arrives: the matching inbound switches, the other stays.
	current = cert
	if err := svc.RefreshDomainCerts(ctx); err != nil {
		t.Fatal(err)
	}
	ib, _ = st.GetInbound(ctx, ib.ID)
	h := ib.Settings.Hysteria
	if !h.DomainCert || h.CertPEM != certPEM || h.PinSHA256 != "" {
		t.Fatal("hysteria inbound did not switch to the domain certificate")
	}
	u := store.User{ID: 1, UUID: "11111111-1111-4111-8111-111111111111"}
	if link := subscription.Hysteria2Link(ib, u, "myvpn.duckdns.org"); strings.Contains(link, "insecure") || strings.Contains(link, "pinSHA256") {
		t.Fatalf("a trusted certificate needs no insecure/pin: %s", link)
	}
	if o, _ := st.GetInbound(ctx, other.ID); o.Settings.TLS.DomainCert {
		t.Fatal("an inbound with another SNI must keep its own certificate")
	}

	// The domain is removed: back to a self-signed certificate.
	current = nil
	svc.RefreshDomainCerts(ctx)
	ib, _ = st.GetInbound(ctx, ib.ID)
	if ib.Settings.Hysteria.DomainCert || ib.Settings.Hysteria.CertPEM == certPEM || ib.Settings.Hysteria.PinSHA256 == "" {
		t.Fatal("did not fall back to a self-signed certificate")
	}
}

func TestDomainSettingsValidation(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(ctx, filepath.Join(t.TempDir(), "p.db"))
	defer st.Close()
	d := NewDomains(st, NewEvents(st), t.TempDir(), nil)
	for _, in := range []DomainSettings{
		{Name: "bad name", Token: "11111111-1111-1111-1111-111111111111", IPMode: "auto"},
		{Name: "myvpn", Token: "not-a-token", IPMode: "auto"},
		{Name: "myvpn", Token: "11111111-1111-1111-1111-111111111111", IPMode: "custom", IP: "nope"},
	} {
		if _, err := d.Save(ctx, 0, in); err == nil {
			t.Errorf("accepted %+v", in)
		}
	}
	if n, ok := domain.DuckName(" MyVPN.duckdns.org "); !ok || n != "myvpn" {
		t.Errorf("DuckName: %q %v", n, ok)
	}
}
