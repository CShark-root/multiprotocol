package agent

import "testing"

func TestCPUTime(t *testing.T) {
	start := cpuTimes{10, 0, 0, 50}
	got := cpuTimes{20, 1, 5, 120, 7, 1, 1, 5}.usage(start)
	if got == nil || *got != 18 {
		t.Fatal(got)
	}
	if start.usage(start) != nil || (cpuTimes{}).usage(start) != nil {
		t.Fatal("invalid baseline")
	}
}
