package sniproxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"panel/internal/agent"
)

// clientHello — настоящий ClientHello из crypto/tls с заданным SNI.
func clientHello(t *testing.T, sni string) []byte {
	a, b := net.Pipe()
	go func() {
		c := tls.Client(a, &tls.Config{ServerName: sni, InsecureSkipVerify: true})
		c.SetDeadline(time.Now().Add(time.Second))
		c.Handshake()
		a.Close()
	}()
	b.SetDeadline(time.Now().Add(time.Second))
	got, sniOut := readHello(b)
	b.Close()
	if sniOut != sni {
		t.Fatalf("SNI = %q, want %q", sniOut, sni)
	}
	return got
}

func TestReadHello(t *testing.T) {
	for _, b := range [][]byte{{0x16, 3}, {0x16, 3, 1, 0, 9, 1, 2}} {
		got, _ := readHello(bytes.NewReader(b))
		if !bytes.Equal(got, b) {
			t.Fatalf("truncated hello changed: %x", got)
		}
	}
	for _, s := range []string{"www.apple.com", "www.microsoft.com"} {
		if h := clientHello(t, s); len(h) < 100 || h[0] != 0x16 {
			t.Fatalf("hello for %s looks wrong (%d bytes)", s, len(h))
		}
	}
}

type portOwner struct {
	agent.Adapter
	ln net.Listener
}

func (*portOwner) Name() string { return "xray" }
func (o *portOwner) Apply(_ context.Context, b []byte) error {
	if b == nil {
		return nil
	}
	var err error
	o.ln, err = net.Listen("tcp", string(b))
	return err
}

func TestPartialReleaseAndFailedReload(t *testing.T) {
	a := New(slog.Default())
	defer a.Stop()
	x := &portOwner{}
	ag := agent.New(x, a)
	config := func(addrs ...string) []byte {
		c := Config{}
		for _, addr := range addrs {
			c.Listeners = append(c.Listeners, Listener{Listen: addr, Default: Route{To: "127.0.0.1:1234"}})
		}
		data, _ := json.Marshal(c)
		return data
	}
	const keep = "127.0.0.1:0"
	tmp, err := net.Listen("tcp", keep)
	if err != nil {
		t.Fatal(err)
	}
	release := tmp.Addr().String()
	tmp.Close()
	if err := a.Apply(t.Context(), config(release, keep)); err != nil {
		t.Fatal(err)
	}
	kept := a.lns[1]
	if err := ag.Apply(t.Context(), agent.NodeState{Configs: map[string][]byte{"sniproxy": config(keep), "xray": []byte(release)}}); err != nil {
		t.Fatal(err)
	}
	defer x.ln.Close()
	if len(a.lns) != 1 || a.lns[0] != kept {
		t.Fatal("unrelated listener restarted")
	}
	for _, bad := range [][]byte{[]byte("{"), config(keep, release), config(keep, keep)} {
		if err := a.Apply(t.Context(), bad); err == nil {
			t.Fatal("bad reload accepted")
		}
		if len(a.lns) != 1 || a.lns[0] != kept || !a.Health(t.Context()).Running {
			t.Fatal("working listener lost")
		}
	}
}

// Маршрутизация: по SNI в нужное «ядро», остальное — по умолчанию с PROXY v1.
func TestStopClosesActiveTunnel(t *testing.T) {
	backend, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	backend.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	a := New(slog.Default())
	defer a.Stop()
	cfg, _ := json.Marshal(Config{Listeners: []Listener{{Listen: "127.0.0.1:0", Default: Route{To: backend.Addr().String()}}}})
	if err := a.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", a.lns[0].Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "hello"); err != nil {
		t.Fatal(err)
	}
	up, err := backend.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	up.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(up, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	a.Stop()
	for _, conn := range []net.Conn{c, up} {
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
			t.Fatalf("connection still open: %v", err)
		}
	}
}

func TestRoute(t *testing.T) {
	backend := func() (string, chan string) {
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		t.Cleanup(func() { ln.Close() })
		got := make(chan string, 1)
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.SetReadDeadline(time.Now().Add(2 * time.Second))
			b, _ := io.ReadAll(io.LimitReader(c, 64))
			got <- string(b)
			c.Close()
		}()
		return ln.Addr().String(), got
	}
	sbAddr, sbGot := backend()
	xrAddr, xrGot := backend()
	a := New(slog.Default())
	cfg, _ := json.Marshal(Config{Listeners: []Listener{{
		Listen:  "127.0.0.1:0",
		Routes:  []Route{{SNI: "www.apple.com", To: sbAddr}},
		Default: Route{To: xrAddr, ProxyProtocol: true},
	}}})
	if err := a.Apply(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	defer a.Stop()
	front := a.lns[0].Addr().String()
	send := func(sni string) {
		c, err := net.Dial("tcp", front)
		if err != nil {
			t.Fatal(err)
		}
		tc := tls.Client(c, &tls.Config{ServerName: sni, InsecureSkipVerify: true})
		tc.SetDeadline(time.Now().Add(500 * time.Millisecond))
		tc.Handshake()
		c.Close()
	}
	send("www.apple.com")
	if s := <-sbGot; !strings.HasPrefix(s, "\x16\x03") {
		t.Fatalf("sing-box got %q, want a TLS record", s[:min(len(s), 10)])
	}
	send("www.microsoft.com")
	if s := <-xrGot; !strings.HasPrefix(s, "PROXY TCP4 127.0.0.1 127.0.0.1 ") {
		t.Fatalf("xray got %q, want PROXY header first", s[:min(len(s), 40)])
	}
}
