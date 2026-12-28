package localdns

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/proxy"
	"panel/internal/panel/compile"
	"panel/internal/panel/geo"
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
	"panel/internal/panel/subscription"
	"panel/internal/panel/tlsutil"
)

// Exercise real Fake IP mapping, not just profile syntax. Only loopback
// listeners are used. The mixed inbound replaces TUN so the host routes
// and the installed panel are never changed.
func TestClientDNSLoopback(t *testing.T) {
	xr, sb, mh := os.Getenv("PANEL_TEST_XRAY"), os.Getenv("PANEL_TEST_SINGBOX"), os.Getenv("PANEL_TEST_MIHOMO")
	if xr == "" || sb == "" || mh == "" {
		t.Skip("set PANEL_TEST_XRAY, PANEL_TEST_SINGBOX and PANEL_TEST_MIHOMO")
	}
	type obj = map[string]any
	free := func() int {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	addr := func(port int) string { return "127.0.0.1:" + strconv.Itoa(port) }
	start := func(t *testing.T, bin string, cfg obj, port int) {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "test.json")
		b, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		args := []string{"run", "-c", path}
		if bin == mh {
			args = []string{"-d", dir, "-f", path}
			if err = os.Symlink(filepath.Join(filepath.Dir(xr), "geoip.dat"), filepath.Join(dir, "geoip.dat")); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		var log strings.Builder
		cmd.Stdout = &log
		cmd.Stderr = &log
		if err = cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cancel()
			cmd.Wait()
			if t.Failed() {
				t.Log(log.String())
			}
		})
		for range 100 {
			if c, e := net.DialTimeout("tcp4", addr(port), 100*time.Millisecond); e == nil {
				c.Close()
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatal("listener did not start")
	}
	old := upstream
	t.Cleanup(func() { upstream = old })
	upstream = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var m dns.Message
		if err := m.Unpack(b); err != nil {
			return nil, err
		}
		q := m.Questions[0]
		if !strings.HasPrefix(q.Name.String(), "ok.") {
			t.Errorf("unexpected upstream query %s", q.Name.String())
		}
		m.Response = true
		if q.Type == dns.TypeA {
			m.Answers = []dns.Resource{{Header: dns.ResourceHeader{Name: q.Name, Class: q.Class, Type: q.Type, TTL: 120}, Body: &dns.AResource{A: [4]byte{127, 0, 0, 1}}}}
		}
		wire, err := m.Pack()
		return response(string(wire)), err
	})}
	var srv Server
	t.Cleanup(srv.Close)
	rt := compile.Routing{Final: routing.Direct, DNS: routing.DNSSettings{Upstream: "google", Strategy: routing.OnlyIPv4, Local: true, QueryLog: true, Deny: []string{"ads.test"}, Allow: []string{"ok.sb.ads.test", "ok.mh.ads.test"}}}
	tunnels := []string{"wireguard", "masque-h2", "masque"}
	for _, kind := range tunnels {
		rt.DNS.Allow = append(rt.DNS.Allow, "ok."+kind+".ads.test")
	}
	port, err := srv.Configure(rt.DNS, geo.Site{})
	if err != nil {
		t.Fatal(err)
	}
	rt.DNS.LocalPort = port
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "dns-origin-ok") }))
	t.Cleanup(origin.Close)
	_, originPort, _ := net.SplitHostPort(origin.Listener.Addr().String())
	ibs := []store.Inbound{{ID: 1, Remark: "test", Protocol: "vmess", Transport: "tcp", Port: free(), LocalOnly: true, Enabled: true}}
	u := store.User{ID: 1, UUID: "11111111-2222-4333-8444-555555555555"}
	b, err := compile.Xray(ibs, []store.User{u}, addr(free()), rt)
	if err != nil {
		t.Fatal(err)
	}
	var server obj
	if err = json.Unmarshal(b, &server); err != nil {
		t.Fatal(err)
	}
	allow := []any{obj{"action": "allow", "network": "tcp", "ip": []string{"127.0.0.1"}, "port": originPort}}
	server["outbounds"].([]any)[0].(obj)["settings"] = obj{"firewall": allow, "finalRules": allow}
	start(t, xr, server, ibs[0].Port)
	for _, name := range []string{"sb", "sb6", "mh"} {
		t.Run(name, func(t *testing.T) {
			kind := strings.TrimSuffix(name, "6")
			mixed, dport := free(), free()
			bin, build := sb, subscription.SingBoxProfile
			if name == "mh" {
				bin, build = mh, subscription.MihomoProfile
			}
			b, err := build(ibs, u, "127.0.0.1", routing.ClientAll, true)
			if err != nil {
				t.Fatal(err)
			}
			var cfg obj
			if err = json.Unmarshal(b, &cfg); err != nil {
				t.Fatal(err)
			}
			// Avoid automatic connectivity checks to third-party hosts.
			if name == "mh" {
				cfg["mixed-port"] = mixed
				cfg["log-level"] = "debug"
				cfg["dns"].(obj)["listen"] = addr(dport)
				cfg["geo-auto-update"] = false
				cfg["proxy-groups"] = []any{obj{"name": "VPN", "type": "select", "proxies": []string{"test"}}}
			} else {
				cfg["inbounds"] = []any{obj{"type": "mixed", "tag": "mixed", "listen": "127.0.0.1", "listen_port": mixed}, obj{"type": "direct", "tag": "probe", "listen": "127.0.0.1", "listen_port": dport, "network": "udp"}}
				route := cfg["route"].(obj)
				route["rules"] = append([]any{obj{"inbound": "probe", "action": "hijack-dns"}}, route["rules"].([]any)...)
				outs := cfg["outbounds"].([]any)
				cfg["outbounds"] = append([]any{obj{"type": "selector", "tag": "proxy", "outbounds": []string{"test"}}}, outs[2:]...)
			}
			start(t, bin, cfg, mixed)
			dialer, err := proxy.SOCKS5("tcp", addr(mixed), nil, &net.Dialer{Timeout: 4 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			for _, prefix := range []string{"ok", "bad", "ok"} {
				domain := prefix + "." + kind + ".ads.test"
				ip := fakeAddress(t, addr(dport), domain, name == "sb6")
				before := srv.Stats()
				c, err := dialer.Dial("tcp", net.JoinHostPort(ip, originPort))
				var data []byte
				if err == nil {
					c.SetDeadline(time.Now().Add(5 * time.Second))
					fmt.Fprintf(c, "GET / HTTP/1.0\r\nHost: %s\r\n\r\n", ip)
					data, _ = io.ReadAll(c)
					c.Close()
				}
				after := srv.Stats()
				success := strings.Contains(string(data), "dns-origin-ok")
				if success != (prefix == "ok") || prefix == "bad" && after.Blocked <= before.Blocked {
					t.Fatalf("%s via %s: success=%t error=%v journal=%+v", domain, ip, success, err, after.Log)
				}
				if prefix == "ok" && (len(after.Log) == 0 || after.Log[0].Domain != domain) {
					t.Fatal("request did not reach resolver")
				}
				t.Logf("%s via %s: reached origin=%t", domain, ip, success)
			}
		})
	}
	for _, kind := range tunnels {
		t.Run(kind, func(t *testing.T) {
			ib := store.Inbound{ID: 2, Protocol: kind, Port: free(), LocalOnly: true, Enabled: true}
			var client obj
			if kind == "wireguard" {
				ib.Settings.WireGuardSeed = base64.StdEncoding.EncodeToString([]byte("12345678901234567890123456789012"))
				profile, err := compile.WireGuardProfile(ib, u, addr(ib.Port))
				if err != nil {
					t.Fatal(err)
				}
				fields := map[string]string{}
				for _, line := range strings.Split(profile, "\n") {
					if k, v, ok := strings.Cut(line, " = "); ok {
						fields[k] = v
					}
				}
				settings := obj{"secretKey": fields["PrivateKey"], "address": strings.Split(fields["Address"], ", "), "noKernelTun": true,
					"peers": []any{obj{"publicKey": fields["PublicKey"], "endpoint": fields["Endpoint"], "allowedIPs": strings.Split(fields["AllowedIPs"], ", ")}}}
				client = obj{"outbounds": []any{obj{"protocol": "wireguard", "settings": settings}}}
			} else {
				cert, key, pin, err := tlsutil.SelfSignedFor("example.test")
				if err != nil {
					t.Fatal(err)
				}
				ib.Settings.TLS = &store.TLSSettings{SNI: "example.test", CertPEM: cert, KeyPEM: key, PinSHA256: pin}
				raw, err := subscription.MasqueConfig(ib, u, "127.0.0.1")
				if err != nil {
					t.Fatal(err)
				}
				if err = json.Unmarshal(raw, &client); err != nil {
					t.Fatal(err)
				}
			}
			// Drop everything except the generated tunnel DNS route.
			tunnel := rt
			tunnel.Final = routing.Block
			api := free()
			raw, err := compile.Xray([]store.Inbound{ib}, []store.User{u}, addr(api), tunnel)
			if err != nil {
				t.Fatal(err)
			}
			var server obj
			if err = json.Unmarshal(raw, &server); err != nil {
				t.Fatal(err)
			}
			start(t, xr, server, api)
			local := free()
			client["inbounds"] = []any{obj{"protocol": "dokodemo-door", "listen": "127.0.0.1", "port": local, "settings": obj{"network": "tcp,udp", "address": "1.1.1.1", "port": 53}}}
			start(t, xr, client, local)
			for _, prefix := range []string{"ok", "bad", "ok"} {
				domain := prefix + "." + kind + ".ads.test"
				before := srv.Stats()
				reply := udpQuery(t, addr(local), domain, dns.TypeA)
				after := srv.Stats()
				if len(after.Log) == 0 || after.Log[0].Domain != domain || after.Queries <= before.Queries {
					t.Fatal("query missed local DNS", domain)
				}
				if prefix == "ok" {
					if len(reply.Answers) != 1 || reply.RCode != dns.RCodeSuccess {
						t.Fatal(domain, reply.RCode)
					}
				} else if reply.RCode != dns.RCodeNameError || len(reply.Answers) != 0 || after.Blocked <= before.Blocked {
					t.Fatal("block failed", domain)
				}
				t.Log(domain, reply.RCode, len(reply.Answers))
			}
		})
	}
}

func udpQuery(t *testing.T, server, domain string, typ dns.Type) dns.Message {
	t.Helper()
	c, err := net.DialTimeout("udp4", server, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(6 * time.Second))
	q := question(domain)
	q.Type = typ
	m := dns.Message{Header: dns.Header{ID: 17, RecursionDesired: true}, Questions: []dns.Question{q}}
	b, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Write(b); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	var reply dns.Message
	if err = reply.Unpack(buf[:n]); err != nil {
		t.Fatal(err)
	}
	if !reply.Response || reply.ID != m.ID || len(reply.Questions) != 1 || reply.Questions[0] != q {
		t.Fatal("mismatched reply")
	}
	return reply
}

func fakeAddress(t *testing.T, server, domain string, ipv6 bool) string {
	t.Helper()
	typ := dns.TypeA
	if ipv6 {
		typ = dns.TypeAAAA
	}
	reply := udpQuery(t, server, domain, typ)
	for _, rr := range reply.Answers {
		if a, ok := rr.Body.(*dns.AAAAResource); ipv6 && ok && a.AAAA[0] == 0xfc {
			return net.IP(a.AAAA[:]).String()
		}
		if a, ok := rr.Body.(*dns.AResource); !ipv6 && ok && a.A[0] == 198 && (a.A[1] == 18 || a.A[1] == 19) {
			return net.IP(a.A[:]).String()
		}
	}
	t.Fatalf("no fake IP for %s: %v", domain, reply.RCode)
	return ""
}
