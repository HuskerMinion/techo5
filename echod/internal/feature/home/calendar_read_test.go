package home

import (
	"fmt"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

func TestChooseUpcomingTiming(t *testing.T) {
	loc := time.FixedZone("MST", -7*3600)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, loc)
	at := func(day, hour, min int) time.Time {
		return time.Date(2026, 12, day, hour, min, 0, 0, loc)
	}
	day := func(y int, m time.Month, d int) time.Time {
		return time.Date(y, m, d, 0, 0, 0, 0, loc)
	}

	events := []hass.Event{
		// Over: ended before now.
		{Calendar: "calendar.a", Summary: "Ended", Start: at(21, 8, 0), End: at(21, 9, 0)},
		// Over: ends exactly at now.
		{Calendar: "calendar.a", Summary: "ExactEnd", Start: at(21, 9, 0), End: at(21, 10, 0)},
		// Zero-length before now: over.
		{Calendar: "calendar.a", Summary: "ZeroPast", Start: at(21, 9, 59), End: at(21, 9, 59)},
		// Zero-length at now: not over yet.
		{Calendar: "calendar.a", Summary: "ZeroNow", Start: at(21, 10, 0), End: at(21, 10, 0)},
		// Running now.
		{Calendar: "calendar.a", Summary: "Running", Start: at(21, 9, 30), End: at(21, 10, 30)},
		// All-day yesterday (exclusive end is today midnight): over.
		{Calendar: "calendar.a", Summary: "AllDayYesterday", Start: day(2026, 12, 20), End: day(2026, 12, 21), AllDay: true},
		// All-day today (exclusive end is tomorrow midnight): kept.
		{Calendar: "calendar.a", Summary: "AllDayToday", Start: day(2026, 12, 21), End: day(2026, 12, 22), AllDay: true},
		// All-day today with End == Start (missing/degenerate end): still today, kept.
		{Calendar: "calendar.a", Summary: "AllDayDegenerate", Start: day(2026, 12, 21), End: day(2026, 12, 21), AllDay: true},
		// Future inside 14 days.
		{Calendar: "calendar.a", Summary: "Future", Start: at(25, 14, 0), End: at(25, 15, 0)},
		// Exactly at until (now + 14 days): outside [now, until).
		{Calendar: "calendar.a", Summary: "AtUntil", Start: time.Date(2027, 1, 4, 10, 0, 0, 0, loc), End: time.Date(2027, 1, 4, 11, 0, 0, 0, loc)},
	}

	got, more := chooseUpcoming([][]hass.Event{events}, nil, now, 14, 50)
	if more {
		t.Fatalf("more = true, want false")
	}
	want := []string{"AllDayToday", "AllDayDegenerate", "Running", "ZeroNow", "Future"}
	if len(got) != len(want) {
		var names []string
		for _, e := range got {
			names = append(names, e.Summary)
		}
		t.Fatalf("got %v, want %v", names, want)
	}
	for i, w := range want {
		if got[i].Summary != w {
			t.Errorf("got[%d] = %q, want %q", i, got[i].Summary, w)
		}
	}

	// Exactly at local midnight ending an all-day event's last day: it is over.
	midnight := day(2026, 12, 22)
	allDay := []hass.Event{{Calendar: "calendar.a", Summary: "Yesterday", Start: day(2026, 12, 21), End: day(2026, 12, 22), AllDay: true}}
	if got, _ := chooseUpcoming([][]hass.Event{allDay}, nil, midnight, 14, 50); len(got) != 0 {
		t.Errorf("all-day at midnight ending its last day: got %d events, want 0", len(got))
	}
}

func TestChooseUpcomingMonthTurnAndHiddenAndCap(t *testing.T) {
	loc := time.FixedZone("MST", -7*3600)
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, loc)

	// An event crossing the turn of the month appears in both December and January.
	trip := hass.Event{
		Calendar: "calendar.family",
		Summary:  "New Year Trip",
		Start:    time.Date(2026, 12, 31, 0, 0, 0, 0, loc),
		End:      time.Date(2027, 1, 3, 0, 0, 0, 0, loc),
		AllDay:   true,
	}
	hiddenOnly := hass.Event{
		Calendar: "calendar.hidden",
		Summary:  "Hidden",
		Start:    time.Date(2026, 12, 31, 12, 0, 0, 0, loc),
		End:      time.Date(2026, 12, 31, 13, 0, 0, 0, loc),
	}
	hiddenButAlsoShown := hass.Event{
		Calendar: "calendar.hidden",
		Also:     []string{"calendar.family"},
		Summary:  "Shared",
		Start:    time.Date(2027, 1, 1, 15, 0, 0, 0, loc),
		End:      time.Date(2027, 1, 1, 16, 0, 0, 0, loc),
	}

	dec := []hass.Event{trip, hiddenOnly}
	jan := []hass.Event{trip, hiddenButAlsoShown}
	got, more := chooseUpcoming([][]hass.Event{dec, jan}, []string{"calendar.hidden"}, now, 14, 50)
	if more {
		t.Fatalf("more = true, want false")
	}
	want := []string{"New Year Trip", "Shared"}
	if len(got) != len(want) || got[0].Summary != want[0] || got[1].Summary != want[1] {
		t.Fatalf("got %+v, want %v", got, want)
	}

	// Cap and more flag.
	var many []hass.Event
	for i := range 5 {
		many = append(many, hass.Event{
			Calendar: "calendar.family",
			Summary:  fmt.Sprintf("E%d", i),
			Start:    now.Add(time.Duration(i+1) * time.Hour),
			End:      now.Add(time.Duration(i+2) * time.Hour),
		})
	}
	capped, more := chooseUpcoming([][]hass.Event{many}, nil, now, 14, 3)
	if !more || len(capped) != 3 {
		t.Fatalf("capped: len=%d more=%v, want 3 true", len(capped), more)
	}
	if capped[0].Summary != "E0" || capped[2].Summary != "E2" {
		t.Errorf("capped order: %q .. %q", capped[0].Summary, capped[2].Summary)
	}
}

// The stretch ends at a midnight, the same all day, so a look a minute later says the same calendar.
func TestUpcomingUntilHoldsAllDay(t *testing.T) {
	morning := time.Date(2026, 12, 21, 0, 0, 1, 0, time.Local)
	night := time.Date(2026, 12, 21, 23, 59, 59, 0, time.Local)
	want := time.Date(2027, 1, 4, 0, 0, 0, 0, time.Local)
	for _, now := range []time.Time{morning, night} {
		if got := UpcomingUntil(now, 14); !got.Equal(want) {
			t.Errorf("at %v: %v, want %v", now, got, want)
		}
	}
}
