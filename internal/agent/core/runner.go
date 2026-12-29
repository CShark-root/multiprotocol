// Package core supervises one VPN core process: it validates a new config
// (when the core has a test mode), swaps it in, rolls back if the core does
// not stay up, and restarts it after crashes. Xray and Hysteria adapters
// build on it.
package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"panel/internal/shared/privatefile"
)

var ErrNotInstalled = errors.New("core binary is not installed")

type Spec struct {
	Name        string   // for messages: "xray", "hysteria in-3"
	Bin         string   // absolute path or name on PATH
	Dir         string   // where config files are written
	Config      string   // config file name inside Dir, e.g. "config.json"
	Args        []string // run arguments; "{config}" is replaced with the config path
	TestArgs    []string // optional validation command, same placeholder
	Env         []string // extra environment
	Log         *slog.Logger
	BeforeStart func() error
	// TryLive runs under the process lock after validation and file swap.
	// Returning false always rebuilds the process from the full config,
	// even on cancellation or after a partially applied change.
	TryLive func(context.Context, []byte, []byte) bool
}

type Runner struct {
	spec Spec

	mu         sync.Mutex
	proc       *process
	current    []byte // config the running process uses
	geoVersion uint64
	retrying   chan struct{}
	lastErr    string
}

type process struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func NewRunner(spec Spec) *Runner { return &Runner{spec: spec} }

func (r *Runner) Installed() bool {
	_, err := exec.LookPath(r.spec.Bin)
	return err == nil
}

func (r *Runner) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.proc != nil
}

func (r *Runner) LastError() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastErr
}

type geoVersionKey struct{}

// WithGeoVersion identifies changes to files loaded only at process start.
func WithGeoVersion(ctx context.Context, version uint64) context.Context {
	return context.WithValue(ctx, geoVersionKey{}, version)
}

// Apply makes the core run cfg; nil stops it. On failure the previous
// working config stays active and LastError explains what happened.
func (r *Runner) Apply(ctx context.Context, cfg []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	if cfg == nil {
		r.stopLocked()
		r.current, r.lastErr = nil, ""
		return nil
	}
	version, _ := ctx.Value(geoVersionKey{}).(uint64)
	if r.proc != nil && bytes.Equal(cfg, r.current) && version == r.geoVersion {
		r.lastErr = ""
		return nil
	}
	if !r.Installed() {
		r.lastErr = fmt.Sprintf("%s is not installed (%s)", r.spec.Name, r.spec.Bin)
		return ErrNotInstalled
	}
	if err := os.MkdirAll(r.spec.Dir, 0o700); err != nil {
		return err
	}

	live := filepath.Join(r.spec.Dir, r.spec.Config)
	ext := filepath.Ext(r.spec.Config)
	base := strings.TrimSuffix(live, ext)
	next, prev := base+".next"+ext, base+".prev"+ext
	if err := privatefile.Write(next, cfg); err != nil {
		return err
	}
	defer os.Remove(next)
	if r.spec.TestArgs != nil {
		if out, err := r.Run(ctx, 20*time.Second, expand(r.spec.TestArgs, next)...); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.lastErr = "config rejected: " + Tail(out, err)
			return errors.New(r.lastErr)
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	hadLive := fileExists(live)
	if hadLive {
		if err := os.Rename(live, prev); err != nil {
			return err
		}
	}
	if err := os.Rename(next, live); err != nil {
		if hadLive {
			if restore := os.Rename(prev, live); restore != nil {
				return errors.Join(err, fmt.Errorf("restore previous config: %w", restore))
			}
		}
		return err
	}

	wasActive := r.current != nil
	if r.proc != nil && version == r.geoVersion && r.spec.TryLive != nil && r.spec.TryLive(ctx, r.current, cfg) {
		r.current, r.lastErr = bytes.Clone(cfg), ""
		return nil
	}
	r.stopLocked()
	startErr := r.startLocked(live)
	if startErr == nil {
		r.geoVersion = version
		r.current, r.lastErr = bytes.Clone(cfg), ""
		r.spec.Log.Info("config applied")
		return nil
	}

	// The new config did not keep the core up (port in use, bad cert...).
	// Put the previous one back.
	r.current = nil
	r.lastErr = r.spec.Name + " failed to start with the new config: " + startErr.Error()
	if hadLive {
		if err := os.Rename(prev, live); err != nil {
			r.lastErr += "; restore failed: " + err.Error()
		} else if !wasActive {
			r.lastErr += "; previous config left stopped"
		} else if err := r.startLocked(live); err != nil {
			r.lastErr += "; previous config failed to start: " + err.Error()
			r.current, _ = os.ReadFile(live)
			r.scheduleRetryLocked(live)
		} else {
			r.current, _ = os.ReadFile(live)
			r.lastErr += "; previous config restored"
		}
	}
	return errors.New(r.lastErr)
}

func (r *Runner) startLocked(configPath string) error {
	if r.spec.BeforeStart != nil {
		if err := r.spec.BeforeStart(); err != nil {
			return err
		}
	}
	cmd := exec.Command(r.spec.Bin, expand(r.spec.Args, configPath)...)
	cmd.Env = append(os.Environ(), r.spec.Env...)
	// os/exec drains both streams before Wait returns. Bound the wait if
	// a descendant keeps an inherited pipe open after the core exits.
	out := &processLog{log: r.spec.Log}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	p := &process{cmd: cmd, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		out.flush()
		close(p.done)
	}()

	select {
	case <-p.done:
		return fmt.Errorf("exited immediately (%v): %s", p.err, out.last.String())
	case <-time.After(1500 * time.Millisecond):
	}
	r.proc = p
	go r.watch(p, configPath)
	return nil
}

// watch restarts the core if it dies on its own.
func (r *Runner) watch(p *process, configPath string) {
	<-p.done
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.proc != p {
		return // stopped on purpose
	}
	r.proc = nil
	r.lastErr = fmt.Sprintf("%s exited unexpectedly: %v", r.spec.Name, p.err)
	r.spec.Log.Error(r.lastErr)
	r.scheduleRetryLocked(configPath)
}

func (r *Runner) scheduleRetryLocked(configPath string) {
	if r.current == nil || r.retrying != nil {
		return
	}
	cancel := make(chan struct{})
	r.retrying = cancel
	go func() {
		for delay := 5 * time.Second; ; delay = min(2*delay, time.Minute) {
			select {
			case <-cancel:
				return
			case <-time.After(delay):
			}
			r.mu.Lock()
			if r.retrying != cancel {
				r.mu.Unlock()
				return
			}
			if err := r.startLocked(configPath); err != nil {
				r.lastErr = "restart failed: " + err.Error()
				r.spec.Log.Error(r.lastErr)
				r.mu.Unlock()
				continue
			}
			r.retrying = nil
			r.lastErr = ""
			r.spec.Log.Info("restarted")
			r.mu.Unlock()
			return
		}
	}()
}

func (r *Runner) stopLocked() {
	if r.retrying != nil {
		close(r.retrying)
		r.retrying = nil
	}
	p := r.proc
	if p == nil {
		return
	}
	r.proc = nil
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		p.cmd.Process.Kill() // Windows has no SIGTERM
	}
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		p.cmd.Process.Kill()
		<-p.done
	}
}

