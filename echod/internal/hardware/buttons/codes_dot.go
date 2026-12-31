//go:build dot && !iris

package buttons

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// longHoldAfter is how long the action button is held to start Bluetooth pairing, which is how the
// stock Echo used a long hold too: there is no screen to ask for it on.
const longHoldAfter = 5 * time.Second

// codes are the board's buttons, by evdev key code: the Echo Dot's four, the Echo Plus 2nd gen's
// four (with KEY_MICMUTE), the Echo Pop's three, or the Echo Input's two.
var codes = dotCodes(layout.Cupcake(), layout.Churro(), layout.Lidar())

// dotCodes adds lidar's mainline gpio-keys mapping (KEY_MICMUTE = 248 instead of KEY_MUTE = 113)
// alongside boardCodes for the other Dot boards.
func dotCodes(cupcake, churro, lidar bool) map[uint16]Name {
	if lidar {
		return map[uint16]Name{
			248: Mute, // KEY_MICMUTE
			114: VolumeDown,
			115: VolumeUp,
			138: Action, // KEY_HELP
		}
	}
	return boardCodes(cupcake, churro)
}

// boardCodes is the Echo Dot 2's four buttons (the Echo 2nd gen's and the Dot 3's are the same codes),
// or on the Echo Input (cupcake) its two: the action button (gpio-keys, KEY_HELP) and mute
// (gpio-privacy, KEY_MUTE). It has no volume keys, so they are not offered to Home Assistant, where
// they would sit at unknown for good (Missing), and what holds one of them (the reset combination) is
// not looked for (echo-dot-assist, docs/re-cupcake.md).
//
// The Echo Dot 5th gen (cannoli) has the Dot's four, the same codes: volume and action on gpio-keys
// (from its CPLD), mute on gpio-privacy-button (its device tree, cannoli-cheesecake.dtsi). Its SoC
// keypad (mtk-kpd, event0) declares a power key, but the case has no button for it, so it is not offered.
//
// The Echo Pop (churro) has the three that are on its gpio-keys, KEY_MUTE (113), KEY_VOLUMEDOWN (114) and
// KEY_VOLUMEUP (115), and no action button: what that button does elsewhere is made of the other three
// (gestures_churro.go).
func boardCodes(cupcake, churro bool) map[uint16]Name {
	if churro {
		return map[uint16]Name{
			113: Mute,
			114: VolumeDown,
			115: VolumeUp,
		}
	}
	if cupcake {
		return map[uint16]Name{
			113: Mute,
			138: Action,
		}
	}
	return map[uint16]Name{
		113: Mute,
		114: VolumeDown,
		115: VolumeUp,
		138: Action,
	}
}

func init() {
	switch {
	case layout.Cupcake():
		missing = map[Name]bool{VolumeDown: true, VolumeUp: true}
	case layout.Churro():
		missing = map[Name]bool{Action: true}
	}
}

// notButtons are input devices that are not buttons, by name: none here.
var notButtons map[string]bool
