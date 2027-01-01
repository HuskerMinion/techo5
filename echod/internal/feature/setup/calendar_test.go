package setup

import (
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// stubHACalendars replaces haCalendars for the duration of a test and restores it on cleanup.
func stubHACalendars(t *testing.T, fn func() []hass.Calendar) {
	t.Helper()
	prev := haCalendars
	haCalendars = fn
	t.Cleanup(func() { haCalendars = prev })
}

// Home Assistant calendars render on the System tab with one checkbox per calendar and a hidden
// was_calendar for each box ticked when drawn, keep an already chosen calendar that Home Assistant no
// longer lists so it can be unticked, leave iCal links out of this card, tailor the note to whether
// this build has a screen, and validate submitted ids.
func TestCalendarSourcesSectionRendersAndSaves(t *testing.T) {
	f, c := in(t)
	stubHACalendars(t, func() []hass.Calendar {
		return []hass.Calendar{
			{ID: "calendar.family", Name: "Family & Home"},
			{ID: "calendar.work", Name: "Work"},
		}
	})
	if err := home.Get().SetCalendarSources([]string{"calendar.family", "calendar.removed", "ical.deadbeef"}); err != nil {
		t.Fatal(err)
	}

	body := get(f, "/setup?tab=system", c).Body.String()
	for _, want := range []string{
		`id="sec-calendars"`,
		`Home Assistant calendars`,
		`Family &amp; Home, calendar.removed`,
		`name="calendar" value="calendar.family" checked> Family &amp; Home`,
		`name="was_calendar" value="calendar.family"`,
		`name="calendar" value="calendar.work"> Work`,
		`name="calendar" value="calendar.removed" checked> calendar.removed`,
		`name="was_calendar" value="calendar.removed"`,
		`<code>calendar_sources</code>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in System tab", want)
		}
	}
	if strings.Contains(body, `name="was_calendar" value="calendar.work"`) {
		t.Error("unticked calendar had a hidden was_calendar input")
	}
	if strings.Contains(body, `name="calendar" value="ical.deadbeef"`) {
		t.Error("iCal link appeared as a Home Assistant calendar checkbox")
	}
	if hasScreen != strings.Contains(body, "Settings, General, Calendars") {
		t.Errorf("screen path mention in calendar note = %v, want %v (hasScreen)", strings.Contains(body, "Settings, General, Calendars"), hasScreen)
	}

	// Keeping an already-chosen calendar no longer offered by Home Assistant is allowed.
	v := url.Values{
		"what":         {"calendars"},
		"calendar":     {"calendar.removed", "calendar.work"},
		"was_calendar": {"calendar.family", "calendar.removed"},
	}
	to := post(t, f, c, v)
	if to.Query().Get("tab") != "system" || to.Query().Get("saved") != "1" || to.Query().Get("at") != "calendars" || to.Fragment != "sec-calendars" {
		t.Fatalf("unexpected redirect %s", to)
	}
	want := []string{"calendar.removed", "ical.deadbeef", "calendar.work"}
	if got := config.Get().Calendar.Sources; !slices.Equal(got, want) {
		t.Fatalf("saved sources %q, want %q", got, want)
	}

	// Unticking every Home Assistant calendar clears only them and keeps the iCal link.
	to = post(t, f, c, url.Values{
		"what":         {"calendars"},
		"was_calendar": {"calendar.removed", "calendar.work"},
	})
	if to.Query().Get("saved") != "1" {
		t.Fatalf("clearing HA calendars failed: %s", to)
	}
	if got := config.Get().Calendar.Sources; !slices.Equal(got, []string{"ical.deadbeef"}) {
		t.Fatalf("after clearing HA calendars, sources=%q, want [ical.deadbeef]", got)
	}

	// Non-calendar entity IDs, badly formed calendar IDs, and unoffered calendars are refused without
	// changing config.
	for _, bad := range []string{"sensor.kitchen", "ical.fake", "calendar.", "calendar.Work", "calendar.a-b", "calendar.unoffered"} {
		to = post(t, f, c, url.Values{"what": {"calendars"}, "calendar": {bad}})
		if to.Query().Get("problem") == "" {
			t.Errorf("bad calendar %q was accepted", bad)
		}
		if got := config.Get().Calendar.Sources; !slices.Equal(got, []string{"ical.deadbeef"}) {
			t.Errorf("bad calendar %q changed sources to %q", bad, got)
		}
	}
}

// Saving calendars keeps the existing order, leaves iCal links in place, preserves a calendar ticked
// on the screen after the page was drawn, and writes nothing (nor clears the cache) when nothing
// changed.
func TestCalendarSourcesPreservesOrderLinksAndScreenChanges(t *testing.T) {
	f, c := in(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	config.Use(statePath)

	stubHACalendars(t, func() []hass.Calendar {
		return []hass.Calendar{
			{ID: "calendar.a", Name: "A"},
			{ID: "calendar.b", Name: "B"},
			{ID: "calendar.c", Name: "C"},
			{ID: "calendar.d", Name: "D"},
		}
	})

	initial := []string{"calendar.b", "ical.deadbeef", "calendar.a"}
	if err := home.Get().SetCalendarSources(initial); err != nil {
		t.Fatal(err)
	}
	beforeStat, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	beforeVer := home.Get().CalendarVersion()

	// Submitting the same boxes (even in a different form order) changes nothing: order and the
	// middle iCal link stay put, and neither the state file nor the calendar cache is touched.
	to := post(t, f, c, url.Values{
		"what":         {"calendars"},
		"calendar":     {"calendar.a", "calendar.b"},
		"was_calendar": {"calendar.b", "calendar.a"},
	})
	if to.Query().Get("saved") != "1" {
		t.Fatalf("unchanged save failed: %s", to)
	}
	if got := config.Get().Calendar.Sources; !slices.Equal(got, initial) {
		t.Fatalf("unchanged save reordered sources to %q, want %q", got, initial)
	}
	afterStat, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforeStat, afterStat) {
		t.Error("unchanged save rewrote the state file")
	}
	if gotVer := home.Get().CalendarVersion(); gotVer != beforeVer {
		t.Errorf("unchanged save bumped CalendarVersion %d -> %d", beforeVer, gotVer)
	}

	// Ticking a new box appends it at the end while keeping the existing order and iCal link in place.
	to = post(t, f, c, url.Values{
		"what":         {"calendars"},
		"calendar":     {"calendar.a", "calendar.b", "calendar.c"},
		"was_calendar": {"calendar.b", "calendar.a"},
	})
	if to.Query().Get("saved") != "1" {
		t.Fatalf("adding calendar.c failed: %s", to)
	}
	want := []string{"calendar.b", "ical.deadbeef", "calendar.a", "calendar.c"}
	if got := config.Get().Calendar.Sources; !slices.Equal(got, want) {
		t.Fatalf("after adding calendar.c, sources=%q, want %q", got, want)
	}

	// A calendar ticked on the screen after the browser loaded the page survives a stale save that
	// only unticks calendar.b.
	if err := home.Get().SetCalendarSources([]string{"calendar.b", "ical.deadbeef", "calendar.a", "calendar.c", "calendar.d"}); err != nil {
		t.Fatal(err)
	}
	to = post(t, f, c, url.Values{
		"what":         {"calendars"},
		"calendar":     {"calendar.a"},
		"was_calendar": {"calendar.b", "calendar.a"},
	})
	if to.Query().Get("saved") != "1" {
		t.Fatalf("stale save failed: %s", to)
	}
	want = []string{"ical.deadbeef", "calendar.a", "calendar.c", "calendar.d"}
	if got := config.Get().Calendar.Sources; !slices.Equal(got, want) {
		t.Fatalf("stale save clobbered screen changes: got %q, want %q", got, want)
	}
}

// When Home Assistant offers no calendars and none are chosen, the card shows the empty note and
// summarizes as Off; during a find-index pass, it does not query Home Assistant over the network.
func TestCalendarSourcesEmptyAndFinding(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	calls := 0
	stubHACalendars(t, func() []hass.Calendar {
		calls++
		return nil
	})

	w := httptest.NewRecorder()
	calendarSourcesSection(w, "tok")
	body := w.Body.String()
	for _, want := range []string{"Home Assistant has no calendars yet", `<span class="sum">Off</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("empty state missing %q", want)
		}
	}
	if calls != 1 {
		t.Errorf("normal render called haCalendars %d times, want 1", calls)
	}

	// The page search pass sets finding=true and must not call Home Assistant.
	sw := &sectionWriter{ResponseWriter: httptest.NewRecorder(), finding: true}
	calendarSourcesSection(sw, "tok")
	if calls != 1 {
		t.Errorf("finding pass called haCalendars (%d total calls, want 1)", calls)
	}
}
