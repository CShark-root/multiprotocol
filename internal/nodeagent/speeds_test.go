package nodeagent

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"panel/internal/agent"
	"panel/internal/nethelper"
	"panel/internal/nodeproto"
)

type fakeSpeedHelper struct {
	calls  int
	limits []nethelper.SpeedLimit
	err    error
}

func (s *fakeSpeedHelper) SetSpeedLimits(_ context.Context, l []nethelper.SpeedLimit) error {
	s.calls++
	s.limits = l
	return s.err
}

func TestRefreshLimitsWithoutCoreChange(t *testing.T) {
	helper := &fakeSpeedHelper{}
	a := &Agent{agent: agent.New(), speeds: helper, log: slog.Default()}
	resp := nodeproto.SyncResponse{Hash: "one", Configs: map[string][]byte{}, Limits: []nethelper.SpeedLimit{{Mark: 0x50000001, Mbps: 5}}}
	a.handle(t.Context(), resp)
	helper.limits = nil
	a.handle(t.Context(), nodeproto.SyncResponse{Hash: "one"})
	if helper.calls != 2 || len(helper.limits) != 1 || helper.limits[0].Mbps != 5 {
		t.Fatal("limits not restored")
	}
	helper.err = errors.New("temporary failure")
	a.handle(t.Context(), nodeproto.SyncResponse{Hash: "one"})
	if a.applied != "" || a.applyErr == "" {
		t.Fatal("failed speed update was acknowledged")
	}
	helper.err = nil
	resp.Hash = "two"
	resp.Limits = nil
	a.handle(t.Context(), resp)
	if len(helper.limits) != 0 || a.applied != "two" || a.applyErr != "" {
		t.Fatal("stale limits")
	}
}
