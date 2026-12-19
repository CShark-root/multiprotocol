// Package agent runs on every VPN server and drives its cores. In
// single-server mode the panel embeds it in-process; the standalone binary
// with gRPC + mTLS arrives with multi-node support (PLAN.md phase 3).
package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"
)

type Agent struct {
	lifecycle sync.Mutex // serialize multi-core port handoffs, restarts and shutdown
	adapters  []Adapter
	started   time.Time
}

func New(adapters ...Adapter) *Agent {
	return &Agent{adapters: adapters, started: time.Now()}
}

// Apply pushes the desired state to every core. Cores are independent: one
// failing does not stop the others from being updated.
func (a *Agent) Apply(ctx context.Context, st NodeState) error {
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	var errs []error
	// Распределитель по SNI держит общий порт (443): выключаясь, он должен
	// отдать порт раньше, чем Xray его займёт, а включаясь — занять после.
	order := a.adapters
	for _, ad := range order {
		if release, ok := ad.(interface{ ReleaseRemoved([]byte) error }); ok {
			if err := release.ReleaseRemoved(st.Configs[ad.Name()]); err != nil {
				return fmt.Errorf("%s: %w", ad.Name(), err)
			}
		}
	}
	if st.Configs["sniproxy"] == nil {
		order = make([]Adapter, 0, len(a.adapters))
		for _, ad := range a.adapters {
			if ad.Name() == "sniproxy" {
				order = append([]Adapter{ad}, order...)
			} else {
				order = append(order, ad)
			}
		}
	}
	for _, ad := range order {
		if err := ad.Apply(ctx, st.Configs[ad.Name()]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", ad.Name(), err))
		}
	}
	return errors.Join(errs...)
}

// Traffic collects per-user deltas from all cores.
func (a *Agent) Traffic(ctx context.Context) ([]TrafficDelta, error) {
	var all []TrafficDelta
	var errs []error
	for _, ad := range a.adapters {
		d, err := ad.Traffic(ctx)
		// Hysteria may have already cleared counters on healthy instances.
		all = append(all, d...)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", ad.Name(), err))
		}
	}
	return all, errors.Join(errs...)
}

// Online merges who is connected across all cores, by user email tag.
func (a *Agent) Online(ctx context.Context) (map[string]OnlineEntry, error) {
	out := map[string]OnlineEntry{}
	var errs []error
	for _, ad := range a.adapters {
		list, err := ad.Online(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", ad.Name(), err))
			continue
		}
		for _, e := range list {
			cur := out[e.Email]
			cur.Email = e.Email
			cur.Connections += e.Connections
			for _, ip := range e.IPs {
				if !slices.Contains(cur.IPs, ip) {
					cur.IPs = append(cur.IPs, ip)
				}
			}
			out[e.Email] = cur
		}
	}
	return out, errors.Join(errs...)
}

func (a *Agent) Stop() {
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	for _, ad := range a.adapters {
		ad.Stop()
	}
}

type NodeHealth struct {
	Hostname           string       `json:"hostname"`
	OS                 string       `json:"os"`
	Arch               string       `json:"arch"`
	AgentUptimeSeconds int64        `json:"agentUptimeSeconds"`
	System             SystemInfo   `json:"system"`
	Cores              []CoreHealth `json:"cores"`
}

type CoreHealth struct {
	Name string `json:"name"`
	HealthStatus
}

func (a *Agent) Health(ctx context.Context) NodeHealth {
	host, _ := os.Hostname()
	h := NodeHealth{
		Hostname:           host,
		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
		AgentUptimeSeconds: int64(time.Since(a.started).Seconds()),
		System:             readSystemInfo(),
		Cores:              []CoreHealth{},
	}
	for _, ad := range a.adapters {
		st := ad.Health(ctx)
		// Встроенный распределитель по SNI — не ядро: показываем его, только когда он делит порт.
		if ad.Name() == "sniproxy" && !st.Installed {
			continue
		}
		h.Cores = append(h.Cores, CoreHealth{Name: ad.Name(), HealthStatus: st})
	}
	return h
}

// RestartCores restarts every running core with its current config (after
// a geo database update, or from the dashboard).
func (a *Agent) RestartCores() error {
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	var errs []error
	for _, ad := range a.adapters {
		if r, ok := ad.(interface{ Restart() error }); ok {
			if err := r.Restart(); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", ad.Name(), err))
			}
		}
	}
	return errors.Join(errs...)
}

// RestartCore restarts one core by name (e.g. "xray").
func (a *Agent) RestartCore(name string) error {
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	for _, ad := range a.adapters {
		if ad.Name() == name {
			if r, ok := ad.(interface{ Restart() error }); ok {
				return r.Restart()
			}
		}
	}
	return nil
}
