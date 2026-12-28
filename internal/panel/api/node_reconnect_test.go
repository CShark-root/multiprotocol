package api

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"panel/internal/nethelper"
	"panel/internal/nodeagent"
	"panel/internal/nodeproto"
	"panel/internal/panel/service"
	"panel/internal/panel/store"
)

// Run with a separate agent data directory and no access to the host's network helper.
func TestStandaloneNodeReconnect(t *testing.T) {
	bin := os.Getenv("TEST_PANEL_AGENT")
	xr := os.Getenv("TEST_XRAY")
	if bin == "" || xr == "" {
		t.Skip("set TEST_PANEL_AGENT and TEST_XRAY on an isolated test host")
	}
	if _, err := os.Stat(nethelper.Socket); !os.IsNotExist(err) {
		t.Fatal("isolate the host helper socket first")
	}
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	nodes := service.NewNodes(db, service.NewEvents(db), dir, slog.Default())
	n, token, err := nodes.Create(ctx, "test", "test.invalid")
	if err != nil {
		t.Fatal(err)
	}
	srv := &server{Deps: Deps{Nodes: nodes, Logger: slog.Default()}, nodeLimiter: newRateLimiter(10, time.Minute)}
	var offline atomic.Bool
	dropped := make(chan struct{}, 1)
	mux := http.NewServeMux()
	mux.HandleFunc(nodeproto.Path+"/sync", srv.nodeAuth(srv.nodeSync))
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			select {
			case dropped <- struct{}{}:
			default:
			}
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer ts.Close()
	cfg := nodeagent.Config{URL: ts.URL, Token: token, Pin: fmt.Sprintf("%x", sha256.Sum256(ts.Certificate().Raw))}
	if err := nodeagent.PickXrayAPI(dir, &cfg); err != nil {
		t.Fatal(err)
	}
	publish := func(level string) {
		data := fmt.Sprintf(`{"log":{"loglevel":"%s"},"api":{"tag":"api","listen":"%s","services":["StatsService"]},"stats":{},"outbounds":[{"protocol":"blackhole"}]}`, level, cfg.XrayAPI)
		nodes.SetDesired(n.ID, cfg.XrayAPI, nodes.SupportsDNS(n.ID), map[string][]byte{"xray": []byte(data)}, nil, nil)
	}
	nodes.SetChanged(func() { publish("warning") })
	var cmd *exec.Cmd
	start := func() {
		cmd = exec.CommandContext(ctx, bin, "agent", "-data-dir", dir, "-xray-bin", xr)
		cmd.Stdout = t.Output()
		cmd.Stderr = cmd.Stdout
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	stop := func() {
		if cmd != nil && cmd.Process != nil {
			cmd.Process.Signal(os.Interrupt)
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
			cmd = nil
		}
	}
	defer stop()
	wait := func(label string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if ok() {
				t.Log(label)
				return
			}
		}
		t.Fatal("timeout: " + label)
	}
	synced := func() bool {
		list, err := nodes.List(ctx)
		return err == nil && len(list) == 1 && list[0].InSync
	}
	start()
	wait("first sync", synced)
	stop()
	offline.Store(true)
	start()
	select {
	case <-dropped:
	case <-time.After(10 * time.Second):
		t.Fatal("agent did not reconnect")
	}
	wait("Xray started offline from cache", func() bool {
		conn, err := net.DialTimeout("tcp", cfg.XrayAPI, 100*time.Millisecond)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	})
	publish("error")
	if synced() {
		t.Fatal("stale config reported in sync")
	}
	if err := nodes.Command(ctx, n.ID, nodeproto.CmdRestartCores); err != nil {
		t.Fatal(err)
	}
	offline.Store(false)
	wait("new config applied and queued command acknowledged", func() bool {
		command, _, err := db.NextNodeCommand(ctx, n.ID)
		return err == nil && command == "" && synced()
	})
}
