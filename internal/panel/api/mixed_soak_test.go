package api_test

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"panel/internal/panel/api"
	"panel/internal/panel/geo"
	"panel/internal/panel/localdns"
	"panel/internal/panel/routing"
)

// Run only in a private network namespace with the host helper socket hidden.
// Separate databases prevent the reconnect fixture interfering with API traffic.
func TestMixedSoak(t *testing.T) {
	if os.Getenv("PANEL_MIXED_SOAK") != "1" {
		t.Skip("requires isolated agent and Xray")
	}
	if os.Getenv("TEST_PANEL_AGENT") == "" || os.Getenv("TEST_XRAY") == "" {
		t.Fatal("missing agent or Xray")
	}
	// Single-vCPU hosts default to one test slot. Never silently measure
	// consecutive runs as concurrent load.
	agentReady := make(chan struct{})
	trafficReady := make(chan struct{})
	waitFor := func(t *testing.T, ready <-chan struct{}) {
		t.Helper()
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatal("mixed soak requires -parallel=2 or higher")
		}
	}
	t.Run("traffic", func(t *testing.T) {
		t.Parallel()
		close(trafficReady)
		waitFor(t, agentReady)
		dashboardSoak(t, 300, true)
	})
	t.Run("agent", func(t *testing.T) {
		t.Parallel()
		close(agentReady)
		waitFor(t, trafficReady)
		for i := range 3 {
			if i > 0 {
				time.Sleep(45 * time.Second)
			}
			if !t.Run(fmt.Sprint(i), api.TestStandaloneNodeReconnect) {
				return
			}
		}
	})
}

func mixedRequests(t *testing.T, c *client, ids []int) func(int) {
	urls := make([]string, len(ids))
	for i, id := range ids {
		link := c.expect(200, "GET", fmt.Sprintf("/api/users/%d/links", id), nil)["subscriptionUrl"].(string)
		urls[i] = c.server + "/" + subPath + link[strings.LastIndex(link, "/"):]
	}
	hc := &http.Client{Timeout: 5 * time.Second}
	t.Cleanup(hc.CloseIdleConnections)
	var resolver localdns.Server
	t.Cleanup(resolver.Close)
	port, err := resolver.Configure(routing.DNSSettings{Upstream: "google", Local: true, Filter: "geo", Deny: []string{"ads.test"}, QueryLog: true}, geo.Site{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	buf := make([]byte, 1500)
	return func(round int) {
		t.Helper()
		if round%2 == 0 {
			req, err := http.NewRequest("GET", urls[(round/2-1)%len(ids)], nil)
			if err != nil {
				t.Fatal("invalid subscription request")
			}
			req.Header.Set("User-Agent", "sing-box/1.14.4")
			res, err := hc.Do(req)
			if err != nil {
				t.Fatalf("round %d subscription transport failed", round)
			}
			data, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || res.StatusCode != 200 || !json.Valid(data) || !strings.Contains(string(data), "primary") {
				t.Fatalf("round %d invalid subscription, HTTP %d", round, res.StatusCode)
			}
		}
		for i := range 4 {
			id := uint16(round*4 + i)
			q := dns.Message{Header: dns.Header{ID: id}, Questions: []dns.Question{{Name: dns.MustNewName(fmt.Sprintf("host%d.ads.test.", id)), Type: dns.TypeA, Class: dns.ClassINET}}}
			b, err := q.Pack()
			if err != nil {
				t.Fatal(err)
			}
			if err = conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err = conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...)); err != nil {
				t.Fatal(err)
			}
			var n uint16
			if err = binary.Read(conn, binary.BigEndian, &n); err != nil || int(n) > len(buf) {
				t.Fatalf("round %d DNS length=%d err=%v", round, n, err)
			}
			_, err = io.ReadFull(conn, buf[:n])
			var answer dns.Message
			if err != nil || answer.Unpack(buf[:n]) != nil || !answer.Response || answer.ID != id || answer.RCode != dns.RCodeNameError {
				t.Fatalf("round %d DNS response id=%d code=%v err=%v", round, answer.ID, answer.RCode, err)
			}
		}
	}
}
