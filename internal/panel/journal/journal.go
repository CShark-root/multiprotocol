// Package journal collects the panel's own log records and the output of
// the cores into one place: it persists them in batches (pruned to a few
// days) and fans new entries out to live viewers.
package journal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"panel/internal/panel/store"
)

const (
	keepFor     = 7 * 24 * time.Hour
	keepRows    = 200_000
	eventsKeep  = 90 * 24 * time.Hour
	trafficDays = 400 // daily per-user traffic history
	maxMsgBytes = 2000
)

type Hub struct {
	store   *store.Store
	in      chan store.LogEntry
	dropped atomic.Uint64

	mu   sync.Mutex
	subs map[chan store.LogEntry]struct{}
}

func NewHub(st *store.Store) *Hub {
	return &Hub{store: st, in: make(chan store.LogEntry, 4096), subs: map[chan store.LogEntry]struct{}{}}
}

// Run writes entries to the database in batches and prunes old ones.
func (h *Hub) Run(ctx context.Context) {
	h.run(ctx, keepRows)
}

func (h *Hub) run(ctx context.Context, maxRows int) {
	written := 0
	flush := time.NewTicker(time.Second)
	prune := time.NewTicker(time.Hour)
	defer flush.Stop()
	defer prune.Stop()
	var batch []store.LogEntry
	retry := false
	write := func() {
		if count := h.dropped.Swap(0); count > 0 {
			fmt.Fprintln(os.Stderr, "journal: dropped entries:", count)
		}
		if len(batch) == 0 {
			return
		}
		// Avoid logging through the hub itself on database errors.
		if err := h.store.InsertLogs(context.Background(), batch); err != nil {
			if !retry {
				fmt.Fprintln(os.Stderr, "journal: database write failed, retrying:", err)
			}
			retry = true
			return
		}
		retry = false
		// During a log storm, enforce retention before the hourly sweep.
		// Count only committed batches and never retry a write on cleanup failure.
		written += len(batch)
		if written >= min(10_000, maxRows) {
			written = 0
			if err := h.store.PruneLogs(context.Background(), keepFor, maxRows, time.Now()); err != nil {
				fmt.Fprintln(os.Stderr, "journal: log cleanup failed:", err)
			}
		}
		clear(batch)
		batch = batch[:0]
	}
	h.prune(maxRows)
	for {
		select {
		case <-ctx.Done():
			// Drain what is still queued so the last lines before a
			// shutdown are not lost.
			for remaining := len(h.in); remaining > 0; remaining-- {
				batch = append(batch, <-h.in)
			}
			write()
			if retry {
				fmt.Fprintln(os.Stderr, "journal: unsaved entries at shutdown:", len(batch))
			}
			return
		case e := <-h.in:
			batch = append(batch, e)
			if retry && len(batch) > cap(h.in) {
				batch = batch[:cap(h.in)]
				h.dropped.Add(1)
			} else if !retry && len(batch) >= 500 {
				write()
			}
		case <-flush.C:
			write()
		case <-prune.C:
			h.prune(maxRows)
		}
	}
}

func (h *Hub) prune(maxRows int) {
	now := time.Now()
	ctx := context.Background()
	if err := errors.Join(h.store.PruneLogs(ctx, keepFor, maxRows, now), h.store.PruneEvents(ctx, eventsKeep, now), h.store.PruneTrafficDaily(ctx, now.Local().AddDate(0, 0, -trafficDays).Format(time.DateOnly))); err != nil {
		fmt.Fprintln(os.Stderr, "journal: cleanup failed:", err)
	}
}

// Subscribe returns new entries as they arrive. Slow readers miss entries
// rather than slowing the panel down.
func (h *Hub) Subscribe() (<-chan store.LogEntry, func()) {
	ch := make(chan store.LogEntry, 256)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

func (h *Hub) publish(e store.LogEntry) {
	select {
	case h.in <- e:
	default: // database writer is behind; drop rather than block
		h.dropped.Add(1)
	}
	h.mu.Lock()
	for ch := range h.subs {
		select {
		case ch <- e:
		default:
		}
	}
	h.mu.Unlock()
}

// Handler wraps next so that every record at Info or above also goes to
// the hub. The "source" attribute (set by core adapters) names the origin.
func (h *Hub) Handler(next slog.Handler) slog.Handler { return &handler{next: next, hub: h} }

type handler struct {
	next   slog.Handler
	hub    *Hub
	attrs  []slog.Attr
	prefix string
}

func (h *handler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelInfo {
		e := store.LogEntry{TS: r.Time, Level: levelName(r.Level), Source: "panel", Fields: map[string]string{}}
		add := func(a slog.Attr) {
			if a.Key == "source" {
				e.Source = a.Value.String()
				return
			}
			e.Fields[h.prefix+a.Key] = clean(a.Value.String())
		}
		for _, a := range h.attrs {
			add(a)
		}
		r.Attrs(func(a slog.Attr) bool { add(a); return true })
		e.Msg = clean(r.Message)
		if e.Source != "panel" {
			// Core output arrives at Info; recover the level the core printed.
			e.Level = coreLevel(e.Msg, e.Level)
		}
		if len(e.Fields) == 0 {
			e.Fields = nil
		}
		h.hub.publish(e)
	}
	return h.next.Handle(ctx, r)
}

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	attrs := append(append([]slog.Attr{}, h.attrs...), as...)
	return &handler{next: h.next.WithAttrs(as), hub: h.hub, attrs: attrs, prefix: h.prefix}
}

func (h *handler) WithGroup(name string) slog.Handler {
	return &handler{next: h.next.WithGroup(name), hub: h.hub, attrs: h.attrs, prefix: h.prefix + name + "."}
}

func levelName(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "error"
	case l >= slog.LevelWarn:
		return "warn"
	case l >= slog.LevelInfo:
		return "info"
	}
	return "debug"
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func clean(s string) string {
	s = ansi.ReplaceAllString(s, "")
	if len(s) > maxMsgBytes {
		s = s[:maxMsgBytes] + "…"
	}
	return strings.ToValidUTF8(s, "")
}

// coreLevel recognises the level words Xray ("[Warning]"), Hysteria and
// sing-box ("WARN", "ERROR", "FATAL") put into their lines.
func coreLevel(line, fallback string) string {
	head := line
	if len(head) > 80 {
		head = head[:80]
	}
	u := strings.ToUpper(head)
	switch {
	case strings.Contains(u, "ERROR") || strings.Contains(u, "FATAL") || strings.Contains(u, "PANIC"):
		return "error"
	case strings.Contains(u, "WARN"):
		return "warn"
	}
	return fallback
}
