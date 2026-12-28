package service

import (
	"context"
	"time"

	"panel/internal/agent"
	"panel/internal/panel/store"
)

func usagePercentage(total, free uint64) *float64 {
	if total == 0 || free > total {
		return nil
	}
	pct := 100 * float64(total-free) / float64(total)
	return &pct
}

func serverSample(id int64, sys agent.SystemInfo) store.ServerSample {
	sample := store.ServerSample{NodeID: id, Uptime: max(sys.UptimeSeconds, 0)}
	if sys.CPUPercent != nil && *sys.CPUPercent >= 0 && *sys.CPUPercent <= 100 {
		sample.CPU = sys.CPUPercent
	}
	sample.Memory = usagePercentage(sys.MemTotal, sys.MemAvailable)
	sample.Disk = usagePercentage(sys.DiskTotal, sys.DiskFree)
	if sys.CPUs > 0 && sys.Load1 >= 0 && sys.MemTotal > 0 {
		load := sys.Load1 * 100 / float64(sys.CPUs)
		sample.Load = &load
	}
	if sys.NetIface != "" && sys.NetRxBps >= 0 && sys.NetTxBps >= 0 {
		sample.RX = &sys.NetRxBps
		sample.TX = &sys.NetTxBps
	}
	return sample
}

// Sample the last sync once. Repeating stale snapshots would hide outages.
func (n *Nodes) collectServerHistory(ctx context.Context, local bool, previous time.Time) time.Time {
	var samples []store.ServerSample
	if local {
		sys := agent.SystemSnapshot()
		if sys.MemTotal > 0 || sys.DiskTotal > 0 || sys.UptimeSeconds > 0 || sys.NetIface != "" {
			sample := serverSample(0, sys)
			if previous.IsZero() {
				sample.RX = nil
				sample.TX = nil
			} // need a baseline for interface counters
			samples = append(samples, sample)
		}
	}
	n.mu.Lock()
	now := n.now()
	for id, s := range n.states {
		if !s.seen.After(previous) || now.Sub(s.seen) > time.Minute {
			continue
		}
		samples = append(samples, serverSample(id, s.health.System))
	}
	n.mu.Unlock()
	if err := n.store.SaveServerSamples(ctx, now, samples); err != nil && ctx.Err() == nil {
		n.log.Warn("save server history", "err", err)
	}
	return now
}

func (n *Nodes) RunServerHistory(ctx context.Context, local bool) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var previous time.Time
	for {
		previous = n.collectServerHistory(ctx, local, previous)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
