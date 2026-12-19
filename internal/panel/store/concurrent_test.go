package store

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestConcurrentEditsReturnOwnValues(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	must(t, err)
	defer st.Close()
	now := time.Now()
	u, err := st.CreateUser(ctx, UserFields{Name: "user"}, "token", "uuid", now)
	must(t, err)
	n, err := st.CreateNode(ctx, "node", "example.org", "hash", now)
	must(t, err)
	in, err := st.CreateInbound(ctx, InboundFields{Remark: "in"}, now)
	must(t, err)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			<-start
			label := fmt.Sprintf("edit-%d", i)
			user, err := st.UpdateUser(ctx, u.ID, UserFields{Name: u.Name, Note: label}, now)
			if err != nil || user.Note != label || user.SubToken != "token" {
				t.Errorf("user %s returned %q: %v", label, user.Note, err)
			}
			node, err := st.UpdateNode(ctx, n.ID, label, n.Host)
			if err != nil || node.Name != label {
				t.Errorf("node %s returned %q: %v", label, node.Name, err)
			}
			inbound, err := st.UpdateInbound(ctx, in.ID, InboundFields{Remark: label}, now)
			if err != nil || inbound.Remark != label {
				t.Errorf("inbound %s returned %q: %v", label, inbound.Remark, err)
			}
		})
	}
	close(start)
	wg.Wait()
}
