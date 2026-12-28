package service

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"panel/internal/panel/store"
)

type testAuthority func(*http.Request) (*http.Response, error)

func (fn testAuthority) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

// Exercise the real ACME client, DNS publication, certificate storage and
// renewal with only the external HTTP services replaced.
func TestCloudflareLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		ctx := t.Context()
		db, err := store.Open(ctx, filepath.Join(dir, "db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		admin, err := db.CreateFirstAdmin(ctx, "testadmin", "unused", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		d := NewDomains(db, NewEvents(db), dir, slog.Default())
		const name = "vpn.example.org"
		const ca = "https://test.invalid"
		settings := DomainSettings{Provider: "cloudflare", Name: name, Token: "Mixed-Case_FakeToken123456789", ZoneID: strings.Repeat("a", 32), IPMode: "custom", IP: "192.0.2.1", Wildcard: true, Staging: true}
		id := strings.Repeat("b", 32)
		txt := map[string]string{"foreign": "unrelated"}
		accepted := map[string]bool{}
		issued := 0
		var cert string
		fail := false
		var record []map[string]any
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		old := http.DefaultTransport
		defer func() { http.DefaultTransport = old }()
		http.DefaultTransport = testAuthority(func(r *http.Request) (*http.Response, error) {
			h := make(http.Header)
			status := 200
			var body any
			path := r.URL.Path
			if r.URL.Host != "api.cloudflare.com" && r.Header.Get("Authorization") != "" {
				t.Fatal("token left Cloudflare")
			}
			switch r.URL.Host {
			case "api.cloudflare.com":
				if r.Header.Get("Authorization") != "Bearer "+settings.Token {
					t.Fatal("incorrect token")
				}
				path = strings.TrimPrefix(path, "/client/v4/zones/"+settings.ZoneID)
				var result any
				switch {
				case path == "":
					result = map[string]string{"name": "example.org"}
				case r.Method == "GET":
					if record == nil {
						record = []map[string]any{}
					}
					result = record
				case r.Method == "DELETE":
					rid := strings.TrimPrefix(path, "/dns_records/")
					if txt[rid] == "" || rid == "foreign" {
						t.Fatal("deleted unrelated TXT")
					}
					delete(txt, rid)
					result = map[string]string{"id": rid}
				default:
					var data map[string]any
					if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
						t.Fatal(err)
					}
					switch data["type"] {
					case "A":
						data["id"] = id
						record = []map[string]any{data}
					case "TXT":
						if data["name"] != "_acme-challenge."+name {
							t.Fatal(data)
						}
						rid := fmt.Sprintf("%032x", len(txt))
						data["id"] = rid
						txt[rid] = data["content"].(string)
					default:
						t.Fatal("unexpected DNS change")
					}
					result = data
				}
				body = map[string]any{"success": true, "result": result}
			case "dns.google", "cloudflare-dns.com":
				if len(txt) != 3 || r.URL.Query().Get("name") != "_acme-challenge."+name {
					t.Fatal("partial TXT publication")
				}
				var answers []map[string]any
				for _, value := range txt {
					answers = append(answers, map[string]any{"type": 16, "data": fmt.Sprintf("%q", value)})
				}
				body = map[string]any{"Answer": answers}
			case "acme-staging-v02.api.letsencrypt.org", "test.invalid":
				h.Set("Replay-Nonce", fmt.Sprint(time.Now().UnixNano()))
				h.Set("Location", ca+"/order")
				switch path {
				case "/directory":
					body = map[string]string{"newNonce": ca + "/nonce", "newAccount": ca + "/account", "newOrder": ca + "/new"}
				case "/nonce":
					body = struct{}{}
				case "/account":
					status = 201
					h.Set("Location", ca+"/account/1")
					body = map[string]string{"status": "valid"}
				case "/new":
					clear(accepted)
					status = 201
					body = map[string]any{"status": "pending", "authorizations": []string{ca + "/auth/1", ca + "/auth/2"}, "finalize": ca + "/finalize"}
				case "/auth/1", "/auth/2":
					n := path[len(path)-1:]
					state := "pending"
					if accepted[n] {
						state = "valid"
					}
					body = map[string]any{"status": state, "identifier": map[string]string{"type": "dns", "value": name}, "wildcard": n == "2", "challenges": []any{map[string]string{"type": "dns-01", "url": ca + "/verify/" + n, "token": "test_token_" + n}}}
				case "/verify/1", "/verify/2":
					if fail {
						status = 400
						body = map[string]string{"detail": "rejected"}
						break
					}
					accepted[path[len(path)-1:]] = true
					body = map[string]string{"status": "valid", "type": "dns-01"}
				case "/order":
					if len(accepted) != 2 {
						t.Fatal("missing validation")
					}
					body = map[string]string{"status": "ready", "finalize": ca + "/finalize"}
				case "/finalize":
					var jws struct{ Payload string }
					var request struct{ CSR string }
					if err := json.NewDecoder(r.Body).Decode(&jws); err != nil {
						t.Fatal(err)
					}
					raw, err := base64.RawURLEncoding.DecodeString(jws.Payload)
					if err != nil || json.Unmarshal(raw, &request) != nil {
						t.Fatal("invalid payload")
					}
					der, err := base64.RawURLEncoding.DecodeString(request.CSR)
					if err != nil {
						t.Fatal(err)
					}
					csr, err := x509.ParseCertificateRequest(der)
					if err != nil || csr.CheckSignature() != nil || strings.Join(csr.DNSNames, ",") != name+",*."+name {
						t.Fatal("wrong CSR")
					}
					issued++
					leaf := &x509.Certificate{SerialNumber: big.NewInt(int64(issued)), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour), DNSNames: []string{"*." + name, name}}
					signed, err := x509.CreateCertificate(rand.Reader, leaf, leaf, csr.PublicKey, key)
					if err != nil {
						t.Fatal(err)
					}
					cert = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: signed}))
					body = map[string]string{"status": "valid", "certificate": ca + "/cert"}
				case "/cert":
					body = cert
				default:
					t.Fatal(path)
				}
			default:
				t.Fatal("unexpected host", r.URL.Host)
			}
			b, _ := json.Marshal(body)
			if path == "/cert" {
				b = []byte(cert)
			}
			return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
		})
		if _, err := d.Save(ctx, admin.ID, settings); err != nil {
			t.Fatal(err)
		}
		last := d.maintain(ctx, time.Time{})
		auto := settings
		auto.IPMode = "auto"
		if auto.ipInterval() != 5*time.Minute || settings.ipInterval() != 12*time.Hour {
			t.Fatal("DNS refresh intervals")
		}
		time.Sleep(time.Minute)
		if !d.maintain(ctx, last).Equal(last) {
			t.Fatal("early DNS poll")
		}
		if issued != 0 {
			t.Fatal("issued without consent")
		}
		task, err := d.PrepareIssue(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = d.PrepareIssue(ctx, 1); !errors.Is(err, store.ErrConflict) {
			t.Fatal("overlapping issue")
		}
		if err = task(ctx); err != nil {
			t.Fatal(err)
		}
		d = NewDomains(db, NewEvents(db), dir, slog.Default())
		c := d.CertFor(name)
		if c == nil || !c.Wildcard || d.CertFor("one."+name) != c || d.CertFor("two.one."+name) != nil || len(txt) != 1 {
			t.Fatal("certificate coverage or cleanup")
		}
		if domainCert(d.CertFor, name, 1) != nil || domainCert(d.CertFor, "one."+name, 0) != c {
			t.Fatal("wildcard scope")
		}
		fail = true
		task, err = d.PrepareIssue(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err = task(ctx); err == nil || d.CertFor(name) != c || len(txt) != 1 {
			t.Fatal("failed order replaced certificate or leaked TXT")
		}
		fail = false
		before := d.Status(ctx).LastAttempt
		time.Sleep(time.Hour)
		d.maintain(ctx, time.Time{})
		if !d.Status(ctx).LastAttempt.Equal(before) {
			t.Fatal("ACME retried early")
		}
		time.Sleep(61 * 24 * time.Hour)
		d.maintain(ctx, time.Time{})
		if issued != 2 || d.CertFor(name) == c || d.CertFor(name) == nil || len(txt) != 1 || txt["foreign"] != "unrelated" {
			t.Fatal("renewal failed", issued, d.Status(ctx))
		}
	})
}
