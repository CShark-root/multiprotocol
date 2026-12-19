package api

import (
	"testing"
	"time"
	_ "time/tzdata"

	"panel/internal/panel/store"
)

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
	}
}
