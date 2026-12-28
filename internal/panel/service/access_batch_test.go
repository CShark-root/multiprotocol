package service

import (
	"fmt"
	"panel/internal/panel/store"
	"path/filepath"
	"testing"
)

func TestBatchOneNotification(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	changes := 0
	users := NewUsers(st, func() { changes++ })
	group, err := st.SaveAccessGroup(ctx, 0, "Trial", nil)
	if err != nil {
		t.Fatal(err)
	}
	input := UserInput{Enabled: true, GroupIDs: []int64{group.ID}, ResetPeriod: "month", SpeedLimitMbps: 20}
	names := make([]string, 200)
	for i := range names {
		names[i] = fmt.Sprintf("trial-%03d", i)
	}
	batch, err := users.CreateBatch(ctx, 0, names, input)
	if err != nil || len(batch) != 200 || changes != 1 {
		t.Fatalf("batch=%d changes=%d err=%v", len(batch), changes, err)
	}
	seen := map[string]bool{}
	for i, u := range batch {
		if u.Name != names[i] || u.SpeedLimitMbps != 20 || u.CanAccess(1) || u.UUID == "" || u.SubToken == "" || seen[u.UUID] || seen[u.SubToken] {
			t.Fatalf("invalid batch user %d", i)
		}
		seen[u.UUID], seen[u.SubToken] = true, true
	}
	if _, err = users.CreateBatch(ctx, 0, []string{"rollback", "trial-199"}, input); err == nil {
		t.Fatal("duplicate accepted")
	}
	all, err := st.ListUsers(ctx)
	if err != nil || len(all) != 200 || changes != 1 {
		t.Fatal("unexpected partial insert or notification", err)
	}
}
