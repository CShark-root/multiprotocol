package subscription_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"panel/internal/agent/singbox"
	"panel/internal/agent/xray"
	"panel/internal/panel/compile"
	"panel/internal/panel/store"
	"panel/internal/panel/subscription"
	"panel/internal/panel/tlsutil"
)

// Verify the same origin connection survives unrelated access changes.
// A new successful request alone would miss transparent client reconnects.
func TestCoreContinuity(t *testing.T) {
	sb, xr := os.Getenv("TEST_SINGBOX"), os.Getenv("TEST_XRAY")
	if sb == "" || xr == "" {
		t.Skip("requires sing-box and Xray")
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, r.RemoteAddr) }))
	defer origin.Close()
	port := func(t *testing.T) int {
		t.Helper()
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	tls := &store.TLSSettings{SNI: "test.example"}
	var err error
	tls.CertPEM, tls.KeyPEM, tls.PinSHA256, err = tlsutil.SelfSignedFor(tls.SNI)
	if err != nil {
		t.Fatal(err)
	}
	for _, protocol := range []string{"anytls", "vmess"} {
		t.Run(protocol, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			ib := store.Inbound{ID: 1, Remark: "test", Protocol: protocol, LocalOnly: true, Enabled: true, Port: port(t), Settings: store.InboundSettings{TLS: tls}}
			u := store.User{ID: 1, Enabled: true, UUID: "00000000-0000-4000-8000-000000000001"}
			other := store.User{ID: 2, Enabled: true, UUID: "00000000-0000-4000-8000-000000000002", GroupIDs: []int64{1}, AllowedInboundIDs: []int64{2}}
			rt := compile.Routing{Final: "direct"}
			api := fmt.Sprintf("127.0.0.1:%d", port(t))
			var apply func(context.Context, []byte) error
			if protocol == "vmess" {
				a := xray.New(xr, dir, dir, api, slog.Default())
				defer a.Stop()
				apply = a.Apply
			} else {
				a := singbox.New(sb, dir, slog.Default())
				defer a.Stop()
				apply = a.Apply
			}
			set := func(users ...store.User) {
				t.Helper()
				var cfg []byte
				var e error
				if protocol == "vmess" {
					cfg, e = compile.Xray([]store.Inbound{ib}, users, api, rt)
					if e != nil {
						t.Fatal(e)
					}
					var local map[string]any
					if e = json.Unmarshal(cfg, &local); e != nil {
						t.Fatal(e)
					}
					_, p, _ := net.SplitHostPort(origin.Listener.Addr().String())
					allow := []any{map[string]any{"action": "allow", "network": "tcp", "ip": []string{"127.0.0.1"}, "port": p}}
					local["outbounds"].([]any)[0].(map[string]any)["settings"] = map[string]any{"finalRules": allow, "firewall": allow}
					cfg, e = json.Marshal(local)
				} else {
					cfg, e = compile.SingBox([]store.Inbound{ib}, users, rt)
				}
				if e != nil {
					t.Fatal(e)
				}
				if e = apply(ctx, cfg); e != nil {
					t.Fatal(e)
				}
			}
			set(u)
			profile, err := subscription.SingBoxConfig([]store.Inbound{ib}, u, "127.0.0.1", "")
			if err != nil {
				t.Fatal(err)
			}
			var client struct{ Outbounds []map[string]any }
			if err = json.Unmarshal(profile, &client); err != nil {
				t.Fatal(err)
			}
			var outbound map[string]any
			for _, o := range client.Outbounds {
				if o["type"] == protocol {
					outbound = o
				}
			}
			if outbound == nil {
				t.Fatal("missing client profile")
			}
			p := port(t)
			cfg, err := json.Marshal(map[string]any{"inbounds": []any{map[string]any{"type": "mixed", "listen": "127.0.0.1", "listen_port": p}}, "outbounds": []any{outbound}})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "client.json")
			if err = os.WriteFile(path, cfg, 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, sb, "run", "-c", path)
			cmd.Dir = dir
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { cmd.Process.Kill(); cmd.Wait() }()
			addr := fmt.Sprintf("127.0.0.1:%d", p)
			waitLocalClient(t, addr)
			proxy, _ := url.Parse("socks5://" + addr)
			hc := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
			defer hc.CloseIdleConnections()
			read := func() string {
				t.Helper()
				res, e := hc.Get(origin.URL)
				if e != nil {
					t.Fatal(e)
				}
				defer res.Body.Close()
				data, e := io.ReadAll(res.Body)
				if e != nil || len(data) == 0 {
					t.Fatal("empty echo", e)
				}
				return string(data)
			}
			first := read()
			if read() != first {
				t.Fatal("control connection not reused")
			}
			check := func(step string) {
				t.Helper()
				if read() != first {
					t.Fatalf("connection replaced after %s", step)
				}
			}
			u.Name = "renamed"
			u.Note = "updated"
			set(u)
			check("rename")
			set(u, other)
			check("adding an unrelated user")
			other.SpeedLimitMbps = 5
			set(u, other)
			check("limiting an unrelated user")
			set(u)
			check("removing an unrelated user")
			if protocol == "vmess" && os.Getenv("XRAY_LIVE_BIN") == xr {
				other.SpeedLimitMbps = 0
				other.GroupIDs, other.AllowedInboundIDs = nil, nil
				set(u, other)
				check("adding an authorized VMess user")
			}
		})
	}
}
