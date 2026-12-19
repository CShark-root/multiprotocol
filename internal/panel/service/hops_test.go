package service

import (
	"panel/internal/panel/store"
	"path/filepath"
	"testing"
)

func TestHopConflicts(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := NewInbounds(st, nil, 8080)
	s.portFree = func(string, int) error { return nil }
	first := InboundInput{Protocol: "hysteria2", Remark: "one", Port: 443, Enabled: true, HopPorts: "20000-30000"}
	ib, err := s.create(ctx, first, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.normalize(ctx, first, &ib); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		port  int
		ports string
	}{{20000, ""}, {8443, "30000-30020"}, {8443, "10000-51000"}} {
		in := first
		in.Port, in.HopPorts = test.port, test.ports
		if _, err = s.normalize(ctx, in, nil); err == nil {
			t.Errorf("accepted conflict %+v", test)
		}
	}
	first.Port, first.HopPorts = 8443, "30001-30100"
	if _, err = s.normalize(ctx, first, nil); err != nil {
		t.Fatal(err)
	}
}
