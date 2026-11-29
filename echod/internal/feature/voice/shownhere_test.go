package voice

import (
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// "Show the front door" is answered by the screen putting the camera up, and the turn ends quietly
// rather than speaking Home Assistant's "I can't show that". The screen has heard the transcript first,
// so the camera goes up whatever the turn does. A camera the device does not have, and a device with
// no screen, are Home Assistant's to answer.
func TestACameraShownHereEndsTheTurn(t *testing.T) {
	for _, c := range []struct {
		name     string
		screen   bool
		heard    string
		answered bool
	}{
		{"a camera of the device's", true, "Show the front door.", true},
		{"a camera it does not have", true, "Show the back yard.", false},
		{"something else", true, "Turn on the lights.", false},
		{"no screen", false, "Show the front door.", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := shownHere
			t.Cleanup(func() { shownHere = old })
			var screenSaw []string
			t.Cleanup(Changed.Listen(func(s State) {
				if s.Heard != "" && (len(screenSaw) == 0 || screenSaw[len(screenSaw)-1] != s.Heard) {
					screenSaw = append(screenSaw, s.Heard)
				}
			}))
			shownHere = nil
			if c.screen {
				SetShownHere(func(heard string) bool {
					if len(screenSaw) == 0 || screenSaw[len(screenSaw)-1] != heard {
						t.Errorf("asked about %q before the screen heard it", heard)
					}
					return strings.Contains(strings.ToLower(heard), "show the front door")
				})
			}
			w := newWatcher(t, config.OnHA{})
			w.handle(event{kind: evStart, slot: 0, woke: true, at: w.at})
			if w.phase != phaseListening {
				t.Fatalf("the turn did not open: phase %s", w.phase)
			}
			w.handle(event{kind: evHeard, text: c.heard})
			if len(screenSaw) == 0 || screenSaw[0] != c.heard {
				t.Errorf("the screen saw %q, want %q", screenSaw, c.heard)
			}
			if !c.answered {
				if w.phase == phaseIdle {
					t.Fatalf("%q was not left to Home Assistant", c.heard)
				}
				return
			}
			if w.phase != phaseIdle {
				t.Fatalf("after %q the turn is %s, want ended here", c.heard, w.phase)
			}
			if !w.draining {
				t.Error("the rest of Home Assistant's run would be taken up")
			}
			w.handle(event{kind: evReplyText, text: "Sorry, I can't show that."})
			if w.shown.Reply != "" {
				t.Errorf("the ended turn took up the reply %q", w.shown.Reply)
			}
		})
	}
}
