package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSubscriptionHosts(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	node, err := db.CreateNode(ctx, "edge", "2001:db8::5", "hash", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	list := []Inbound{{ID: 1}, {ID: 2, NodeID: node.ID + 1}, {ID: 3, NodeID: node.ID}, {ID: 4, NodeID: node.ID, Address: "cdn.example"}}
	got, err := db.WithNodeHosts(ctx, list)
	if err != nil || len(got) != 3 || got[0].ID != 1 || got[1].ID != 3 || got[1].Address != node.Host || got[2].Address != "cdn.example" {
		t.Fatalf("hosts = %+v, err = %v", got, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.WithNodeHosts(ctx, list); err == nil {
		t.Fatal("failed lookup silently used main host")
	}
}
