package wakeword

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

// An add-on's look is offered on each wake word's effect lists by its name, "(add-on)" after a name
// an effect of the device's own has; chosen, it is stored by the add-on's id; and a stored look is
// kept, not corrected, while its add-on is not known yet, as at start.
func TestLooksOnTheEffectLists(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "config.json"))
	var installed []led.Look
	old, oldRe := led.InstalledLooks, ReconnectWhenIdle
	led.InstalledLooks = func() []led.Look { return installed }
	asked := 0
	ReconnectWhenIdle = func() { asked++ }
	t.Cleanup(func() { led.InstalledLooks, ReconnectWhenIdle = old, oldRe })

	w := &WakeWord{}
	for i := range Slots {
		w.slots = append(w.slots, newSlot(i))
	}
	if err := config.Set().Wake(0).Effect("addon:techo5-turn-pulse"); err != nil {
		t.Fatal(err)
	}
	// At start: the add-on is not known yet; its look is kept in config and the select shows the fallback
	// label rather than a raw "addon:<id>" value.
	w.Restore(config.Get())
	if got := config.Get().Wake.Slot(0).Effect; got != "addon:techo5-turn-pulse" {
		t.Fatalf("a look whose add-on is not known yet was corrected to %q", got)
	}
	if got := w.slots[0].effect.Get(); got != component.EffectNone {
		t.Errorf("unknown look before load shows %q, want %q", got, component.EffectNone)
	}

	installed = []led.Look{{ID: "techo5-turn-pulse", Name: "Pulse"}, {ID: "techo5-turn-glow", Name: "Glow"}}
	w.refreshLooks()
	s := w.slots[0]
	if opts := component.OptionsOf(s.effect); !slices.Contains(opts, "Pulse (add-on)") || !slices.Contains(opts, "Glow") {
		t.Fatalf("effect options: %v", opts)
	}
	if opts := component.OptionsOf(s.thinking); !slices.Contains(opts, "Glow") || opts[0] != component.EffectDefault {
		t.Errorf("thinking options: %v", opts)
	}
	if s.effect.Get() != "Pulse (add-on)" {
		t.Errorf("the saved look shows as %q", s.effect.Get())
	}
	if asked != 1 {
		t.Errorf("Home Assistant asked to read the lists again %d times", asked)
	}
	w.refreshLooks()
	if asked != 1 {
		t.Error("asked again with nothing changed")
	}

	// Chosen in Home Assistant by its name: stored by the add-on's id.
	s.thinking.OnCommand("Glow")
	if got := config.Get().Wake.Slot(0).ThinkingEffect; got != "addon:techo5-turn-glow" {
		t.Errorf("thinking stored %q", got)
	}
	// When the add-on is removed, refreshing drops it from the lists and replaces the removed look's raw
	// value with each select's fallback label.
	installed = nil
	w.refreshLooks()
	if opts := component.OptionsOf(s.effect); slices.Contains(opts, "Pulse (add-on)") || slices.Contains(opts, "Glow") {
		t.Errorf("removed looks stayed in options: %v", opts)
	}
	if got := s.effect.Get(); got != component.EffectNone {
		t.Errorf("removed look on effect shows %q, want %q", got, component.EffectNone)
	}
	if got := s.thinking.Get(); got != component.EffectDefault {
		t.Errorf("removed look on thinking shows %q, want %q", got, component.EffectDefault)
	}
	if asked != 2 {
		t.Errorf("reconnects after removal = %d, want 2", asked)
	}
	// The device's own Pulse is still the device's own.
	s.effect.OnCommand(led.EffectPulse)
	if got := config.Get().Wake.Slot(0).Effect; got != led.EffectPulse {
		t.Errorf("the built-in Pulse stored %q", got)
	}
}
