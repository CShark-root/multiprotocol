package hysteria

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAuthEndpointAndUserRemoval(t *testing.T) {
	a := New(filepath.Join(t.TempDir(), "missing-hysteria"), t.TempDir(), slog.Default())
	defer a.Stop()
	if err := a.startAuthLocked(); err != nil {
		t.Fatal(err)
	}
	st := State{Users: map[string]string{"pw-1": "u1", "pw-2": "u2"}, Instances: []Instance{{Tag: "in-1"}, {Tag: "in-2", AdditionalUsers: map[string]string{"pw-3": "u3"}}}}
	a.setUsers(st)
	tag := "in-1"

	check := func(password string) (bool, string) {
		body, _ := json.Marshal(map[string]any{"addr": "203.0.113.9:5000", "auth": password, "tx": 0})
		resp, err := http.Post(a.authURL+"/"+tag, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			OK bool   `json:"ok"`
			ID string `json:"id"`
		}
		json.NewDecoder(resp.Body).Decode(&out)
		return out.OK, out.ID
	}
	if ok, id := check("pw-1"); !ok || id != "u1" {
		t.Fatalf("valid password rejected: %v %q", ok, id)
	}
	if ok, _ := check("nope"); ok {
		t.Fatal("unknown password accepted")
	}

	if ok, id := check("pw-3"); ok || id != "" {
		t.Fatal("cross-inbound access")
	}
	tag = "in-2"
	if ok, id := check("pw-3"); !ok || id != "u3" {
		t.Fatal("scoped user denied")
	}
	tag = "unknown"
	if ok, id := check("pw-2"); ok || id != "" {
		t.Fatal("unknown instance allowed")
	}
	tag = "in-1"
	st.Users = map[string]string{"pw-2": "u2", "pw-3": "u3"}
	st.Instances[1].AdditionalUsers = map[string]string{"pw-1": "u1"}
	kicks := a.setUsers(st)
	if len(kicks["in-2"]) != 0 {
		t.Fatal("unchanged access revoked on second port")
	}
	if removed := kicks[tag]; len(removed) != 1 || removed[0] != "u1" {
		t.Fatalf("removed = %v, want [u1]", removed)
	}
	if ok, _ := check("pw-1"); ok {
		t.Fatal("removed user still authenticates")
	}

	// The endpoint path is secret: the bare port must not answer auth.
	resp, err := http.Post(a.authURL[:len(a.authURL)-5], "application/json", bytes.NewReader([]byte(`{}`)))
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatal("auth answered on a wrong path")
		}
	}
}

func TestRotationAndRetry(t *testing.T) {
	a := New("", t.TempDir(), slog.Default())
	st := State{Instances: []Instance{{Tag: "in-1"}}, Users: map[string]string{"old": "u1"}}
	a.setUsers(st)
	st.Users = map[string]string{"new": "u1"}
	removed := a.setUsers(st)["in-1"]
	if len(removed) != 1 || removed[0] != "u1" {
		t.Fatal(removed)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var emails []string
		if err := json.NewDecoder(r.Body).Decode(&emails); err != nil || len(emails) != 1 || emails[0] != "u1" {
			t.Error("wrong sessions", emails)
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	in := instance{statsAddr: strings.TrimPrefix(srv.URL, "http://")}
	if err := in.revoke(t.Context(), removed); err == nil {
		t.Fatal("failure ignored")
	}
	if err := in.revoke(t.Context(), nil); err != nil || in.pendingKick != nil || calls.Load() != 2 {
		t.Fatal(err)
	}
}

func TestInstanceWithoutBinary(t *testing.T) {
	a := New(filepath.Join(t.TempDir(), "missing-hysteria"), t.TempDir(), slog.Default())
	state, _ := json.Marshal(State{Instances: []Instance{{Tag: "in-1", Server: map[string]any{"listen": ":443"}}}})
	if err := a.Apply(context.Background(), state); err == nil {
		t.Fatal("expected an error without the binary")
	}
	h := a.Health(context.Background())
	if h.Installed || h.Running || h.Message == "" {
		t.Fatalf("unexpected health: %+v", h)
	}
	if err := a.Apply(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestParseVersion(t *testing.T) {
	out := "Hysteria 2\nVersion:\tv2.6.5\nBuildDate:\t2025-01-01\n"
	if v := parseVersion(out); v != "2.6.5" {
		t.Fatalf("got %q", v)
	}
}
