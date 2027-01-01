package boot

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// allRingEffectsNone is a config with every ring effect None (config.RingEffectsNone), for both
// wake word slots.
func allRingEffectsNone() config.Config {
	c := config.Defaults()
	c.Ring.Reaction, c.Ring.Trouble, c.Ring.Muted = "", "", ""
	c.Wake.Words = []config.WakeWord{config.DefaultWakeWord(), config.DefaultWakeWord()}
	for i := range c.Wake.Words {
		c.Wake.Words[i].Effect, c.Wake.Words[i].ThinkingEffect, c.Wake.Words[i].ReplyingEffect = "", "None", "None"
	}
	return c
}

// The boot splash follows the ring effects as the update ring does (techo5-dot#134): dark when every
// one is None, dimmed in quiet hours, and as it was otherwise.
func TestTheSplashFollowsTheRingEffects(t *testing.T) {
	quiet := func() bool { return true }

	look := splashLook(config.Defaults(), quiet)
	if look.Dark {
		t.Error("with the default effects the splash is dark")
	}
	if look.Quiet == nil || !look.Quiet() {
		t.Error("the splash does not know about quiet hours")
	}
	if !showSplash(look, nil) {
		t.Error("with the default effects there is no splash")
	}

	look = splashLook(allRingEffectsNone(), quiet)
	if !look.Dark {
		t.Error("with every ring effect None the splash is not dark")
	}
	if showSplash(look, nil) || showSplash(look, func() bool { return false }) {
		t.Error("with every ring effect None the splash still claims the ring")
	}

	// A device that needs setting up still says so.
	if !showSplash(look, func() bool { return true }) {
		t.Error("with every ring effect None a device that needs setting up shows no orange")
	}
}
