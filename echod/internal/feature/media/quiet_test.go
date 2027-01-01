package media

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The three selects say what is saved: a preset, however it was written, as itself; anything else that can be
// read as Custom; and none, or what cannot be read, as Off.
func TestQuietHoursShowWhatIsSaved(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	p := Get()
	for _, c := range []struct{ saved, choice, start, end string }{
		{"22-7", quietLabel("22-7"), "22:00", "07:00"},
		{"22:00-07:00", quietLabel("22-7"), "22:00", "07:00"},
		{"19-7", QuietCustom, "19:00", "07:00"},
		{"22:30-06:45", QuietCustom, "22:30", "06:45"},
		{"22:10-06:59", QuietCustom, "22:00", "06:45"},
		{"", quietOff, "22:00", "07:00"},
		{"late", quietOff, "22:00", "07:00"},
	} {
		if err := config.Set().Speaker().QuietHours(c.saved); err != nil {
			t.Fatal(err)
		}
		p.showQuiet()
		if p.quiet.Get() != c.choice || p.quietStart.Get() != c.start || p.quietEnd.Get() != c.end {
			t.Errorf("%q shows as %q, %s to %s", c.saved, p.quiet.Get(), p.quietStart.Get(), p.quietEnd.Get())
		}
		if !slices.Contains(p.quietStart.Options, p.quietStart.Get()) || !slices.Contains(p.quietEnd.Options, p.quietEnd.Get()) {
			t.Errorf("%q: Home Assistant is told a time it does not offer", c.saved)
		}
	}
}

// From Home Assistant, the start and the end move one end each and turn quiet hours on when they were off;
// Custom alone changes nothing, and an end at the start is refused and shown as it was.
func TestQuietHoursFromHomeAssistant(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	p := Get()
	saved := func(want string) {
		t.Helper()
		if got := config.Get().Speaker.QuietHours; got != want {
			t.Fatalf("saved %q, want %q", got, want)
		}
	}
	p.quiet.OnCommand(QuietCustom)
	saved("")
	if p.quiet.Get() != quietOff {
		t.Errorf("Custom with no hours shows %q", p.quiet.Get())
	}
	p.quietStart.OnCommand("19:15")
	saved("19:15-07:00")
	p.quietEnd.OnCommand("06:30")
	saved("19:15-06:30")
	p.quietEnd.OnCommand("19:15")
	saved("19:15-06:30")
	if p.quietEnd.Get() != "06:30" || p.quiet.Get() != QuietCustom {
		t.Errorf("after a refused end: %q, ends %q", p.quiet.Get(), p.quietEnd.Get())
	}
	// One end from Home Assistant leaves the other as it was set on the setup page, to the minute.
	if err := p.SetQuietTimes("22:10", "06:40"); err != nil {
		t.Fatal(err)
	}
	p.quietStart.OnCommand("21:00")
	saved("21:00-06:40")
	p.quiet.OnCommand(quietOff)
	saved("")
}
