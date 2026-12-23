package addonhost

import (
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Add-on calendar ("calendar1") on this device: upcoming events from the calendars this device
// already shows, read only. The calendar event follows home's Changed, skipping work unless home's
// calendar changed or a minute has passed since the last look, and the server holds events to one a
// minute and drops one the same as the last sent.

// calendarLookEvery is how often the calendar is looked at with nothing on the device changing.
const calendarLookEvery = 5 * time.Minute

// startCalendar has the add-ons granted calendar.read told when the device's calendar changes.
func (h *Host) startCalendar() {
	var (
		mu      sync.Mutex
		lastVer uint64
		lastAt  time.Time
		// sending holds one read and send of the calendar together: two at once could end with the older one sent last.
		sending sync.Mutex
	)
	look := func() {
		if !h.granted(addonapi.CapCalendarRead) {
			mu.Lock()
			lastVer = 0
			lastAt = time.Time{}
			mu.Unlock()
			// Untold, so the calendar last sent may be stale by the time one is granted: sent whatever it is.
			h.srv.ForgetCalendar()
			return
		}
		ver := home.Get().CalendarVersion()
		now := time.Now()
		mu.Lock()
		if !lastAt.IsZero() && ver == lastVer && now.Sub(lastAt) < addonapi.CalendarEventEvery*time.Second {
			mu.Unlock()
			return
		}
		lastVer = ver
		lastAt = now
		mu.Unlock()
		// Not on home's goroutine: it must not block.
		safe.Go("add-on calendar", func() {
			sending.Lock()
			defer sending.Unlock()
			h.srv.CalendarChanged(h.dev.Calendar())
		})
	}
	home.Get().Changed.Listen(func(struct{}) { look() })
	// And every few minutes, for a device where nothing else asks for the calendar (a Dot, or a clock
	// with no calendar on it): looking is what has a stale month read again.
	safe.Go("add-on calendar look", func() {
		for range time.Tick(calendarLookEvery) {
			look()
		}
	})
}

// Calendar is the upcoming events now (serve.CalendarReader).
func (d *device) Calendar() addonapi.Calendar {
	now := time.Now()
	events, more, ok := home.Get().CalendarUpcoming(now, addonapi.CalendarDays, addonapi.MaxCalendarEvents)
	return calendarReport(events, more, ok, now, addonapi.CalendarDays)
}

var _ serve.CalendarReader = (*device)(nil)

// calendarReport is the upcoming events as add-ons are told them: only each event's title and time,
// never a calendar's name, entity ID, feed address, description, location or color.
func calendarReport(events []hass.Event, more, ok bool, now time.Time, days int) addonapi.Calendar {
	if !ok {
		return addonapi.Calendar{}
	}
	loc := now.Location()
	cal := addonapi.Calendar{
		Available: true,
		Until:     home.UpcomingUntil(now, days).Format(time.RFC3339),
		More:      more,
	}
	for _, e := range events {
		ev := addonapi.CalendarEvent{Title: e.Summary}
		if e.AllDay {
			start := e.Start.In(loc)
			end := e.End.In(loc)
			if !end.After(start) {
				end = time.Date(start.Year(), start.Month(), start.Day()+1, 0, 0, 0, 0, loc)
			}
			ev.Start = start.Format("2006-01-02")
			ev.End = end.Format("2006-01-02")
			ev.AllDay = true
		} else {
			end := e.End
			if end.IsZero() {
				end = e.Start
			}
			ev.Start = e.Start.In(loc).Format(time.RFC3339)
			ev.End = end.In(loc).Format(time.RFC3339)
		}
		cal.Events = append(cal.Events, ev)
	}
	return cal
}
