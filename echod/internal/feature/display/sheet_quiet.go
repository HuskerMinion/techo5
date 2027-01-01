//go:build !dot

package display

import (
	"slices"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// The Quiet hours row, beside the sleep timer on Sound & Voice.
//
// Quiet hours were in the config and in the code that reads them long before there was any way to
// set them: they could be typed into state.json by hand, which is why nobody used them. What they
// silence is the noise the device makes about itself — the wake tone, the tones for a failed or
// dropped turn, an announcement arriving from another device. What they never silence is anything
// somebody asked for, and never anything on the screen or the ring.

// quietPresets are the windows offered, empty first for never. The same shape and the same hours as
// the screen's night, since a house that dims the screen at ten usually wants the noises to stop at
// ten as well.
var quietPresets = []string{"", "22-7", "22-6", "23-7", "0-7", "21-7", "23-8"}

// quietValue is the row's reading.
func quietValue() string { return nightText(config.Get().Speaker.QuietHours) }

// quietSub says what the setting covers, because "quiet" on its own would have somebody expecting a
// silent alarm clock.
func quietSub() string {
	if config.Get().Speaker.QuietHours == "" {
		return tr("ui_alarms_and_timers_always_sound")
	}
	return tr("ui_the_device_s_own_tones_only_alarms_still_sound")
}

// quietIndex is which choice is in force, for the picker's tick.
func quietIndex() int { return slices.Index(media.Get().QuietChoices(), media.Get().Quiet()) }

// quietLabels are those presets as the picker shows them, and Custom, which picks a start and an end as the
// night's does (sheet.go).
func quietLabels() []string {
	out := make([]string, 0, len(quietPresets)+1)
	for _, p := range quietPresets {
		out = append(out, nightText(p))
	}
	return append(out, tr("night_custom"))
}

// chooseQuiet puts the i'th preset in force, as Home Assistant does, so its select follows. Its
// choices are the presets in the same order, then Custom, which saves nothing before its last list.
func (d *Display) chooseQuiet(i int) {
	if i == len(quietPresets) {
		d.openPicker("quietfromh")
		return
	}
	if opts := media.Get().QuietChoices(); i >= 0 && i < len(opts) {
		media.Get().SetQuiet(opts[i])
	}
}
