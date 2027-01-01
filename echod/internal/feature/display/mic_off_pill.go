//go:build !dot

package display

import (
	"log/slog"
	"sync/atomic"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Show Microphone off (techo5#621): whether the screen's "Microphone off" pill or clock line is up
// while the microphones are muted. On by default. Offered only where a red mute light or mute ring
// already says it (muteLightSaysIt): on a Show, turning it off leaves the button's red light to say it
// alone, and on an Echo Spot it hides MICROPHONE OFF over the clock while the red rim stays. Where
// there is no such light (the Skylight, a tablet) the pill always shows and the switch is not there.
// The night clock has no header, so it never shows the pill either way.

// micOffPillHidden is the switch turned off, read by each frame without the config's lock (see
// clock24).
var micOffPillHidden atomic.Bool

// micOffPillShown is whether a muted device says so in its header or over its clock.
func micOffPillShown() bool { return !muteLightSaysIt() || !micOffPillHidden.Load() }

// micOffPillSwitch is the Home Assistant switch for it; wake redraws the screen once it changes.
func micOffPillSwitch(wake func()) *esphome.Switch {
	s := &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "screen_microphone_off",
			Name:     "Show Microphone off",
			Icon:     "mdi:microphone-off",
			Category: esphome.CategoryConfig,
		},
	}
	s.OnCommand = func(on bool) {
		setMicOffPillSaved(s, on, wake)
	}
	return s
}

// setMicOffPillSaved changes the setting, keeps it, tells Home Assistant, and redraws the screen.
func setMicOffPillSaved(s *esphome.Switch, on bool, wake func()) {
	if err := config.Set().Screen().NoMicOffPill(!on); err != nil {
		slog.Error("saving a setting failed", "setting", "screen_microphone_off", "err", err)
		return
	}
	setMicOffPill(s, on)
	slog.Info("setting changed", "setting", "screen_microphone_off", "using", on)
	if wake != nil {
		wake()
	}
}

// setMicOffPill takes the setting up and shows it in Home Assistant.
func setMicOffPill(s *esphome.Switch, on bool) {
	micOffPillHidden.Store(!on)
	if s != nil {
		s.Set(on)
	}
}
