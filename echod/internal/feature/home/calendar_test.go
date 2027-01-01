package home

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// fakeCalendars is Home Assistant's calendar API: two calendars, one of which fails.
func fakeCalendars(t *testing.T) *atomic.Int32 {
	t.Helper()
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/calendars":
			_, _ = w.Write([]byte(`[{"entity_id":"calendar.family","name":"Family"},{"entity_id":"calendar.work","name":"Work"}]`))
		case r.URL.Path == "/api/calendars/calendar.family":
			reads.Add(1)
			if r.URL.Query().Get("start") == "" || r.URL.Query().Get("end") == "" {
				http.Error(w, "no range", http.StatusBadRequest)
				return
			}
			// The dentist in the device's own zone, as Home Assistant gives times in its own.
			at := func(h int) string { return time.Date(2026, 9, 26, h, 0, 0, 0, time.Local).Format(time.RFC3339) }
			_, _ = w.Write([]byte(`[
				{"start":{"dateTime":"` + at(15) + `"},"end":{"dateTime":"` + at(16) + `"},"summary":"Dentist"},
				{"start":{"date":"2026-09-26"},"end":{"date":"2026-09-27"},"summary":"Birthday"},
				{"start":{"date":"2026-09-29"},"end":{"date":"2026-09-30"},"summary":"Trash day"}]`))
		case r.URL.Path == "/api/calendars/calendar.work":
			http.Error(w, "the login ran out", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	config.Use(filepath.Join(dir, "state.json"))
	was := hass.Path
	hass.Path = filepath.Join(dir, "hass.json")
	t.Cleanup(func() { hass.Path = was })
	if err := hass.Get().Set(srv.URL, "token"); err != nil {
		t.Fatal(err)
	}
	calendar.Lock()
	calendar.list, calendar.listAt, calendar.months, calendar.colors = nil, time.Time{}, nil, nil
	calendar.Unlock()
	return &reads
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	eventuallyWithin(t, 3*time.Second, what, ok)
}

// eventuallyWithin is eventually with its own wait, for what depends on something slower than the
// device, such as a DNS answer.
func eventuallyWithin(t *testing.T, within time.Duration, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(within); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited for %s", what)
}

// Home Assistant's calendars are listed, a month's events are read in the background and kept, one
// calendar failing leaves the other's events, and a day's events are the ones that touch it.
func TestCalendarMonths(t *testing.T) {
	reads := fakeCalendars(t)
	f := Get()
	f.Calendars()
	eventually(t, "the calendar list", func() bool { return len(f.Calendars()) == 2 })

	if ev, ok := f.MonthEvents(time.Date(2026, 9, 15, 0, 0, 0, 0, time.Local)); !ok || ev != nil {
		t.Fatalf("with none chosen: %v, %v", ev, ok)
	}
	if err := f.SetCalendarSources([]string{"calendar.family", " calendar.work ", "calendar.family"}); err != nil {
		t.Fatal(err)
	}
	if got := config.Get().Calendar.Sources; strings.Join(got, ",") != "calendar.family,calendar.work" {
		t.Fatalf("sources %v", got)
	}
	sept := time.Date(2026, 9, 15, 0, 0, 0, 0, time.Local)
	if _, ok := f.MonthEvents(sept); ok {
		t.Fatal("a month not read yet counted as read")
	}
	eventually(t, "September's events", func() bool { ev, ok := f.MonthEvents(sept); return ok && len(ev) == 3 })

	day, ok := f.EventsOn(time.Date(2026, 9, 26, 12, 0, 0, 0, time.Local))
	if !ok || len(day) != 2 || day[0].Summary != "Birthday" || day[1].Summary != "Dentist" {
		t.Errorf("the 26th: %+v", day)
	}
	if day, _ := f.EventsOn(time.Date(2026, 9, 27, 12, 0, 0, 0, time.Local)); len(day) != 0 {
		t.Errorf("the 27th has %+v: an all-day event ends at midnight", day)
	}

	// Kept: asking again does not read again.
	n := reads.Load()
	f.MonthEvents(sept)
	time.Sleep(50 * time.Millisecond)
	if reads.Load() != n {
		t.Error("a month kept a moment ago was read again")
	}

	if err := f.SetCalendarSources([]string{"sensor.nope"}); err == nil {
		t.Error("a non-calendar entity was taken")
	}
}

// With no Home Assistant token, a month is never read, and says why rather than reading on and on
// (techo5#791); a token given later reads it.
func TestCalendarMonthWithNoAccess(t *testing.T) {
	reads := fakeCalendars(t)
	f := Get()
	if err := f.SetCalendarSources([]string{"calendar.family"}); err != nil {
		t.Fatal(err)
	}
	addr := hass.Get().Address()
	if err := hass.Get().Disconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	sept := time.Date(2026, 9, 15, 0, 0, 0, 0, time.Local)
	if f.CalendarReadable() {
		t.Error("readable with no token and no link")
	}
	if ev, ok, why := f.MonthRead(sept); ok || ev != nil || why != CalendarNoAccess {
		t.Fatalf("with no token: %v, %v, %v", ev, ok, why)
	}
	time.Sleep(50 * time.Millisecond)
	if n := reads.Load(); n != 0 {
		t.Errorf("read %d times with no token", n)
	}

	if err := hass.Get().Set(addr, "token"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "September's events once there is a token", func() bool {
		ev, ok, why := f.MonthRead(sept)
		return ok && len(ev) == 3 && why == CalendarFine
	})
}

// Every calendar refusing - a token Home Assistant no longer takes - leaves the month failed, not
// reading forever; one calendar of two failing still shows the other's events.
func TestCalendarMonthAllFailed(t *testing.T) {
	fakeCalendars(t)
	f := Get()
	sept := time.Date(2026, 9, 15, 0, 0, 0, 0, time.Local)

	if err := f.SetCalendarSources([]string{"calendar.work", "calendar.gone"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, why := f.MonthRead(sept); ok || why != CalendarFine {
		t.Fatalf("before the first read: %v, %v", ok, why)
	}
	eventually(t, "the failed state", func() bool {
		ev, ok, why := f.MonthRead(sept)
		return !ok && ev == nil && why == CalendarFailed
	})

	if err := f.SetCalendarSources([]string{"calendar.family", "calendar.work"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the family calendar's events", func() bool {
		ev, ok, why := f.MonthRead(sept)
		return ok && len(ev) == 3 && why == CalendarFine
	})
}

// A token Home Assistant refuses (401) on every calendar is the failed state too.
func TestCalendarMonthRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "401: Unauthorized", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	fakeCalendars(t)
	if err := hass.Get().Set(srv.URL, "token"); err != nil {
		t.Fatal(err)
	}
	f := Get()
	if err := f.SetCalendarSources([]string{"calendar.family"}); err != nil {
		t.Fatal(err)
	}
	sept := time.Date(2026, 9, 15, 0, 0, 0, 0, time.Local)
	eventually(t, "the failed state", func() bool {
		_, ok, why := f.MonthRead(sept)
		return !ok && why == CalendarFailed
	})
}
