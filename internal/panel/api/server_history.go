package api

import (
	"net/http"
	"strconv"
	"time"
)

// Allowlisted windows bound the query and keep each chart at <= 180 bins.
var historyPeriods = map[string]struct{ minutes, step int64 }{
	"1h": {60, 1}, "6h": {360, 3}, "24h": {1440, 10}, "7d": {10080, 60}, "30d": {43200, 240},
}

func (s *server) serverHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, err := strconv.ParseInt(q.Get("node"), 10, 64)
	period, ok := historyPeriods[q.Get("period")]
	if err != nil || id < 0 || !ok {
		writeError(w, http.StatusBadRequest, "bad_window", "expected node ID and period 1h, 6h, 24h, 7d or 30d")
		return
	}
	if id > 0 {
		if _, err := s.Store.GetNode(r.Context(), id); err != nil {
			s.handleError(w, r, err)
			return
		}
	}
	end := (time.Now().Unix()/60 + 1) * 60
	from := end - period.minutes*60
	if q.Get("metric") == "uptime" {
		report, err := s.Store.UptimeHistory(r.Context(), id, from, end)
		if err != nil {
			s.handleError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, report)
		return
	}
	step := period.step * 60
	rows, err := s.Store.ServerHistory(r.Context(), id, from, end, step)
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "end": end, "step": step, "buckets": rows})
}
