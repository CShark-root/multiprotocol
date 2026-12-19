package service

import (
	"panel/internal/panel/routing"
	"panel/internal/panel/store"
	"path/filepath"
	"testing"
)

func TestSwitchWarpTransport(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := routing.Defaults()
	s.WARP.Mode = routing.WarpAll
	s.WARP.Account = &routing.WarpAccount{ID: "wg", Endpoint: "162.159.192.2:2408"}
	s.WARP.Alternate = &routing.WarpAccount{ID: "m", Endpoint: "162.159.198.2:443", Masque: "h3"}
	s.Bridge.Port = 33333
	if err = db.SetSetting(ctx, routingKey, s); err != nil {
		t.Fatal(err)
	}
	r := NewRouting(db, nil, "", nil, nil, nil)
	if _, err = r.RegisterWarp(ctx, 0, "unknown"); err == nil {
		t.Fatal("invalid transport")
	}
	for _, tc := range []struct{ transport, active, other string }{{"masque", "m", "wg"}, {"wireguard", "wg", "m"}} {
		got, err := r.RegisterWarp(ctx, 0, tc.transport)
		if err != nil || got.WARP.Account.ID != tc.active || got.WARP.Alternate.ID != tc.other || got.Bridge.Port != 33333 || got.WARP.Mode != routing.WarpAll {
			t.Fatal("switch", err)
		}
		if tc.transport == "masque" {
			ep := got.WARP.Account.Endpoint
			if rotated, err := r.rotateWarp(ctx, "m", ep); err != nil || rotated != ep {
				t.Fatal("wrong endpoint", err)
			}
		}
	}
}
