package api

import (
	"testing"
	"time"
	_ "time/tzdata"

	"panel/internal/panel/store"
)

func TestDailyMinuteWindow(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for clock, oldest := range map[string]string{
		"2026-03-30 00:20": "2026-03-22",
		"2026-03-30 00:59": "2026-03-23",
		"2026-10-26 23:20": "2026-10-20",
		"2026-12-24 13:15": "2026-12-17",
	} {
		now, err := time.ParseInLocation("2006-01-02 15:04", clock, loc)
		if err != nil {
			t.Fatal(err)
		}
		first := time.Date(now.Year(), now.Month(), now.Day()-9, 0, 0, 0, 0, loc)
		for _, row := range fillDays(nil, first, 10, now) {
			if row.InMinuteWindow != (row.Day >= oldest) {
				t.Errorf("%s: wrong availability on %s, expected cutoff %s", clock, row.Day, oldest)
			}
		}
	}
}

func TestFillMinutesClockChanges(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for day, hours := range map[string]int{"2026-03-29": 23, "2026-10-25": 25, "2026-10-26": 24} {
		first, err := time.ParseInLocation(time.DateOnly, day, loc)
		if err != nil {
			t.Fatal(err)
		}
		end := first.AddDate(0, 0, 1)
		rows := []store.MinuteTraffic{{Minute: first.Unix(), Up: 1}, {Minute: end.Unix() - 60, Down: 2}, {Minute: end.Unix(), Down: 3}}
		got := fillMinutes(rows, first, end)
		if len(got) != hours*60 || got[0].Up != 1 || got[len(got)-1].Down != 2 || got[1].Minute != first.Unix()+60 {
			t.Errorf("%s: wrong bucket boundaries (%d points)", day, len(got))
		}
		for _, point := range got {
			instant := time.Unix(point.Minute, 0)
			wall := instant.UTC().Add(time.Duration(point.Offset) * time.Minute)
			if wall.Format(time.DateTime) != instant.In(loc).Format(time.DateTime) || wall.Format(time.DateOnly) != day {
				t.Fatalf("%s: wrong server offset for %v", day, point)
			}
		}
	}
}
