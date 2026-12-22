package serve

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type calendarDevice struct {
	*fakeDevice
	cal addonapi.Calendar
}

func (d calendarDevice) Calendar() addonapi.Calendar { return d.cal }

func sampleCalendar(title string) addonapi.Calendar {
	return addonapi.Calendar{
		Available: true,
		Until:     "2027-01-03T10:00:00-06:00",
		Events: []addonapi.CalendarEvent{
			{Title: title, Start: "2026-12-20T14:00:00-06:00", End: "2026-12-20T15:00:00-06:00"},
		},
	}
}

// calendar.get needs calendar.read, and the calendar event goes only to an add-on granted it.
func TestCalendarNeedsItsCapability(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapTimers))
	r.s.Device = calendarDevice{fakeDevice: r.d, cal: sampleCalendar("Dentist")}
	c := r.dial()
	if _, err := c.CalendarGet(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Errorf("calendar.get: %v", err)
	}
	r.s.CalendarChanged(sampleCalendar("Dentist"))
	noEvent(t, c, addonapi.EventCalendar, 30*time.Millisecond)
}

// A device that does not say the calendar answers unavailable.
func TestCalendarUnavailableWithoutAReader(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapCalendarRead))
	c := r.dial()
	if _, err := c.CalendarGet(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Errorf("calendar.get: %v", err)
	}
}

// calendar.get answers what the device has, and none says only available false.
func TestCalendarGet(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapCalendarRead))
	r.s.Device = calendarDevice{fakeDevice: r.d, cal: sampleCalendar("Dentist")}
	c := r.dial()
	got, err := c.CalendarGet(ctx(t))
	if err != nil || !got.Available || len(got.Events) != 1 || got.Events[0].Title != "Dentist" {
		t.Fatalf("calendar.get: %+v %v", got, err)
	}
	r.s.Device = calendarDevice{fakeDevice: r.d}
	var raw json.RawMessage
	if err := c.Call(ctx(t), addonapi.OpCalendarGet, addonapi.None{}, &raw); err != nil || strings.TrimSpace(string(raw)) != `{"available":false}` {
		t.Errorf("without a calendar: %s %v", raw, err)
	}
}

// The calendar event is sent at once the first time, a change inside the pause is held and the
// latest of them sent when it is over, and the same calendar again is not sent.
func TestCalendarEventIsCoalesced(t *testing.T) {
	old := calendarEvery
	calendarEvery = 150 * time.Millisecond
	defer func() { calendarEvery = old }()
	r := newRig(t, voiceGrant(addonapi.CapCalendarRead))
	c := r.dial()
	start := time.Now()
	r.s.CalendarChanged(sampleCalendar("First"))
	var cal addonapi.Calendar
	if err := nextEvent(t, c, addonapi.EventCalendar).Decode(&cal); err != nil || len(cal.Events) != 1 || cal.Events[0].Title != "First" {
		t.Fatalf("first: %+v %v", cal, err)
	}
	r.s.CalendarChanged(sampleCalendar("First")) // the same: nothing
	r.s.CalendarChanged(sampleCalendar("Second"))
	r.s.CalendarChanged(sampleCalendar("Third"))
	if err := nextEvent(t, c, addonapi.EventCalendar).Decode(&cal); err != nil || len(cal.Events) != 1 || cal.Events[0].Title != "Third" {
		t.Fatalf("held: %+v %v", cal, err)
	}
	if time.Since(start) < 120*time.Millisecond {
		t.Errorf("the held calendar was sent after %v", time.Since(start))
	}
	noEvent(t, c, addonapi.EventCalendar, 250*time.Millisecond)

	// Forgotten, the same calendar is sent again.
	r.s.ForgetCalendar()
	r.s.CalendarChanged(sampleCalendar("Third"))
	if err := nextEvent(t, c, addonapi.EventCalendar).Decode(&cal); err != nil || len(cal.Events) != 1 || cal.Events[0].Title != "Third" {
		t.Errorf("after forgetting: %+v %v", cal, err)
	}
}
