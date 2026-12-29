package nodeagent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"panel/internal/agent"
	"panel/internal/nodeproto"
)

type failingCore struct{ agent.Adapter }

func TestGeoDownloadRetry(t *testing.T) {
	a, err := New(t.TempDir(), Config{URL: "https://example.org", Token: "secret"}, agent.New(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	a.speeds = nil
	body := "wrong"
	requests := 0
	a.client.Transport = testTransport(func(*http.Request) (*http.Response, error) {
		requests++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	const rel = "geo/geoip.dat"
	resp := nodeproto.SyncResponse{Hash: "v2", Files: map[string]string{rel: fmt.Sprintf("%x", sha256.Sum256([]byte("right")))}, Configs: map[string][]byte{"xray": []byte("same")}}
	a.handle(t.Context(), resp)
	if a.applied != "" || a.applyErr == "" || a.geoVersion != 0 {
		t.Fatal("bad download acknowledged")
	}
	body = "right"
	a.handle(t.Context(), resp)
	a.handle(t.Context(), resp)
	if a.applied != "v2" || a.applyErr != "" || a.geoVersion != 1 || requests != 2 {
		t.Fatal("retry did not converge", a.applied, a.applyErr, a.geoVersion, requests)
	}
}

func (failingCore) Name() string { return "test" }
func (failingCore) Apply(context.Context, []byte) error {
	return errors.New("temporary failure")
}

func TestFailedApplyIsRetried(t *testing.T) {
	a := &Agent{
		agent:   agent.New(failingCore{}),
		applied: "previous",
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	a.handle(t.Context(), nodeproto.SyncResponse{Hash: "new", Configs: map[string][]byte{"test": nil}})
	if a.applied != "" || a.applyErr == "" {
		t.Fatalf("failed apply reported hash %q, error %q", a.applied, a.applyErr)
	}
}

func TestPrivateStateAfterRestart(t *testing.T) {
	dir := t.TempDir()
	fresh := func() *Agent {
		return &Agent{cfg: Config{Token: "one"}, dataDir: dir, agent: agent.New(), log: slog.Default()}
	}
	a := fresh()
	resp := nodeproto.SyncResponse{Hash: "ok", Configs: map[string][]byte{"test": []byte("core")}, Commands: []string{nodeproto.CmdRestartCores}, CommandID: "cmd"}
	a.handle(t.Context(), resp)
	a.remember(resp)
	if err := a.save("traffic", trafficBatch{"id", []agent.TrafficDelta{{Up: 12}}}); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(dir, a.cfg); err != nil {
		t.Fatal(err)
	}
	if cfg, err := LoadConfig(dir); err != nil || cfg != a.cfg {
		t.Fatal("agent config did not round-trip")
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{filepath.Join(dir, configName), a.statePath("config"), a.statePath("traffic"), a.statePath("ack")} {
			info, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0600 {
				t.Errorf("%s permissions %o", filepath.Base(p), info.Mode().Perm())
			}
		}
	}
	b := fresh()
	b.offline(t.Context())
	if b.applied != "ok" || b.commandAck != "" {
		t.Fatal("failed to restore config without replaying commands")
	}
	var batch trafficBatch
	var ack string
	if !b.load("traffic", &batch) || batch.ID != "id" || batch.Traffic[0].Up != 12 || !b.load("ack", &ack) || ack != "cmd" {
		t.Fatal("lost pending state")
	}
	b.cfg.Token = "two"
	if b.load("traffic", &batch) || b.load("ack", &ack) {
		t.Fatal("cross-registration state")
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(a.statePath("config"), old, old); err != nil {
		t.Fatal(err)
	}
	c := fresh()
	c.offline(t.Context())
	if c.applied != "" {
		t.Fatal("expired config started")
	}
}

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type onlineProbe struct {
	agent.Adapter
	fail bool
}

func (*onlineProbe) Name() string                                          { return "test" }
func (*onlineProbe) Traffic(context.Context) ([]agent.TrafficDelta, error) { return nil, nil }
func (*onlineProbe) Health(context.Context) agent.HealthStatus {
	return agent.HealthStatus{Installed: true, Running: true}
}
func (p *onlineProbe) Online(context.Context) ([]agent.OnlineEntry, error) {
	if p.fail {
		return nil, errors.New("private diagnostic")
	}
	return nil, nil
}

func TestOnlinePartialOnUnchangedPolls(t *testing.T) {
	probe := &onlineProbe{}
	a, err := New(t.TempDir(), Config{URL: "https://example.org", Token: "secret"}, agent.New(probe), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	polls := 0
	a.client.Transport = testTransport(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		if err != nil || strings.Contains(string(body), "private diagnostic") {
			t.Fatal("invalid report", err)
		}
		// v0.1.52 and v0.1.53 use a permissive JSON decoder on the sync route.
		var legacy struct {
			Online map[string]agent.OnlineEntry `json:"online"`
		}
		if err := json.Unmarshal(body, &legacy); err != nil || legacy.Online == nil {
			t.Fatal("missing online snapshot for legacy panel", err)
		}
		var msg nodeproto.SyncRequest
		if err := json.Unmarshal(body, &msg); err != nil || msg.OnlinePartial != probe.fail || msg.Fresh != (polls == 0) {
			t.Fatalf("wrong status on poll %d: %v", polls, err)
		}
		if strings.Contains(string(body), `"onlinePartial"`) != probe.fail {
			t.Fatal("partial status must only be sent on failure")
		}
		polls++
		probe.fail = polls == 1 || polls == 2
		if polls == 4 {
			cancel()
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	a.Run(ctx)
	if polls != 4 {
		t.Fatalf("got %d polls", polls)
	}
}

func TestRetryPersistedTraffic(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{URL: "https://example.org", Token: "secret"}
	for attempt := range 2 {
		ctx, cancel := context.WithCancel(t.Context())
		a, err := New(dir, cfg, agent.New(), slog.Default())
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if attempt == 0 {
			if err := a.save("traffic", trafficBatch{"pending", []agent.TrafficDelta{{Email: "u1", Down: 100}}}); err != nil {
				cancel()
				t.Fatal(err)
			}
		}
		called := false
		a.client.Transport = testTransport(func(req *http.Request) (*http.Response, error) {
			called = true
			var body nodeproto.SyncRequest
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.TrafficID != "pending" || len(body.Traffic) != 1 || body.Traffic[0].Down != 100 {
				t.Fatal("missing traffic on retry")
			}
			cancel()
			if attempt == 0 {
				return nil, io.ErrUnexpectedEOF
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})
		a.Run(ctx)
		cancel()
		if !called {
			t.Fatal("no sync")
		}
		var b trafficBatch
		if a.load("traffic", &b) != (attempt == 0) {
			t.Fatal("unexpected pending state after sync")
		}
	}
}
