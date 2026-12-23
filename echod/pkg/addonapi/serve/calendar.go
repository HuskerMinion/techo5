package serve

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Add-on calendar ("calendar1"): the upcoming events from the calendars this device already shows,
// read only. The device says its calendar (CalendarChanged) each time it may have changed; who is
// told, how often, and that a calendar the same as the last sent is not sent again is worked out
// here, so the fake daemon's add-on is told exactly what a device's would be.

// CalendarReader is what the device answers calendar.get with. A Device that is not one answers it
// unavailable.
type CalendarReader interface {
	// Calendar is the upcoming events now; Available false, and nothing else, when the device shows no
	// calendar or has not read it yet.
	Calendar() addonapi.Calendar
}

// calendarEvery is how often the calendar event may go: a change inside it is held and the latest
// sent when it has passed. A variable for tests.
var calendarEvery = addonapi.CalendarEventEvery * time.Second

// calendarGet is calendar.get's answer.
func (s *Server) calendarGet() (any, error) {
	r, ok := s.Device.(CalendarReader)
	if !ok {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device does not say the calendar")
	}
	return r.Calendar(), nil
}

// CalendarChanged is the device's calendar after it may have changed, for the add-ons granted
// calendar.read: at most one each calendarEvery, the latest of that stretch, and none the same as
// the last sent.
func (s *Server) CalendarChanged(c addonapi.Calendar) {
	s.calendar.changed(c, calendarEvery, s.Now, func(v addonapi.Calendar) {
		s.emitWith(addonapi.CapCalendarRead, addonapi.EventCalendar, v)
	})
}

// ForgetCalendar drops the calendar last sent, for a device that stops telling it while no add-on
// is granted calendar.read: the first calendar once one is is sent whatever it is.
func (s *Server) ForgetCalendar() {
	s.calendar.forget()
}
