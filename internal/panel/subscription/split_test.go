package subscription_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"panel/internal/agent/sniproxy"
	"panel/internal/panel/compile"
	"panel/internal/panel/service"
	"panel/internal/panel/store"
	"panel/internal/panel/subscription"
	"panel/internal/panel/tlsutil"
)

func TestSplitXHTTP(t *testing.T) {
	const name = "upload.example.org"
	cert, key, pin, err := tlsutil.SelfSignedFor(name)
	if err != nil {
		t.Fatal(err)
	}
	priv, pub, err := service.NewRealityKeys()
	if err != nil {
		t.Fatal(err)
	}
	port := func() int {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	addr := func(n int) string { return fmt.Sprintf("127.0.0.1:%d", n) }
	target := httptest.NewUnstartedServer(http.NotFoundHandler())
	target.EnableHTTP2 = true
	target.StartTLS()
	defer target.Close()
	ib := store.Inbound{ID: 91, Enabled: true, Protocol: "vless", Security: "reality", Transport: "xhttp", Address: "127.0.0.1", Port: port(), Settings: store.InboundSettings{
		Reality:   &store.RealitySettings{Target: target.Listener.Addr().String(), PrivateKey: priv, PublicKey: pub, Fingerprint: "chrome", ServerNames: []string{"example.com"}, ShortIDs: []string{"0123456789abcdef"}},
		XHTTP:     &store.XHTTPSettings{Path: "/test", Mode: "auto"},
		SplitHTTP: &store.TLSSettings{SNI: name, CertPEM: cert, KeyPEM: key, DomainCert: true},
	}}
	u := store.User{ID: 1, UUID: "11111111-2222-4333-8444-555555555555", Name: "test", Enabled: true}
	link, err := url.Parse(subscription.VLESSLink(ib, u, "unused"))
	if err != nil {
		t.Fatal(err)
	}
	q := link.Query()
	var extra map[string]any
	if err = json.Unmarshal([]byte(q.Get("extra")), &extra); err != nil {
		t.Fatal(err)
	}
	down := extra["downloadSettings"].(map[string]any)
	if q.Get("security") != "tls" || q.Get("mode") != "packet-up" || link.Hostname() != name || down["address"] != ib.Address || down["security"] != "reality" || down["port"] != float64(ib.Port) || strings.Contains(link.String(), priv) {
		t.Fatal("split link")
	}
	rt := compile.DefaultRouting()
	api := addr(port())
	ibs, proxy, err := compile.SharePorts([]store.Inbound{ib}, rt, api)
	if err != nil {
		t.Fatal(err)
	}
	server, err := compile.Xray(ibs, []store.User{u}, api, rt)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err = json.Unmarshal(server, &root); err != nil {
		t.Fatal(err)
	}
	ins := root["inbounds"].([]any)
	if len(ins) != 3 {
		t.Fatal("missing split branch")
	}
	for _, in := range ins {
		if in.(map[string]any)["listen"] != "127.0.0.1" {
			t.Fatal("public internal port")
		}
	}
	xr := os.Getenv("TEST_XRAY")
	if xr == "" {
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	dir := t.TempDir()
	run := func(label string, cfg any, listen string) {
		data, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, label+".json")
		if err = os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, xr, "run", "-c", file)
		cmd.Stdout = t.Output()
		cmd.Stderr = cmd.Stdout
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		waitLocalClient(t, listen)
	}
	// Validate the full generated config before substituting the isolated echo route.
	file := filepath.Join(dir, "generated.json")
	if err = os.WriteFile(file, server, 0600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.CommandContext(ctx, xr, "run", "-test", "-c", file).CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	// Keep the entire fixture on loopback. Permit only the local echo destination.
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { b, _ := io.ReadAll(r.Body); w.Write(b) }))
	defer echo.Close()
	_, originPort, _ := net.SplitHostPort(echo.Listener.Addr().String())
	rule := []any{map[string]any{"action": "allow", "ip": []string{"127.0.0.1"}, "network": "tcp", "port": originPort}}
	run("server", map[string]any{"inbounds": ins, "outbounds": []any{map[string]any{"protocol": "freedom", "settings": map[string]any{"firewall": rule, "finalRules": rule}}}}, addr(ibs[0].Port))
	a := sniproxy.New(slog.Default())
	defer a.Stop()
	proxy = []byte(strings.Replace(string(proxy), fmt.Sprintf("\"listen\":\":%d\"", ib.Port), fmt.Sprintf("\"listen\":\"%s\"", addr(ib.Port)), 1))
	if err = a.Apply(ctx, proxy); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(cert))
	origin, _ := url.Parse("https://" + addr(ib.Port))
	rp := httputil.NewSingleHostReverseProxy(origin)
	rp.Transport = &http.Transport{TLSClientConfig: &tls.Config{ServerName: name, RootCAs: roots}}
	var posts atomic.Int32
	edge := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("unexpected CDN method %s", r.Method)
		}
		posts.Add(1)
		rp.ServeHTTP(w, r)
	}))
	pair, err := tls.X509KeyPair([]byte(cert), []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	edge.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	edge.EnableHTTP2 = true
	edge.StartTLS()
	defer edge.Close()
	p := port()
	stream := map[string]any{"network": "xhttp", "security": "tls", "tlsSettings": map[string]any{"pinnedPeerCertSha256": pin, "serverName": q.Get("sni"), "fingerprint": q.Get("fp")}, "xhttpSettings": map[string]any{"host": q.Get("host"), "path": q.Get("path"), "mode": q.Get("mode"), "extra": extra}}
	out := map[string]any{"protocol": "vless", "settings": map[string]any{"address": "127.0.0.1", "port": edge.Listener.Addr().(*net.TCPAddr).Port, "id": u.UUID, "encryption": "none"}, "streamSettings": stream}
	run("client", map[string]any{"inbounds": []any{map[string]any{"listen": "127.0.0.1", "port": p, "protocol": "socks"}}, "outbounds": []any{out}}, addr(p))
	proxyURL, _ := url.Parse("socks5://" + addr(p))
	client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}}
	for _, size := range []int{1, 32000, 150000} {
		before := posts.Load()
		payload := strings.Repeat("split-test", size)
		resp, err := client.Post(echo.URL, "application/octet-stream", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(resp.Body)
		if err != nil || string(got) != payload || posts.Load() == before {
			t.Fatal("split echo", resp.Status, len(got), err)
		}
		t.Log("verified", len(got), "bytes, CDN posts", posts.Load()-before)
	}
}
