package firmware

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

// The install's chase shows unless every ring effect is None (techo5-dot#134).
func TestTheUpdateChaseFollowsTheRingEffects(t *testing.T) {
	working := updateRing(config.Defaults())
	if working == nil || !led.Get().Busy().Running() {
		t.Error("with the default effects an install showed no chase")
	}
	working.Done()

	c := config.Defaults()
	c.Ring.Reaction, c.Ring.Trouble, c.Ring.Muted = "", "", ""
	c.Wake.Words = []config.WakeWord{config.DefaultWakeWord(), config.DefaultWakeWord()}
	for i := range c.Wake.Words {
		c.Wake.Words[i].Effect, c.Wake.Words[i].ThinkingEffect, c.Wake.Words[i].ReplyingEffect = "", "None", "None"
	}
	working = updateRing(c)
	defer working.Done()
	if working != nil || led.Get().Busy().Running() {
		t.Error("with every ring effect None an install still showed the chase")
	}
}
