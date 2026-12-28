package localdns

import (
	"strings"
	"sync"
	"time"
)

type QueryRecord struct {
	At     int64  `json:"at"`
	Domain string `json:"domain"`
	Reason string `json:"reason"`
}
type queryJournal struct {
	sync.Mutex
	entries []QueryRecord
}

func (j *queryJournal) record(name, reason string) {
	j.Lock()
	defer j.Unlock()
	if len(j.entries) == 100 {
		copy(j.entries, j.entries[1:])
		j.entries = j.entries[:99]
	}
	j.entries = append(j.entries, QueryRecord{time.Now().Unix(), strings.TrimSuffix(name, "."), reason})
}
func (j *queryJournal) snapshot() []QueryRecord {
	j.Lock()
	defer j.Unlock()
	var rows []QueryRecord
	for i := len(j.entries) - 1; i >= 0; i-- {
		rows = append(rows, j.entries[i])
	}
	return rows
}
func (s *Server) Inspect(name string) string {
	r := s.state.Load()
	if r == nil {
		return "inactive"
	}
	return r.reason(name)
}

type dayCounts struct {
	Queries  uint64 `json:"queries"`
	Blocked  uint64 `json:"blocked"`
	Hits     uint64 `json:"hits"`
	Failures uint64 `json:"failures"`
}
type dailyStats struct {
	sync.Mutex
	minutes [1440]struct {
		minute int64
		dayCounts
	}
}

func (d *dailyStats) record(now time.Time, result string) {
	d.Lock()
	defer d.Unlock()
	minute := now.Unix() / 60
	row := &d.minutes[minute%1440]
	if row.minute != minute {
		row.minute = minute
		row.dayCounts = dayCounts{}
	}
	row.Queries++
	switch result {
	case "deny", "ads", "tif", "custom", "geo":
		row.Blocked++
	case "cache", "stale":
		row.Hits++
	case "error":
		row.Failures++
	}
}
func (d *dailyStats) total(now time.Time) (out dayCounts) {
	d.Lock()
	defer d.Unlock()
	minute := now.Unix() / 60
	for i := range d.minutes {
		row := &d.minutes[i]
		if row.minute <= minute-1440 || row.minute > minute {
			continue
		}
		out.Queries += row.Queries
		out.Blocked += row.Blocked
		out.Hits += row.Hits
		out.Failures += row.Failures
	}
	return
}
