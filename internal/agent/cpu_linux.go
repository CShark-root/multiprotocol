package agent

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// /proc/stat includes guest time in user/nice already. I/O wait and
// hypervisor steal are elapsed time, not work executed by this VPS.
type cpuTimes [8]uint64

func (now cpuTimes) usage(prev cpuTimes) *float64 {
	var total, busy uint64
	for i, v := range now {
		if v < prev[i] {
			return nil
		}
		delta := v - prev[i]
		total += delta
		if i != 3 && i != 4 && i != 7 {
			busy += delta
		}
	}
	if total == 0 {
		return nil
	}
	pct := 100 * float64(busy) / float64(total)
	return &pct
}

var cpuSample struct {
	sync.Mutex
	at       time.Time
	counters cpuTimes
	value    *float64
}

func cpuPercent() *float64 {
	cpuSample.Lock()
	defer cpuSample.Unlock()
	now := time.Now()
	if now.Sub(cpuSample.at) < time.Second {
		return cpuSample.value
	}
	f, err := os.Open("/proc/stat")
	if err != nil {
		return nil
	}
	defer f.Close()
	var times cpuTimes
	if _, err := fmt.Fscanf(f, "cpu %d %d %d %d %d %d %d %d", &times[0], &times[1], &times[2], &times[3], &times[4], &times[5], &times[6], &times[7]); err != nil {
		return nil
	}
	if !cpuSample.at.IsZero() {
		cpuSample.value = times.usage(cpuSample.counters)
	}
	cpuSample.at, cpuSample.counters = now, times
	return cpuSample.value
}
