//go:build !dot && !spot && !panel

package layout

import "strings"

// The Lenovo Smart Display 7 (Lenovo's codename "ivy", ro.product.device mt8167s_xl) on the Show build:
// a screen device with the Show's kind of userland, as the Smart Clock (sparrow) is. An MT8167A on
// Lenovo's own arm64 4.4 kernel with a 32-bit userland, a 600 by 1024 portrait panel (jd9364, BOE,
// DSI video mode) in a landscape device, a FocalTech FT3427 touch controller, two microphones behind
// a TLV320 converter on the AFE's TDM input (mic/ivy.go) and a TAS5805M amplifier on I2C (speaker/ivy_amp.go).
//
// Its device tree names only the SoC ("mediatek,mt8167"), the very name the clock carries, so the two
// cannot be told apart from the device tree. An image built for the Smart Display names itself on the
// kernel command line, "techo5.board=ivy", and that is honored here over the compatible-based guess that
// showBoard() would otherwise read as the clock.
const boardIvy = "ivy"

func init() {
	for _, f := range strings.Fields(kernelCmdline()) {
		if v, ok := strings.CutPrefix(f, "techo5.board="); ok && v == boardIvy {
			Board = boardIvy
			Model = "Lenovo Smart Display 7 (ivy)"
			DefaultName = "Smart Display"
			return
		}
	}
}

// Ivy is whether this is the Lenovo Smart Display 7.
func Ivy() bool { return Board == boardIvy }

// IvyMicPin is the pin of the microphone switch, read from the pin table (SparrowPinLevels: same SoC,
// same table): high with the microphones on, low with them muted. Measured on a unit 2026-12-24 from a
// timed flip in a log of the whole table; the clock's pin 23 and the keypad pins (40-43) did not move.
//
// Pin 107 follows the switch too, but Lenovo's device tree lists it as an amplifier reset/mute output,
// so nothing here uses it. Both are only ever read: driving either would work against the switch.
const IvyMicPin = 105

// IvyShutterPin is the pin of the camera's shutter, a slider across the lens, read from the same table,
// and IvyShutterOpen the level it has with the lens uncovered: low open, high closed. Measured on a unit
// 2026-12-24 from a timed series of moves in a log of the whole table; no other pin moved with it.
const (
	IvyShutterPin  = 109
	IvyShutterOpen = false
)
