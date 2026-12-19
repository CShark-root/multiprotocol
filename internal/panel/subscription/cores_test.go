package subscription_test

import (
	"context"
	"encoding/json"
	"encoding/pem"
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

	"panel/internal/agent/hysteria"
	"panel/internal/panel/compile"
	"panel/internal/panel/routing"
	"panel/internal/panel/service"
	"panel/internal/panel/store"
	"panel/internal/panel/subscription"
)

func waitLocalClient(t *testing.T, addr string) {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			c.Close()
			return
		}
		if time.Now().After(until) {
			t.Fatalf("client did not start: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Optional integration test. Only disposable credentials and loopback listeners.
func TestCoreProfiles(t *testing.T) {
	sb, xr, hy, mh := os.Getenv("TEST_SINGBOX"), os.Getenv("TEST_XRAY"), os.Getenv("TEST_HY"), os.Getenv("TEST_MH")
	if sb == "" || xr == "" || hy == "" || mh == "" {
		t.Skip("set TEST_SINGBOX, TEST_XRAY, TEST_HY and TEST_MH to official binaries")
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	db, err := store.Open(ctx, filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := service.NewInbounds(db, func() {}, 0)
	ibs, err := svc.CreateTestKit(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	extra, err := svc.Create(ctx, 0, service.InboundInput{Remark: "Trojan gRPC", Protocol: "trojan", Transport: "grpc", Port: svc.SuggestPort(ctx, "tcp"), Target: "www.microsoft.com", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ibs = append(ibs, extra)
	for _, ib := range ibs {
		if ib.Settings.ShadowTLS != nil {
			ib.Settings.ShadowTLS.Handshake = "example.com:443"
		}
	}
	u, err := db.GetUserByName(ctx, service.TestKitUser)
	if err != nil {
		t.Fatal(err)
	}
	users := []store.User{u}
	write := func(name string, b []byte, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name+".json")
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	check := func(bin string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", filepath.Base(bin), err, out)
		}
	}
	rt := compile.DefaultRouting()
	b, err := subscription.SingBoxConfig(ibs, u, "127.0.0.1", "")
	check(sb, "check", "-c", write("client", b, err))
	for _, mode := range []string{routing.ClientBlockedOnly, routing.ClientRuDirect} {
		payload, err := subscription.SingBoxConfig(ibs, u, "vpn.example.org", mode)
		check(sb, "check", "-c", write("split-"+mode, payload, err))
	}
	var profile struct{ Outbounds []map[string]any }
	if err := json.Unmarshal(b, &profile); err != nil {
		t.Fatal(err)
	}
	b, err = subscription.MihomoConfig(ibs, u, "127.0.0.1", "")
	p := write("mihomo", b, err)
	var meta struct{ Proxies []map[string]any }
	if err = json.Unmarshal(b, &meta); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(xr), "geoip.dat"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "geoip.dat"), data, 0600); err != nil {
		t.Fatal(err)
	}
	check(mh, "-t", "-d", dir, "-f", p)
	b, err = compile.SingBox(ibs, users, rt)
	check(sb, "check", "-c", write("server", b, err))
	b, err = compile.Xray(ibs, users, "127.0.0.1:19090", rt)
	check(xr, "run", "-test", "-c", write("xray", b, err))
	testRoute := compile.Routing{Final: "direct"}
	b, err = compile.Hysteria(ibs, users, testRoute)
	if err != nil {
		t.Fatal(err)
	}
	var state hysteria.State
	if err = json.Unmarshal(b, &state); err != nil {
		t.Fatal(err)
	}
	for i := range state.Instances {
		s := state.Instances[i].Server
		s["listen"] = "127.0.0.1" + s["listen"].(string)
	}
	b, err = json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	adapter := hysteria.New(hy, filepath.Join(dir, "hy"), slog.Default())
	defer adapter.Stop()
	if err = adapter.Apply(ctx, b); err != nil {
		t.Error(err)
	}
	target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) }))
	target.EnableHTTP2 = true
	target.StartTLS()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: target.Certificate().Raw}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "loopback-ok") }))
	defer origin.Close()
	free := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	for i := range ibs {
		ib := &ibs[i]
		ib.LocalOnly = true
		if ib.Settings.Reality != nil {
			ib.Settings.Reality.Target = target.Listener.Addr().String()
		}
		if ib.Settings.ShadowTLS != nil {
			ib.Settings.ShadowTLS.Handshake = target.Listener.Addr().String()
		}
	}
	b, err = compile.Xray(ibs, users, free(), testRoute)
	if err != nil {
		t.Fatal(err)
	}
	// Xray's built-in private address filter otherwise blocks our loopback fixture.
	var local map[string]any
	if err := json.Unmarshal(b, &local); err != nil {
		t.Fatal(err)
	}
	_, originPort, _ := net.SplitHostPort(origin.Listener.Addr().String())
	allowOrigin := []any{map[string]any{"action": "allow", "network": "tcp", "ip": []string{"127.0.0.1"}, "port": originPort}}
	local["outbounds"].([]any)[0].(map[string]any)["settings"] = map[string]any{"firewall": allowOrigin, "finalRules": allowOrigin}
	b, err = json.Marshal(local)
	start := func(t *testing.T, bin, p string) {
		t.Helper()
		args := []string{"run", "-c", p}
		if bin == mh {
			args = []string{"-d", dir, "-f", p}
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		logfile, err := os.Create(p + ".log")
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stdout = logfile
		cmd.Stderr = logfile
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
	start(t, xr, write("reality", b, err))
	b, err = compile.SingBox(ibs, users, testRoute)
	start(t, sb, write("sbserver", b, err))
	for i, ib := range ibs {
		for _, bin := range []string{sb, mh} {
			if ib.Transport == "xhttp" && (bin == sb || ib.Protocol == "trojan") {
				continue
			}
			t.Run(filepath.Base(bin)+"-"+ib.Protocol+"-"+ib.Transport, func(t *testing.T) {
				var out []map[string]any
				for _, o := range profile.Outbounds {
					if o["tag"] == ib.Remark || o["tag"] == ib.Remark+" (shadowtls)" {
						out = append(out, o)
					}
				}
				addr := free()
				var port int
				_, raw, _ := net.SplitHostPort(addr)
				fmt.Sscan(raw, &port)
				cfg := map[string]any{"inbounds": []any{map[string]any{"type": "mixed", "listen": "127.0.0.1", "listen_port": port}}, "outbounds": out}
				if bin == mh {
					var proxy map[string]any
					for _, o := range meta.Proxies {
						if o["name"] == ib.Remark {
							proxy = o
						}
					}
					if proxy == nil {
						t.Fatal("missing Mihomo proxy")
					}
					cfg = map[string]any{"mixed-port": port, "allow-lan": false, "proxies": []any{proxy}, "rules": []string{"MATCH," + ib.Remark}}
					if ib.Protocol == "shadowtls" {
						// Spelling of the key in Mihomo's config.RawTLS.
						cfg["tls"] = map[string]any{"custom-certifactes": []string{ca}}
					}
				} else if len(out) == 0 {
					t.Fatal("missing sing-box outbound")
				} else if ib.Protocol == "shadowtls" {
					out[1]["tls"].(map[string]any)["certificate"] = []string{ca}
				}
				b, err := json.Marshal(cfg)
				start(t, bin, write(fmt.Sprintf("test%d", i), b, err))
				waitLocalClient(t, addr)
				proxy, _ := url.Parse("http://" + addr)
				client := http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
				resp, err := client.Get(origin.URL)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				data, err := io.ReadAll(resp.Body)
				if err != nil || string(data) != "loopback-ok" {
					t.Fatalf("status %d: %v", resp.StatusCode, err)
				}
			})
		}
	}
}
