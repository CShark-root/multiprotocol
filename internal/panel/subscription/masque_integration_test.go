package subscription_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"panel/internal/panel/compile"
	"panel/internal/panel/store"
	"panel/internal/panel/subscription"
	"panel/internal/panel/tlsutil"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMasqueLoopback(t *testing.T) {
	xr := os.Getenv("TEST_XRAY")
	if xr == "" {
		t.Skip("set TEST_XRAY")
	}
	for _, protocol := range []string{"masque-h2", "masque"} {
		t.Run(protocol, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			dir := t.TempDir()
			free := func() int {
				l, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer l.Close()
				return l.Addr().(*net.TCPAddr).Port
			}
			start := func(name string, cfg map[string]any) {
				p := filepath.Join(dir, name+".json")
				b, err := json.Marshal(cfg)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(p, b, 0600); err != nil {
					t.Fatal(err)
				}
				cmd := exec.CommandContext(ctx, xr, "run", "-c", p)
				cmd.Dir = dir
				logfile, err := os.Create(p + ".log")
				if err != nil {
					t.Fatal(err)
				}
				cmd.Stdout, cmd.Stderr = logfile, logfile
				if err = cmd.Start(); err != nil {
					logfile.Close()
					t.Fatal(err)
				}
				t.Cleanup(func() {
					cmd.Process.Kill()
					cmd.Wait()
					logfile.Close()
					if t.Failed() {
						out, _ := os.ReadFile(p + ".log")
						t.Log(string(out))
					}
				})
				time.Sleep(500 * time.Millisecond)
			}
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "masque-ok") }))
			defer origin.Close()
			cert, key, pin, err := tlsutil.SelfSignedFor("example.com")
			if err != nil {
				t.Fatal(err)
			}
			ib := store.Inbound{ID: 33, Protocol: protocol, Enabled: true, LocalOnly: true, Port: free(), Settings: store.InboundSettings{TLS: &store.TLSSettings{CertPEM: cert, KeyPEM: key, SNI: "example.com", PinSHA256: pin}}}
			u := store.User{ID: 11, UUID: "12345678-4321-4123-a123-123456789012"}
			b, err := compile.Xray([]store.Inbound{ib}, []store.User{u}, fmt.Sprintf("127.0.0.1:%d", free()), compile.Routing{Final: "direct"})
			if err != nil {
				t.Fatal(err)
			}
			var server, client map[string]any
			if err = json.Unmarshal(b, &server); err != nil {
				t.Fatal(err)
			}
			_, port, _ := net.SplitHostPort(origin.Listener.Addr().String())
			rule := []any{map[string]any{"action": "allow", "ip": []string{"127.0.0.1"}, "network": "tcp", "port": port}}
			server["outbounds"].([]any)[0].(map[string]any)["settings"] = map[string]any{"redirect": origin.Listener.Addr().String(), "firewall": rule, "finalRules": rule}
			start("server", server)
			b, err = subscription.MasqueConfig(ib, u, "127.0.0.1")
			if err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(b, &client); err != nil {
				t.Fatal(err)
			}
			p := free()
			client["inbounds"].([]any)[0].(map[string]any)["port"] = p
			start("client", client)
			waitLocalClient(t, "127.0.0.1:"+strconv.Itoa(p))
			proxy, _ := url.Parse("socks5://127.0.0.1:" + strconv.Itoa(p))
			hc := http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
			resp, err := hc.Get("http://192.0.2.1:" + port + "/")
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			if err != nil || string(data) != "masque-ok" {
				t.Fatal("failed", err, resp.Status)
			}
			// A mismatched certificate pin or a revoked credential must not work.
			for _, bad := range []string{"auth", "pin"} {
				var invalid map[string]any
				if err := json.Unmarshal(b, &invalid); err != nil {
					t.Fatal(err)
				}
				stream := invalid["outbounds"].([]any)[0].(map[string]any)["streamSettings"].(map[string]any)
				if bad == "auth" {
					stream["masqueSettings"].(map[string]any)["headers"] = map[string]string{"Authorization": "Basic dTExOndyb25n"}
				} else {
					stream["tlsSettings"].(map[string]any)["pinnedPeerCertSha256"] = strings.Repeat("00", 32)
				}
				p = free()
				invalid["inbounds"].([]any)[0].(map[string]any)["port"] = p
				start("wrong-"+bad, invalid)
				waitLocalClient(t, "127.0.0.1:"+strconv.Itoa(p))
				proxy, _ = url.Parse("socks5://127.0.0.1:" + strconv.Itoa(p))
				hc.Timeout = 2 * time.Second
				hc.Transport = &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
				if res, e := hc.Get("http://192.0.2.1:" + port + "/"); e == nil {
					res.Body.Close()
					t.Fatalf("invalid %s accepted", bad)
				}
			}
		})
	}
}
