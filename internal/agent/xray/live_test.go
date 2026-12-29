package xray

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"testing"
	"time"
)

func TestLiveDiff(t *testing.T) {
	a := Adapter{socket: "/test"}
	cfg := []byte(`{"api":{"listen":"/test"},"inbounds":[{"tag":"in-1","protocol":"vless","port":443,"settings":{"clients":[{"email":"u1","id":"one"}]}}]}`)
	for _, pair := range [][2]string{{"443", "8443"}, {"vless", "wireguard"}, {"/test", "/other"}} {
		if a.tryLive(t.Context(), cfg, bytes.ReplaceAll(cfg, []byte(pair[0]), []byte(pair[1]))) {
			t.Fatal(pair)
		}
	}
	want := clients{"u1": {"id": "a", "email": "u1"}}
	if !matches([]byte(`{"users":[{"email":"u1","account":{"id":"a"}}]}`), want) || matches([]byte(`{}`), want) || matches([]byte(`{"users":[{"email":"u1","account":{"id":"b"}}]}`), want) {
		t.Fatal("incorrect verification")
	}
}

func TestLivePreflightAcrossListeners(t *testing.T) {
	// No runner: the first listener must not reach adu while the second
	// listener is revoking or rotating an existing credential.
	a := Adapter{socket: "/test"}
	cfg := func(first, second string) []byte {
		return []byte(fmt.Sprintf(`{"api":{"listen":"/test"},"inbounds":[
			{"tag":"in-1","protocol":"vless","settings":{"clients":[%s]}},
			{"tag":"in-2","protocol":"vless","settings":{"clients":[%s]}}]}`, first, second))
	}
	const user = `{"email":"u1","id":"one"}`
	for _, next := range []string{"", `{"email":"u1","id":"changed"}`} {
		if a.tryLive(t.Context(), cfg("", user), cfg(user, next)) {
			t.Fatal("mixed grant and revocation applied live")
		}
	}
}

// Set XRAY_LIVE_BIN to run against a real local core, with no external network.
func TestLiveCore(t *testing.T) {
	bin := os.Getenv("XRAY_LIVE_BIN")
	if bin == "" {
		t.Skip("requires Xray on Linux")
	}
	dir := t.TempDir()
	ctx := t.Context()
	a := New(bin, dir, dir, "127.0.0.1:49191", slog.Default())
	defer a.Stop()
	listen := func() net.Listener {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	echo := listen()
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	inbound := listen()
	addr := inbound.Addr().String()
	port := inbound.Addr().(*net.TCPAddr).Port
	inbound.Close()
	apply := func(n int) {
		var users []object
		for i := 1; i <= n; i++ {
			users = append(users, object{"email": fmt.Sprintf("u%d", i), "id": fmt.Sprintf("00000000-0000-4000-8000-%012d", i)})
		}
		raw, _ := json.Marshal(users)
		cfg := fmt.Sprintf(`{"api":{"listen":"127.0.0.1:49191","tag":"api","services":["StatsService"]},"stats":{},"policy":{"levels":{"0":{"statsUserOnline":true,"statsUserUplink":true,"statsUserDownlink":true}}},"inbounds":[{"protocol":"vless","tag":"in-1","listen":"127.0.0.1","port":%d,"settings":{"decryption":"none","clients":%s}}],"outbounds":[{"protocol":"freedom","settings":{"finalRules":[{"action":"allow","network":"tcp","ip":["127.0.0.1"],"port":%d}]}}]}`, port, raw, echo.Addr().(*net.TCPAddr).Port)
		if err := a.Apply(ctx, []byte(cfg)); err != nil {
			t.Fatal(err)
		}
	}
	dial := func(id byte) (net.Conn, error) {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			return nil, err
		}
		c.SetDeadline(time.Now().Add(3 * time.Second))
		p := echo.Addr().(*net.TCPAddr).Port
		req := []byte{0, 0, 0, 0, 0, 0, 0, 64, 0, 128, 0, 0, 0, 0, 0, 0, id, 0, 1, byte(p >> 8), byte(p), 1, 127, 0, 0, 1, 42}
		if _, err = c.Write(req); err == nil {
			var b [3]byte
			if _, err = io.ReadFull(c, b[:]); err == nil && b == [3]byte{0, 0, 42} {
				return c, nil
			}
		}
		c.Close()
		return nil, fmt.Errorf("user %d refused (%v)", id, err)
	}
	apply(1)
	first, err := dial(1)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	check := func() {
		first.SetDeadline(time.Now().Add(3 * time.Second))
		var b [1]byte
		first.Write([]byte{77})
		if _, err := io.ReadFull(first, b[:]); err != nil || b[0] != 77 {
			t.Fatalf("first stream interrupted: %v", err)
		}
	}
	apply(2)
	check()
	second, err := dial(2)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := a.Traffic(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Restart(); err != nil {
		t.Fatal(err)
	}
	active, err := dial(2)
	if err != nil {
		t.Fatal("added user not persisted", err)
	}
	defer active.Close()
	apply(1)
	active.SetDeadline(time.Now().Add(time.Second))
	active.Write([]byte{77})
	if _, err := active.Read(make([]byte, 1)); err == nil {
		t.Fatal("revoked session still usable")
	}
	if conn, err := dial(2); err == nil {
		conn.Close()
		t.Fatal("revoked key still usable")
	}
	if err := a.Restart(); err != nil {
		t.Fatal(err)
	}
	if c, err := dial(2); err == nil {
		c.Close()
		t.Fatal("revoked client restored")
	}
	c, err := dial(1)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}
