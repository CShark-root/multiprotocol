package api

import (
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"panel/internal/agent"
	"panel/internal/panel/compile"
	"panel/internal/panel/service"
	"panel/internal/panel/store"
)

type onlineDTO struct {
	UserID      int64    `json:"userId"`
	IPs         []string `json:"ips"`
	Connections int      `json:"connections"`
	UpBps       int64    `json:"upBps"`
	DownBps     int64    `json:"downBps"`
}

// onlineCache keeps the cores from being asked more than once every few
// seconds when several panel tabs poll at the same time.
type onlineCache struct {
	mu      sync.Mutex
	at      time.Time
	list    []onlineDTO
	partial bool
}

const onlineTTL = 3 * time.Second

func (s *server) online(w http.ResponseWriter, r *http.Request) {
	list, partial := s.onlineNow(r)
	// Legacy clients expect a bare array. Do not expose core errors or IPs
	// from diagnostics in the status field.
	if r.URL.Query().Get("status") == "1" {
		writeJSON(w, http.StatusOK, map[string]any{"entries": list, "partial": partial})
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// onlineNow returns who is connected right now. A core that fails to answer
// is logged and skipped, so one broken core does not hide the others.
func (s *server) onlineNow(r *http.Request) ([]onlineDTO, bool) {
	if s.Agent == nil && s.Nodes == nil {
		return []onlineDTO{}, false
	}
	c := s.onlineCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) < onlineTTL && c.list != nil {
		s.applyOnlineRates(c.list)
		return slices.Clone(c.list), c.partial
	}
	var m map[string]agent.OnlineEntry
	var err error
	if s.Agent != nil {
		m, err = s.Agent.Online(r.Context())
	}
	m, remotePartial := service.MergeOnlineStatus(m, s.Nodes)
	if err != nil {
		s.Logger.Warn("online users", "err", err)
	}
	c.list, c.at, c.partial = toOnlineDTO(m), time.Now(), err != nil || remotePartial
	s.applyOnlineRates(c.list)
	return slices.Clone(c.list), c.partial
}

func (s *server) applyOnlineRates(list []onlineDTO) {
	if s.Syncer == nil {
		return
	}
	rates := s.Syncer.Rates()
	for i := range list {
		rate := rates[list[i].UserID]
		list[i].UpBps, list[i].DownBps = rate.UpBps, rate.DownBps
	}
}

func toOnlineDTO(m map[string]agent.OnlineEntry) []onlineDTO {
	out := make([]onlineDTO, 0, len(m))
	for email, e := range m {
		id, ok := compile.UserIDFromEmail(email)
		if !ok {
			continue
		}
		ips := e.IPs
		if ips == nil {
			ips = []string{}
		}
		out = append(out, onlineDTO{UserID: id, IPs: ips, Connections: max(e.Connections, len(ips))})
	}
	return out
}

func (s *server) trafficStats(w http.ResponseWriter, r *http.Request) {
	s.writeDaily(w, r, 0)
}

func (s *server) trafficMinutes(w http.ResponseWriter, r *http.Request) {
	s.writeMinutes(w, r, 0)
}

func (s *server) userTraffic(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := s.Users.Get(r.Context(), id); err != nil {
		s.handleError(w, r, err)
		return
	}
	s.writeDaily(w, r, id)
}

func (s *server) userTrafficMinutes(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := s.Users.Get(r.Context(), id); err != nil {
		s.handleError(w, r, err)
		return
	}
	s.writeMinutes(w, r, id)
}

// A 168-hour window may reach an eighth prior calendar date across a DST change.
func minuteCutoff(now time.Time) time.Time {
	return now.Truncate(time.Minute).Add(time.Minute - 7*24*time.Hour)
}

func (s *server) writeMinutes(w http.ResponseWriter, r *http.Request, id int64) {
	if !service.TrafficSettingsOf(r.Context(), s.Store).Detailed {
		writeJSON(w, http.StatusOK, []store.MinuteTraffic{})
		return
	}
	now := s.Users.Now().Local()
	end := now.Truncate(time.Minute).Add(time.Minute)
	first := end.Add(-24 * time.Hour)
	if day := r.URL.Query().Get("day"); day != "" {
		var err error
		first, err = time.ParseInLocation(time.DateOnly, day, now.Location())
		if err != nil || first.After(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())) {
			writeError(w, http.StatusBadRequest, "bad_day", "day must be YYYY-MM-DD and not in the future")
			return
		}
		// Avoid plotting future minutes and minutes lost to rolling retention as zeros.
		cutoff := minuteCutoff(now)
		if midnight := first.AddDate(0, 0, 1); midnight.Before(end) {
			end = midnight
		}
		if first.Before(cutoff) {
			first = cutoff
		}
		if !first.Before(end) {
			writeJSON(w, http.StatusOK, []store.MinuteTraffic{})
			return
		}
	}
	rows, err := s.Store.TrafficByMinute(r.Context(), id, first.Unix(), end.Unix())
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, fillMinutes(rows, first, end))
}

// Keep absolute timestamps for ordering. The server offset in minutes can
// change within one day, including during an hour repeated at the DST boundary.
type chartMinute struct {
	store.MinuteTraffic
	Offset int `json:"offset"`
}

func fillMinutes(rows []store.MinuteTraffic, first, end time.Time) []chartMinute {
	out := make([]chartMinute, end.Sub(first)/time.Minute)
	for i := range out {
		at := first.Add(time.Duration(i) * time.Minute)
		_, seconds := at.Zone()
		out[i].Minute = at.Unix()
		out[i].Offset = seconds / 60
	}
	for _, row := range rows {
		offset := row.Minute - first.Unix()
		if offset >= 0 && offset%60 == 0 && offset/60 < int64(len(out)) {
			out[offset/60].MinuteTraffic = row
		}
	}
	return out
}

// a chart has no gaps. ?days= picks the window (1-366, default 30).
func (s *server) writeDaily(w http.ResponseWriter, r *http.Request, userID int64) {
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 366 {
			writeError(w, http.StatusBadRequest, "bad_days", "days must be 1-366")
			return
		}
		days = n
	}
	now := s.Users.Now().Local()
	first := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -(days - 1))
	rows, err := s.Store.TrafficByDay(r.Context(), userID, first.Format(time.DateOnly))
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, fillDays(rows, first, days, now))
}

type chartDay struct {
	store.DayTraffic
	InMinuteWindow bool `json:"inMinuteWindow"`
}

func fillDays(rows []store.DayTraffic, first time.Time, days int, now time.Time) []chartDay {
	by := make(map[string]int64, len(rows))
	for _, d := range rows {
		by[d.Day] = d.Bytes
	}
	oldest := minuteCutoff(now).Format(time.DateOnly)
	out := make([]chartDay, days)
	for i := range out {
		day := first.AddDate(0, 0, i).Format(time.DateOnly)
		out[i] = chartDay{DayTraffic: store.DayTraffic{Day: day, Bytes: by[day]}, InMinuteWindow: day >= oldest}
	}
	return out
}

type extendDTO struct {
	Days int `json:"days"`
}

func (s *server) extendUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in extendDTO
	if !decodeJSON(w, r, &in) {
		return
	}
	u, err := s.Users.Extend(r.Context(), adminFrom(r.Context()).ID, id, in.Days)
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.toUserDTO(u))
}

func (s *server) resetUserTraffic(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	u, err := s.Users.ResetTraffic(r.Context(), adminFrom(r.Context()).ID, id)
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.toUserDTO(u))
}
