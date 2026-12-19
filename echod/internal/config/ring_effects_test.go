package config

import "testing"

// The update ring follows the ring effects the device offers (techo5-dot#134): it stays dark only
// when every one of them is None, so a device with any effect left on keeps showing it.
func TestRingEffectsNoneOnlyWhenEveryEffectIsNone(t *testing.T) {
	const slots = 2

	// allNone is chr-braun's setup: both slots' wake word, thinking and replying effects None, and
	// the ring on failure, following the room and while muted None. Stored as the selects store them:
	// "" for None on the plain effect lists, "None" on the overrides, where "" means Default.
	allNone := func() Config {
		c := Defaults()
		c.Ring.Reaction, c.Ring.Trouble, c.Ring.Muted = "", "", ""
		c.Wake.Words = []WakeWord{DefaultWakeWord(), DefaultWakeWord()}
		for i := range c.Wake.Words {
			c.Wake.Words[i].Effect = ""
			c.Wake.Words[i].ThinkingEffect = "None"
			c.Wake.Words[i].ReplyingEffect = "None"
		}
		c.Wake.Words[0].ID = DefaultWakeID
		return c
	}

	if Defaults().RingEffectsNone(slots) {
		t.Error("a new device's ring effects read as all None; its update ring would go dark")
	}
	if !allNone().RingEffectsNone(slots) {
		t.Error("every ring effect None did not read as None")
	}

	// "None" spelled out where "" is stored is the same answer, and a Default override follows the
	// wake word effect, which is None.
	c := allNone()
	c.Ring.Trouble, c.Ring.Reaction, c.Ring.Muted = "None", "None", "None"
	c.Wake.Words[0].Effect = "None"
	c.Wake.Words[0].ThinkingEffect, c.Wake.Words[0].ReplyingEffect = "", ""
	if !c.RingEffectsNone(slots) {
		t.Error("None spelled out, or a Default override of a None effect, read as an effect")
	}

	// Any one effect left on keeps the ring.
	on := []struct {
		why string
		set func(*Config)
	}{
		{"ring on failure", func(c *Config) { c.Ring.Trouble = "Alert" }},
		{"ring follows the room", func(c *Config) { c.Ring.Reaction = "Glow" }},
		{"ring while muted", func(c *Config) { c.Ring.Muted = "Breathe" }},
		{"wake word effect", func(c *Config) { c.Wake.Words[0].Effect = "Pulse" }},
		{"wake word effect with Default overrides", func(c *Config) {
			c.Wake.Words[0].Effect = "Pulse"
			c.Wake.Words[0].ThinkingEffect, c.Wake.Words[0].ReplyingEffect = "", ""
		}},
		{"thinking effect", func(c *Config) { c.Wake.Words[0].ThinkingEffect = "Spin" }},
		{"replying effect", func(c *Config) { c.Wake.Words[0].ReplyingEffect = "Talker" }},
		{"an add-on look", func(c *Config) { c.Wake.Words[0].ReplyingEffect = "addon:look" }},
		{"the second slot's wake word effect", func(c *Config) { c.Wake.Words[1].Effect = "Pulse" }},
		{"the second slot unset, so at its defaults", func(c *Config) { c.Wake.Words = c.Wake.Words[:1] }},
	}
	for _, o := range on {
		c := allNone()
		o.set(&c)
		if c.RingEffectsNone(slots) {
			t.Errorf("%s left on read as every ring effect None", o.why)
		}
	}
}
