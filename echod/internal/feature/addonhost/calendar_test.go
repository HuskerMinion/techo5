package addonhost

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

func TestCalendarReportNotAvailable(t *testing.T) {
	b, _ := json.Marshal(calendarReport(nil, false, false, time.Now(), 14))
	if string(b) != `{"available":false}` {
		t.Errorf("%s", b)
	}
}

func TestCalendarReportEmptyAvailable(t *testing.T) {
	loc := time.FixedZone("MST", -7*3600)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, loc)
	b, _ := json.Marshal(calendarReport(nil, false, true, now, 14))
	want := `{"available":true,"until":"2027-01-04T00:00:00-07:00"}`
	if string(b) != want {
		t.Errorf("got %s, want %s", b, want)
	}
}

// Timed events use RFC 3339 in the device's time zone, all-day events use YYYY-MM-DD with exclusive
// End, and no calendar name, entity ID, feed address, description, location or color leaks into JSON.
func TestCalendarReportFormatsAndPrivacy(t *testing.T) {
	loc := time.FixedZone("MST", -7*3600)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, loc)
	events := []hass.Event{
		{
			Calendar:    "calendar.private_family",
			Also:        []string{"ical.secret_feed_id"},
			Summary:     "Holiday",
			Description: "Secret description details",
			Location:    "123 Main Street",
			Start:       time.Date(2026, 12, 25, 0, 0, 0, 0, loc),
			End:         time.Date(2026, 12, 26, 0, 0, 0, 0, loc),
			AllDay:      true,
		},
		{
			Calendar:    "calendar.work",
			Summary:     "Standup",
			Description: "Zoom link https://example.invalid/secret",
			Location:    "Room 4B",
			Start:       time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC),
			End:         time.Date(2026, 12, 21, 18, 30, 0, 0, time.UTC),
		},
	}

	cal := calendarReport(events, true, true, now, 14)
	b, err := json.Marshal(cal)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{
		`"available":true`,
		`"until":"2027-01-04T00:00:00-07:00"`,
		`"more":true`,
		`{"title":"Holiday","start":"2026-12-25","end":"2026-12-26","all_day":true}`,
		`{"title":"Standup","start":"2026-12-21T11:00:00-07:00","end":"2026-12-21T11:30:00-07:00"}`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lacks %s", got, want)
		}
	}
	for _, secret := range []string{
		"calendar.private_family",
		"calendar.work",
		"ical.secret_feed_id",
		"Secret description",
		"123 Main Street",
		"Zoom link",
		"Room 4B",
		"description",
		"location",
		"color",
	} {
		if strings.Contains(got, secret) {
			t.Errorf("calendar JSON leaked %q: %s", secret, got)
		}
	}
}
