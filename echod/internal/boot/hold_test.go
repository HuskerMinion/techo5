package boot

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

// A restart leaves the ring teal unless every ring effect is None, in which case it leaves it dark
// (techo5-dot#134).
func TestTheRestartHoldFollowsTheRingEffects(t *testing.T) {
	if got := restartHold(config.Defaults()); got != led.UpdateColor {
		t.Errorf("with the default effects the restart holds %+v, want the update teal", got)
	}

	c := config.Defaults()
	c.Ring.Reaction, c.Ring.Trouble, c.Ring.Muted = "", "", ""
	c.Wake.Words = []config.WakeWord{config.DefaultWakeWord(), config.DefaultWakeWord()}
	for i := range c.Wake.Words {
		c.Wake.Words[i].Effect, c.Wake.Words[i].ThinkingEffect, c.Wake.Words[i].ReplyingEffect = "", "None", "None"
	}
	if got := restartHold(c); got != (led.Color{}) {
		t.Errorf("with every ring effect None the restart holds %+v, want dark", got)
	}
}
