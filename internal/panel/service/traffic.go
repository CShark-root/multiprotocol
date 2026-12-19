package service

import (
	"context"
	"maps"
	"time"

	"panel/internal/panel/store"
)

const TrafficSettingsKey = "traffic"

type TrafficSettings struct {
	Detailed bool `json:"detailed"`
}

type UserRate struct {
	UpBps   int64 `json:"upBps"`
	DownBps int64 `json:"downBps"`
}

func TrafficSettingsOf(ctx context.Context, st *store.Store) TrafficSettings {
	var settings TrafficSettings
	st.GetSetting(ctx, TrafficSettingsKey, &settings)
	return settings
}

func (s *Syncer) SetDetailedTraffic(enabled bool) { s.detailEnabled.Store(enabled) }

// Config sync and partially successful polls can drain core counters between
// timer ticks. Keep those bytes for the next measurement, separate from billing.
func (s *Syncer) sampleRates(amounts map[int64]store.TrafficAmount, now time.Time, publish bool) {
	if publish && len(s.ratePending) == 0 {
		s.updateRates(amounts, now)
		return
	}
	if s.ratePending == nil {
		s.ratePending = make(map[int64]store.TrafficAmount, len(amounts))
	}
	for id, amount := range amounts {
		total := s.ratePending[id]
		total.Up += amount.Up
		total.Down += amount.Down
		s.ratePending[id] = total
	}
	if publish {
		s.updateRates(s.ratePending, now)
		s.ratePending = nil
	}
}

func (s *Syncer) updateRates(amounts map[int64]store.TrafficAmount, now time.Time) {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	seconds := now.Sub(s.lastSampleAt).Seconds()
	s.lastSampleAt = now
	s.lastRateAt = now
	rates := make(map[int64]UserRate, len(amounts))
	if seconds > 0 && seconds < 5*60 {
		for id, amount := range amounts {
			rates[id] = UserRate{UpBps: int64(float64(amount.Up) / seconds), DownBps: int64(float64(amount.Down) / seconds)}
		}
	}
	s.rates = rates
}

func (s *Syncer) Rates() map[int64]UserRate {
	s.rateMu.RLock()
	var rates map[int64]UserRate
	if s.now == nil || s.lastRateAt.IsZero() || s.now().Sub(s.lastRateAt) <= 15*time.Second {
		rates = maps.Clone(s.rates)
	}
	s.rateMu.RUnlock()
	if rates == nil {
		rates = make(map[int64]UserRate)
	}
	if s.nodes != nil {
		for id, rate := range s.nodes.Rates() {
			total := rates[id]
			total.UpBps += rate.UpBps
			total.DownBps += rate.DownBps
			rates[id] = total
		}
	}
	return rates
}
