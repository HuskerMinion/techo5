//go:build !dot && !spot

package display

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// A screen turned off by hand, lit again by something else (a ring, a pop-up), and then out because the
// room was empty: a restart brings it up lit, as somebody near would light it (#1464).
func TestAScreenOutForAWhileComesUpLit(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	d := roomLightsDisplay()
	d.apply(false, 40, true)
	d.apply(true, 40, false) // the ring
	d.goDark()
	if d.on || d.power.Get() {
		t.Fatalf("on %v, Screen power %v; want out", d.on, d.power.Get())
	}
	if c := config.Get().Screen; !c.On || c.Brightness != 40 {
		t.Errorf("saved as on %v at %d; want on at 40", c.On, c.Brightness)
	}
}

// The same for a closed cover. A screen turned off by hand that nothing lit stays off after a restart.
func TestAScreenTurnedOffStaysOff(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	d := roomLightsDisplay()
	c := &fakeCover{here: true, closed: true}
	useCover(t, c)
	d.apply(false, 40, true)
	d.coverTick(false)
	if config.Get().Screen.On {
		t.Error("a screen turned off by hand was saved as on")
	}
	d.apply(true, 40, false)
	if !d.coverTick(true) || d.on || !config.Get().Screen.On {
		t.Errorf("after the cover closed over a lit screen: on %v, saved on %v; want out, saved on", d.on, config.Get().Screen.On)
	}
}
