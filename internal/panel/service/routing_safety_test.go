package service

import (
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
	"path/filepath"
	"testing"
)

func TestCascadeSurvivesLegacyRoutingSave(t *testing.T) {
	old := routing.CustomOutbound{ID: "nl", Server: "1", Bridge: routing.Bridge{Port: 30002}, Cascade: &routing.Cascade{Port: 30003}}
	cur := routing.Settings{Outbounds: []routing.CustomOutbound{old}}
	next := routing.Settings{Outbounds: []routing.CustomOutbound{{ID: old.ID, Name: "updated"}}}
	if err := carryOutbounds(&next, cur); err != nil {
		t.Fatal(err)
	}
	got := next.Outbounds[0]
	if got.Server != old.Server || got.Cascade != old.Cascade || got.Bridge != old.Bridge || got.Name != "updated" {
		t.Fatal("legacy save lost cascade configuration")
	}
}

func TestRoutingReservationsAndStaleMonitor(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := &Routing{store: db}
	s := routing.Defaults()
	s.WARP.Mode = routing.WarpRules
	s.WARP.Account = &routing.WarpAccount{ID: "new", Endpoint: "192.0.2.1:2408"}
	s.Bridge.Port = 30001
	if err := db.SetSetting(ctx, routingKey, s); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{{"old", s.WARP.Account.Endpoint}, {"new", "192.0.2.1:500"}} {
		if _, err := r.rotateWarp(ctx, tc[0], tc[1]); err != ErrNoWarp {
			t.Fatal(err)
		}
	}
	s.Outbounds = []routing.CustomOutbound{{ID: "nl", Server: "5", Bridge: routing.Bridge{Port: 30002}, Cascade: &routing.Cascade{Port: 30003}}}
	if !routingPort(s, 5, 30003) || routingPort(s, 0, 30003) || !routingPort(s, 5, 30002) || routingPort(s, 5, 30001) {
		t.Fatal("wrong port scope")
	}
	if err := r.validateExits(ctx, s); err == nil {
		t.Fatal("accepted missing node")
	}
	s.Outbounds[0].Server = routing.MainServer
	if err := r.validateExits(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.Outbounds[0].Cascade.Port = 30002
	if err := r.validateExits(ctx, s); err == nil {
		t.Fatal("accepted bridge collision")
	}
}
