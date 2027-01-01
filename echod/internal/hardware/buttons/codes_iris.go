//go:build dot && iris

package buttons

import "time"

const longHoldAfter = 5 * time.Second

// codes are the Iris's evdev key codes. The four physical buttons are polled via GPIO
// (iris.go boardPoll) and do not need entries here, but Has() reads from this map to
// report which buttons exist: Home Assistant's button events and the setup page's words go by it.
var codes = map[uint16]Name{
	114: VolumeDown,
	115: VolumeUp,
	116: Mute,
	138: Action,
}

// Holding the action button and volume down for ten seconds does not reset this clock for someone else, as it
// does a Dot: whether it can be given a new Wi-Fi network afterwards has not been tried.
func init() { resetKey = "" }

var notButtons = map[string]bool{
	"input_btrcu":  true,
	"aml_vkeypad":  true,
	"mc3416_input": true,
	"adc_keypad":   true,
}