func (r *Runner) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopLocked()
	r.current = nil
}

// Run executes the core binary once (version, test, API calls).
func (r *Runner) Run(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.spec.Bin, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(os.Environ(), r.spec.Env...)
	return cmd.CombinedOutput()
}

func expand(args []string, configPath string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = strings.ReplaceAll(a, "{config}", configPath)
	}
	return out
}

// Tail shortens command output for error messages.
func Tail(out []byte, err error) string {
	s := strings.TrimSpace(string(out))
	if len(s) > 600 {
		s = "…" + s[len(s)-600:]
	}
	if s == "" && err != nil {
		s = err.Error()
	}
	return s
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Keep draining even when a core emits a very long line. os/exec serializes
// writes because stdout and stderr share the same comparable writer.
type processLog struct {
	log       *slog.Logger
	last      lineRing
	line      []byte
	truncated bool
}

const maxLogLine = 64 << 10

func (l *processLog) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		part, rest, complete := bytes.Cut(p, []byte{'\n'})
		take := min(len(part), maxLogLine-len(l.line))
		l.line = append(l.line, part[:take]...)
		l.truncated = l.truncated || take < len(part)
		if complete {
			l.emit()
		}
		p = rest
	}
	return n, nil
}

func (l *processLog) flush() {
	if len(l.line) > 0 {
		l.emit()
	}
}

func (l *processLog) emit() {
	line := strings.TrimSuffix(string(l.line), "\r")
	if l.truncated {
		line = strings.ToValidUTF8(line, "�") + "…"
	}
	l.last.add(line)
	l.log.Info(line)
	l.line = l.line[:0]
	l.truncated = false
}

// lineRing keeps the last few output lines to explain a failed start.
type lineRing struct {
	mu    sync.Mutex
	lines []string
}

func (l *lineRing) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, s)
	if len(l.lines) > 5 {
		l.lines = l.lines[1:]
	}
}

func (l *lineRing) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, " | ")
}

// Restart restarts a running core with its current config, for when files
// it reads at start (geo databases) changed. A stopped core stays stopped.
func (r *Runner) Restart() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.proc == nil && r.current == nil {
		return nil
	}
	r.stopLocked()
	if err := r.startLocked(filepath.Join(r.spec.Dir, r.spec.Config)); err != nil {
		r.scheduleRetryLocked(filepath.Join(r.spec.Dir, r.spec.Config))
		r.lastErr = r.spec.Name + " failed to restart: " + err.Error()
		return errors.New(r.lastErr)
	}
	r.lastErr = ""
	r.spec.Log.Info("restarted")
	return nil
}
