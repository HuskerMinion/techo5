package addonapi

import "context"

// Add-on calendar ("calendar1"): an add-on with the calendar.read capability reads the upcoming
// events from the calendars this device already shows, with or without Home Assistant. It is read
// only and gives only each event's title and time: never a calendar's name, entity ID, feed
// address, description, location or color.

// LevelCalendar1 is the catalog requires level for reading the calendar (calendar.get).
const LevelCalendar1 = "calendar1"

// CapCalendarRead lets an add-on read the titles and times of upcoming events on the calendars
// this device shows: calendar.get, and the calendar event each time they change. An ordinary line
// on the consent screen.
const CapCalendarRead = "calendar.read"

// OpCalendarGet is calendar.get's op: the upcoming events now.
const OpCalendarGet = "calendar.get"

// EventCalendar (calendar.read) is the calendar again, all of it, after the device's calendar
// changed. At most about one is sent each CalendarEventEvery seconds, and one the same as the last
// is not sent again.
const EventCalendar = "calendar"

// CalendarEventEvery is the fewest seconds between two calendar events.
const CalendarEventEvery = 60

// MaxCalendarEvents is the most events calendar.get and the calendar event carry; More is true when
// more were left out. CalendarDays is how many days ahead they cover.
const (
	MaxCalendarEvents = 50
	CalendarDays      = 14
)

// CalendarEvent is one event from the calendars this device shows. For a timed event, Start and
// End are RFC 3339 in the device's time zone. For an all-day event (AllDay true), Start and End
// are dates ("2006-01-02"), with End the day after the last day (as in iCalendar and Home
// Assistant).
type CalendarEvent struct {
	Title  string `json:"title,omitempty"`
	Start  string `json:"start"`
	End    string `json:"end"`
	AllDay bool   `json:"all_day,omitempty"`
}

// Calendar is calendar.get's answer and a calendar event's data. Available is false, with nothing
// else, when the device shows no calendar or has not read it yet. Available true with no Events
// means nothing is coming up within the next CalendarDays days. Until is the end of the stretch
// covered (RFC 3339): the local midnight ending the last of CalendarDays days, today the first. Events are those not yet over now that begin before Until, earliest first, at
// most MaxCalendarEvents; More is true when some were left out.
type Calendar struct {
	Available bool            `json:"available"`
	Until     string          `json:"until,omitempty"`
	More      bool            `json:"more,omitempty"`
	Events    []CalendarEvent `json:"events,omitempty"`
}

// CalendarGet is the upcoming calendar events now, with the calendar.read capability (calendar1).
// The calendar event says them again when the device's calendar changes; it arrives on Events
// (Event.Decode).
func (c *Client) CalendarGet(ctx context.Context) (Calendar, error) {
	var cal Calendar
	err := c.Call(ctx, OpCalendarGet, None{}, &cal)
	return cal, err
}
