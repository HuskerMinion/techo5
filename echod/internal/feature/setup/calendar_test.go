package setup

import (
	"net/http/httptest"
	"net/url"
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

// Home Assistant calendars render on the System tab with one checkbox per calendar, keep an already
// chosen calendar that Home Assistant no longer lists so it can be unticked, leave iCal links out of
// this card, and save through home.Feature.SetCalendarSources while preserving any iCal links.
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
		`name="calendar" value="calendar.work"> Work`,
		`name="calendar" value="calendar.removed" checked> calendar.removed`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in System tab", want)
		}
	}
	if strings.Contains(body, `name="calendar" value="ical.deadbeef"`) {
		t.Error("iCal link appeared as a Home Assistant calendar checkbox")
	}

	// Posting a new selection updates config through home.Get().SetCalendarSources and preserves the
	// existing iCal link.
	v := url.Values{"what": {"calendars"}, "calendar": {"calendar.work"}}
	to := post(t, f, c, v)
	if to.Query().Get("tab") != "system" || to.Query().Get("saved") != "1" || to.Query().Get("at") != "calendars" || to.Fragment != "sec-calendars" {
		t.Fatalf("unexpected redirect %s", to)
	}
	want := []string{"calendar.work", "ical.deadbeef"}
	if got := config.Get().Calendar.Sources; !slices.Equal(got, want) {
		t.Fatalf("saved sources %q, want %q", got, want)
	}

	// Unticking every Home Assistant calendar clears only them and keeps the iCal link.
	to = post(t, f, c, url.Values{"what": {"calendars"}})
	if to.Query().Get("saved") != "1" {
		t.Fatalf("clearing HA calendars failed: %s", to)
	}
	if got := config.Get().Calendar.Sources; !slices.Equal(got, []string{"ical.deadbeef"}) {
		t.Fatalf("after clearing HA calendars, sources=%q, want [ical.deadbeef]", got)
	}

	// Non-calendar entity IDs are refused without changing config.
	for _, bad := range []string{"sensor.kitchen", "ical.fake", "calendar."} {
		to = post(t, f, c, url.Values{"what": {"calendars"}, "calendar": {bad}})
		if to.Query().Get("problem") == "" {
			t.Errorf("bad calendar %q was accepted", bad)
		}
		if got := config.Get().Calendar.Sources; !slices.Equal(got, []string{"ical.deadbeef"}) {
			t.Errorf("bad calendar %q changed sources to %q", bad, got)
		}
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
