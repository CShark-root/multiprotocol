package agent

import (
	"context"
	"errors"
	"testing"
	"time"
)

type lifecycleAdapter struct {
	Adapter
	entered chan struct{}
	release chan struct{}
}

func (*lifecycleAdapter) Name() string { return "core" }
func (a *lifecycleAdapter) Apply(ctx context.Context, _ []byte) error {
	select {
	case a.entered <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-a.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (*lifecycleAdapter) Restart() error { return nil }

func TestRestartWaitsForConfigHandoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ad := &lifecycleAdapter{entered: make(chan struct{}), release: make(chan struct{})}
	a := New(ad)
	applied := make(chan error, 1)
	go func() { applied <- a.Apply(ctx, NodeState{}) }()
	select {
	case <-ad.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	restarted := make(chan error, 1)
	go func() { restarted <- a.RestartCore("core") }()
	select {
	case <-restarted:
		t.Fatal("restart interleaved with apply")
	case <-time.After(30 * time.Millisecond):
	}
	close(ad.release)
	for _, result := range []chan error{applied, restarted} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	cancel()
	if err := a.Apply(ctx, NodeState{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled apply: %v", err)
	}
}
