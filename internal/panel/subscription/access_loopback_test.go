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

	"panel/internal/agent/hysteria"
	"panel/internal/panel/compile"
	"panel/internal/panel/store"
	"panel/internal/panel/subscription"
	"panel/internal/panel/tlsutil"
)

// Two real Hysteria listeners, one user. Reuse an old profile after the
// user's grant moves between listeners, so client-side filtering cannot hide
// a missing access check in the Hysteria adapter.
func TestHysteriaAccessLoopback(t *testing.T) {
	hy, sb := os.Getenv("TEST_HY"), os.Getenv("TEST_SINGBOX")
	if hy == "" || sb == "" {
		t.Skip("set TEST_HY and TEST_SINGBOX")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") }))
	defer origin.Close()
	h := &store.HysteriaSettings{SNI: "test.example", Masquerade: origin.URL}
	var err error
	h.CertPEM, h.KeyPEM, h.PinSHA256, err = tlsutil.SelfSignedFor(h.SNI)
	if err != nil {
		t.Fatal(err)
	}
	var ports []*net.UDPConn
	defer func() {
		for _, c := range ports {
			c.Close()
		}
	}()
	var ibs []store.Inbound
	for i := range 2 {
		c, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if e != nil {
			t.Fatal(e)
		}
		ports = append(ports, c)
		ibs = append(ibs, store.Inbound{ID: int64(i + 1), Remark: fmt.Sprintf("hy-%d", i), Enabled: true, Protocol: "hysteria2", Port: c.LocalAddr().(*net.UDPAddr).Port, Settings: store.InboundSettings{Hysteria: h}})
	}
	u := store.User{ID: 1, UUID: "local-disposable-account"}
	dir := t.TempDir()
	a := hysteria.New(hy, filepath.Join(dir, "hy"), slog.Default())
	defer a.Stop()
	apply := func(id int64) {
		t.Helper()
		restricted := u
		restricted.GroupIDs = []int64{1}
		restricted.AllowedInboundIDs = []int64{id}
		b, e := compile.Hysteria(ibs, []store.User{restricted}, compile.Routing{Final: "direct"})
		if e != nil {
			t.Fatal(e)
		}
		var state hysteria.State
		if e = json.Unmarshal(b, &state); e != nil {
			t.Fatal(e)
		}
		for i, s := range state.Instances {
			s.Server["listen"] = fmt.Sprintf("127.0.0.1:%d", ibs[i].Port)
		}
		b, e = json.Marshal(state)
		if e != nil {
			t.Fatal(e)
		}
		if e = a.Apply(ctx, b); e != nil {
			t.Fatal(e)
		}
	}
	probe := func(i int, allowed bool) {
		t.Helper()
		b, e := subscription.SingBoxConfig(ibs[i:i+1], u, "127.0.0.1", "")
		if e != nil {
			t.Fatal(e)
		}
		var profile struct{ Outbounds []map[string]any }
		if e = json.Unmarshal(b, &profile); e != nil {
			t.Fatal(e)
		}
		var out []map[string]any
		for _, o := range profile.Outbounds {
			if o["type"] == "hysteria2" {
				out = append(out, o)
			}
		}
		if len(out) != 1 {
			t.Fatal("missing Hysteria outbound")
		}
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		addr := l.Addr().String()
		port := l.Addr().(*net.TCPAddr).Port
		l.Close()
		cfg := map[string]any{"inbounds": []any{map[string]any{"type": "mixed", "listen": "127.0.0.1", "listen_port": port}}, "outbounds": out}
		p := filepath.Join(dir, "client.json")
		b, e = json.Marshal(cfg)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(p, b, 0600); e != nil {
			t.Fatal(e)
		}
		cmd := exec.CommandContext(ctx, sb, "run", "-c", p)
		cmd.Dir = dir
		if e = cmd.Start(); e != nil {
			t.Fatal(e)
		}
		defer func() { cmd.Process.Kill(); cmd.Wait() }()
		waitLocalClient(t, addr)
		proxy, _ := url.Parse("socks5://" + addr)
		client := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
		resp, e := client.Get(origin.URL)
		if e != nil {
			if allowed || ctx.Err() != nil {
				t.Fatal(e)
			}
			return
		}
		defer resp.Body.Close()
		body, e := io.ReadAll(resp.Body)
		if !allowed || e != nil || string(body) != "ok" {
			t.Fatalf("port index %d, expected access=%v, status=%d err=%v", i, allowed, resp.StatusCode, e)
		}
	}
	for _, c := range ports {
		c.Close()
	}
	apply(1)
	probe(0, true)
	probe(1, false)
	apply(2)
	probe(1, true)
	probe(0, false)
}
