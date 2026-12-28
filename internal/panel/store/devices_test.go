package store

import (
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeviceDedupAndExpiry(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	must(t, err)
	defer s.Close()
	now := time.Now()
	u, err := s.CreateUser(ctx, UserFields{Name: "qa", Enabled: true, ResetPeriod: "never", QuotaAction: "block"}, "test-token", "test-uuid", now)
	must(t, err)
	var count atomic.Int32
	record := func(id int, at time.Time) {
		a, err := s.LogSubFetch(ctx, u.ID, "test", "127.0.0.1", fmt.Sprintf("device-%010d", id), DeviceInfo{}, at)
		if err != nil {
			t.Error(err)
		}
		if a != nil {
			count.Add(1)
		}
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { record(1, now) })
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal(count.Load())
	}
	for i := 2; i <= 66; i++ {
		record(i, now)
	}
	d, err := s.Devices(ctx, u.ID, now)
	must(t, err)
	if count.Load() != 5 || len(d.Devices) != 64 {
		t.Fatal(count.Load(), len(d.Devices))
	}
	later := now.Add(deviceWindow + time.Hour)
	record(1, later)
	d, err = s.Devices(ctx, u.ID, later)
	must(t, err)
	if len(d.Devices) != 1 || count.Load() != 6 {
		t.Fatal(d, count.Load())
	}
}
