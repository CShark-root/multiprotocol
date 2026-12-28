package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestJournalRetentionAndCursor(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	must(t, err)
	defer s.Close()
	now := time.Unix(1800000000, 0)
	cutoff := now.Add(-24 * time.Hour)
	// An expired row inserted last must not displace a newer one at the row cap.
	for i, stamp := range []time.Time{cutoff, now, now, now, cutoff.Add(-time.Second)} {
		name := string(rune('a' + i))
		must(t, s.InsertLogs(ctx, []LogEntry{{TS: stamp, Source: "panel", Level: "info", Msg: name}}))
		must(t, s.AddEvent(ctx, Event{TS: stamp, Type: "test", Severity: "info", Message: name}))
	}
	must(t, s.PruneLogs(ctx, 24*time.Hour, 3, now))
	must(t, s.PruneEvents(ctx, 24*time.Hour, now))
	page, err := s.QueryLogs(ctx, LogFilter{Limit: 2})
	must(t, err)
	if len(page) != 2 || page[0].Msg != "d" || page[1].Msg != "c" {
		t.Fatalf("first page: %+v", page)
	}
	next, err := s.QueryLogs(ctx, LogFilter{BeforeID: page[1].ID, Limit: 2})
	must(t, err)
	if len(next) != 1 || next[0].Msg != "b" {
		t.Fatalf("older page: %+v", next)
	}
	events, err := s.ListEvents(ctx, 0, 10)
	must(t, err)
	if len(events) != 4 || events[3].Message != "a" {
		t.Fatalf("event cutoff: %+v", events)
	}
}
