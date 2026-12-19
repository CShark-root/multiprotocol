package subscription_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"panel/internal/panel/compile"
	"panel/internal/panel/store"
)

func TestWireGuardLoopback(t *testing.T) {
	xr := os.Getenv("TEST_XRAY")
	if xr == "" {
		t.Skip("set TEST_XRAY")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	dir := t.TempDir()
	start := func(name string, cfg any) {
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
		log, err := os.Create(p + ".log")
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stdout, cmd.Stderr = log, log
		if err = cmd.Start(); err != nil {
			log.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cmd.Process.Kill()
			cmd.Wait()
			log.Close()
			if t.Failed() {
				out, _ := os.ReadFile(p + ".log")
				t.Log(string(out))
			}
		})
	}
	free := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "wg-ok") }))
	defer origin.Close()
	sock, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := sock.LocalAddr().String()
	ib := store.Inbound{ID: 12, Port: sock.LocalAddr().(*net.UDPAddr).Port, Protocol: "wireguard", Enabled: true, LocalOnly: true, Settings: store.InboundSettings{WireGuardSeed: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}}
	sock.Close()
	u := store.User{ID: 17, UUID: "test-uuid"}
	api := free()
	b, err := compile.Xray([]store.Inbound{ib}, []store.User{u}, api, compile.Routing{Final: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	var server map[string]any
	if err = json.Unmarshal(b, &server); err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(origin.Listener.Addr().String())
	rule := []any{map[string]any{"action": "allow", "ip": []string{"127.0.0.1"}, "network": "tcp", "port": port}}
	server["outbounds"].([]any)[0].(map[string]any)["settings"] = map[string]any{"redirect": origin.Listener.Addr().String(), "firewall": rule, "finalRules": rule}
	start("server", server)
	profile, err := compile.WireGuardProfile(ib, u, endpoint)
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{}
	for _, line := range strings.Split(profile, "\n") {
		if k, v, ok := strings.Cut(line, " = "); ok {
			fields[k] = v
		}
	}
	addr := free()
	_, raw, _ := net.SplitHostPort(addr)
	p, _ := strconv.Atoi(raw)
	client := map[string]any{
		"inbounds": []any{map[string]any{"listen": "127.0.0.1", "port": p, "protocol": "socks"}},
		"outbounds": []any{map[string]any{"protocol": "wireguard", "settings": map[string]any{
			"secretKey": fields["PrivateKey"], "address": strings.Split(fields["Address"], ", "), "noKernelTun": true,
			"peers": []any{map[string]any{"publicKey": fields["PublicKey"], "endpoint": fields["Endpoint"], "allowedIPs": strings.Split(fields["AllowedIPs"], ", ")}},
		}}},
	}
	start("client", client)
	waitLocalClient(t, addr)
	proxy, _ := url.Parse("socks5://" + addr)
	hc := http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
	resp, err := hc.Get("http://192.0.2.1:" + port + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || string(data) != "wg-ok" {
		t.Fatal("WireGuard loopback failed", err)
	}
	stats, err := exec.CommandContext(ctx, xr, "api", "statsquery", "--server="+api, "-pattern", "user>>>u17>>>").CombinedOutput()
	if err != nil || !strings.Contains(string(stats), "u17") {
		t.Fatalf("missing WireGuard accounting: %v %s", err, stats)
	}
}
