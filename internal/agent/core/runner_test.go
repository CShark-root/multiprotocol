package core

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCoreChild(t *testing.T) {
	if os.Getenv("PANEL_TEST_CORE") != "yes" {
		return
	}
	if os.Getenv("PANEL_TEST_LONG_LOG") == "yes" {
		io.WriteString(os.Stdout, strings.Repeat("x", maxLogLine*4))
		io.WriteString(os.Stderr, "\r\nfinal diagnostic")
		os.Exit(1)
	}
	data, err := os.ReadFile(os.Getenv("PANEL_TEST_CONFIG"))
	if err != nil || string(data) != "good" {
		os.Exit(1)
	}
	time.Sleep(time.Minute)
}

func TestLongOutputKeepsFinalDiagnostic(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(Spec{Bin: exe, Dir: t.TempDir(), Config: "core.json", Args: []string{"-test.run=^TestCoreChild$"}, Env: []string{"PANEL_TEST_CORE=yes", "PANEL_TEST_LONG_LOG=yes"}, Log: slog.New(slog.DiscardHandler)})
	defer r.Stop()
	err = r.Apply(t.Context(), []byte("bad"))
	if err == nil || !strings.HasSuffix(err.Error(), "… | final diagnostic") || len(err.Error()) > maxLogLine+256 {
		t.Fatal("long output blocked the child or lost its final diagnostic")
	}
}

func TestReloadAndRollback(t *testing.T) {
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(Spec{Bin: exe, Dir: dir, Config: "core.json", Args: []string{"-test.run=^TestCoreChild$"}, Env: []string{"PANEL_TEST_CORE=yes", "PANEL_TEST_CONFIG=" + filepath.Join(dir, "core.json")}, Log: slog.Default()})
	defer r.Stop()
	apply := func(version uint64, cfg string) error {
		return r.Apply(WithGeoVersion(t.Context(), version), []byte(cfg))
	}
	if err := apply(0, "good"); err != nil {
		t.Fatal(err)
	}
	first := r.proc
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Apply(cancelled, nil); !errors.Is(err, context.Canceled) || r.proc != first {
		t.Fatal("cancelled change stopped a healthy core")
	}
	if err := apply(1, "good"); err != nil || r.proc == first {
		t.Fatal("geo update ignored", err)
	}
	second := r.proc
	if err := apply(1, "good"); err != nil || r.proc != second {
		t.Fatal("unnecessary reload", err)
	}
	if err := apply(1, "bad"); err == nil || !r.Running() || !strings.Contains(err.Error(), "previous config restored") {
		t.Fatal("rollback failed", err)
	}
	r.Stop()
	if err := apply(1, "bad"); err == nil || r.Running() {
		t.Fatal("disabled config resurrected", err)
	}
}

func TestRetryCancelledOnStop(t *testing.T) {
	r := NewRunner(Spec{Bin: filepath.Join(t.TempDir(), "missing"), Log: slog.Default()})
	r.current = []byte("good")
	if err := r.Restart(); err == nil || r.retrying == nil {
		t.Fatal("missing restart retry")
	}
	cancel := r.retrying
	r.Stop()
	select {
	case <-cancel:
	default:
		t.Fatal("retry still pending")
	}
}
