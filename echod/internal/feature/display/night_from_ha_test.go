//go:build !dot

package display

import (
	"fmt"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Home Assistant is here in every test but the one it goes away in: the package's tests take longer than
// haGoneFor.
func init() { haHere = func() bool { return true } }

// nightWithHA is a screen whose night is Home Assistant's, with hours still set from before and Night mode
// turned on or off a moment ago.
func nightWithHA(t *testing.T, on bool) *Display {
	t.Helper()
	d := nightTestDisplay(t)
	d.nightMode = nightModeSwitch(d)
	d.setNight("22-6")
	d.setNightByHA(true)
	d.nightMode.OnCommand(on)
	if nightNow(time.Now()) != on || d.nightHours.Get() != nightByHA {
		t.Fatalf("not Home Assistant's night to begin with: %q", d.nightHours.Get())
	}
	return d
}

// Custom… on the screen changes nothing until its last list: Back out of any of them, or an end that is
// the start, leaves the night to Home Assistant, with its switch as it was.
func TestCustomNightGivenUpLeavesTheNightToHomeAssistant(t *testing.T) {
	steps := []struct {
		id   string
		pick int
	}{{"night", len(nightPresets)}, {"nightfromh", 19}, {"nightfromm", 0}, {"nighttoh", 19}, {"nighttom", 0}}
	for n := 1; n <= len(steps); n++ {
		d := nightWithHA(t, true)
		for _, s := range steps[:n] {
			d.choose(s.id, s.pick)
		}
		sc := config.Get().Screen
		if !sc.NightByHA || sc.Night != "22-6" || sc.NightOverride != "on" {
			t.Errorf("given up after %s: by Home Assistant %v, hours %q, switch %q", steps[n-1].id, sc.NightByHA, sc.Night, sc.NightOverride)
		}
		if got := d.nightHours.Get(); got != nightByHA {
			t.Errorf("given up after %s: Home Assistant shows %q", steps[n-1].id, got)
		}
	}
}

// Hours chosen, on the screen or in Home Assistant, take the night back from it, and the Night mode switch
// it was run with goes with it: Never is day at once, not a night until the switch's day is over.
func TestChoosingHoursStartsTheNightSwitchOver(t *testing.T) {
	never := nightPresets[0]
	for name, c := range map[string]struct {
		choose func(d *Display)
		want   string
	}{
		"a preset on the screen": {func(d *Display) { d.choose("night", 0) }, never},
		"Custom on the screen": {func(d *Display) {
			d.choose("night", len(nightPresets))
			d.choose("nightfromh", 19)
			d.choose("nightfromm", 0)
			d.choose("nighttoh", 9)
			d.choose("nighttom", 2)
		}, "19:00-09:30"},
		"a preset in Home Assistant": {func(d *Display) { d.nightHours.OnCommand(nightHoursText(never)) }, never},
		"Night starts":               {func(d *Display) { d.nightStart.OnCommand("21:15") }, "21:15-06:00"},
		"Night ends":                 {func(d *Display) { d.nightEnd.OnCommand("07:45") }, "22:00-07:45"},
		"the action":                 {func(d *Display) { _ = d.setNightHours("20:15", "7:00") }, "20:15-07:00"},
	} {
		for _, on := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, switch on %v", name, on), func(t *testing.T) {
				d := nightWithHA(t, on)
				c.choose(d)
				sc := config.Get().Screen
				if sc.NightByHA || sc.Night != c.want {
					t.Fatalf("by Home Assistant %v, hours %q, want %q", sc.NightByHA, sc.Night, c.want)
				}
				if sc.NightOverride != "" {
					t.Errorf("the switch still says %q", sc.NightOverride)
				}
				if got, want := d.nightHours.Get(), nightHoursLabel(c.want); got != want {
					t.Errorf("Home Assistant shows %q, want %q", got, want)
				}
				if c.want == never && (nightNow(time.Now()) || d.nightMode.Get()) {
					t.Error("still night with no hours")
				}
			})
		}
	}
}

// With the night on hours already, Night mode turned by hand holds over new ones as before.
func TestChoosingHoursKeepsTheSwitchOverHours(t *testing.T) {
	d := nightTestDisplay(t)
	d.setNight("22-6")
	at := time.Now().Unix()
	if err := config.Set().Screen().NightOverride("on", at); err != nil {
		t.Fatal(err)
	}
	d.choose("night", 2)
	if sc := config.Get().Screen; sc.NightOverride != "on" || sc.NightOverrideAt != at {
		t.Errorf("the switch became %q at %d", sc.NightOverride, sc.NightOverrideAt)
	}
}

// With Home Assistant gone for a while the hours set before stand in for its night, whichever way the switch
// was left, and its choice is back as soon as it is. A restart of it changes nothing, nor does it where no
// hours were ever set (#1486).
func TestTheHoursStandInForHomeAssistantsNightWhileItIsGone(t *testing.T) {
	wasHere, wasClock := haHere, haClock
	forget := func() { haSeen.Lock(); haSeen.at = time.Time{}; haSeen.Unlock() }
	forget()
	t.Cleanup(func() { haHere, haClock = wasHere, wasClock; forget() })
	at, here := time.Now(), true
	haClock, haHere = func() time.Time { return at }, func() bool { return here }
	midnight, noon := time.Date(2027, 1, 5, 0, 30, 0, 0, time.Local), time.Date(2027, 1, 5, 12, 0, 0, 0, time.Local)
	for _, on := range []bool{true, false} {
		at, here = at.Add(time.Hour), true
		nightWithHA(t, on)
		check := func(when string, night, day bool) {
			t.Helper()
			if a, b := nightNow(midnight), nightNow(noon); a != night || b != day {
				t.Errorf("switch %v, %s: night at midnight %v, at noon %v, want %v and %v", on, when, a, b, night, day)
			}
		}
		check("connected", on, on)
		here, at = false, at.Add(haGoneFor-time.Second)
		check("a restart", on, on)
		at = at.Add(time.Second)
		check("gone", true, false)
		if err := config.Set().Screen().Night(""); err != nil {
			t.Fatal(err)
		}
		check("gone, no hours set", on, on)
		if err := config.Set().Screen().Night("22-6"); err != nil {
			t.Fatal(err)
		}
		check("gone still", true, false)
		here = true
		check("back", on, on)
	}
}
