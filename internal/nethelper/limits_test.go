package nethelper

import (
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLimitStateFirstEmptyAndRetry(t *testing.T) {
	calls := 0
	state := limitState{apply: func(_ context.Context, l []SpeedLimit) error {
		calls++
		if calls == 1 {
			return errors.New("temporary error")
		}
		return nil
	}}
	for _, want := range []int{502, 204, 204} {
		w := httptest.NewRecorder()
		state.handle(slog.Default(), w, httptest.NewRequest("PUT", "/limits", strings.NewReader("[]")))
		if w.Code != want {
			t.Fatalf("status %d, want %d", w.Code, want)
		}
	}
	if calls != 2 {
		t.Fatalf("expected failed cleanup and retry, got %d calls", calls)
	}
}

func TestSpeedLimitRuleset(t *testing.T) {
	rules := speedLimitRuleset([]SpeedLimit{{Mark: 0x50000007, Mbps: 5}, {Mark: 0x50000009, Mbps: 20}})
	for _, want := range []string{"table inet panel_speed", "hook output priority mangle", "ct mark set meta mark", "hook prerouting priority filter", "ct mark 0x50000007 limit rate over 625000 bytes/second burst 32 kbytes counter drop", "ct mark 0x50000009 limit rate over 2500000 bytes/second burst 32 kbytes counter drop"} {
		if !strings.Contains(rules, want) {
			t.Errorf("missing %q in\n%s", want, rules)
		}
	}
	if rules := speedLimitRuleset(nil); strings.Contains(rules, "chain") {
		t.Fatalf("cleanup leaves chains: %s", rules)
	}
}

func TestValidSpeedLimits(t *testing.T) {
	if err := validSpeedLimits([]SpeedLimit{{Mark: 0x50000001, Mbps: 5}}); err != nil {
		t.Fatal(err)
	}
	for _, limits := range [][]SpeedLimit{
		{{Mark: 0x50000001, Mbps: 0}},
		{{Mark: 0x40000001, Mbps: 5}},
		{{Mark: 0x50000001, Mbps: 5}, {Mark: 0x50000001, Mbps: 10}},
	} {
		if err := validSpeedLimits(limits); err == nil {
			t.Errorf("must reject %+v", limits)
		}
	}
}
