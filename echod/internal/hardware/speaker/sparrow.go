//go:build !dot && !spot && !panel

package speaker

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Lenovo Smart Clock plays DL1 (I05/I06) into the AFE's O03/O04 and over I2S to a TI TAS5805M on
// hw:0,4 (MultiMedia1_PLayback). Nothing in the kernel drives the amplifier: the image's boot script
// sets it up over I2C before the daemon starts. The card is sent 48 kHz in 32-bit containers.
//
// The ring is held over 36 KB: the MT8167 AFE driver puts a smaller DL1 ring in its internal SRAM,
// mapped as device memory, and zeroing it panics the kernel (the Dot 3's MT8516 does the same,
// paths_donut.go). Six periods of 1024 frames at 32 bits are 48 KB.
//
// There is no vendor tuning: the amplifier's DSP carries Lenovo's. The volume curve is the Dot 3's
// (it reaches unity at the top), 10 dB under it on the card, which was where the owner found the level
// right on the clock (2026-12-11).
var sparrowOpen = []kctl{
	{name: "O03 I05 Switch", level: 1},
	{name: "O04 I06 Switch", level: 1},
	{name: "O03 I07 Switch", level: 0},
	{name: "O04 I08 Switch", level: 0},
	{name: "INT ADDA O03_O04 Switch", level: 0},
	{name: "I2S O03_O04 Switch", level: 1},
}

const sparrowTrimDB = -10.0

var sparrowCurve = [VolumeSteps + 1]float64{
	-90, -55, -51, -47, -43, -39, -35, -31, -27, -23,
	-20, -17, -14, -12, -10, -9, -8, -7, -6, -5,
	-4.5, -4, -3.5, -3, -2.5, -2, -1.5, -1, -0.5, -0.25, 0,
}

// onSparrow picks the Smart Clock's value over any other.
func onSparrow[T any](sparrow, other T) T {
	if layout.Sparrow() {
		return sparrow
	}
	return other
}

func init() {
	if layout.Sparrow() {
		DriverTuning = false
		ToneWithoutTuning = true
		periodStep = 1024
		minPeriods = 6
		volumeCurves = map[Output][VolumeSteps + 1]float64{OutputSpeaker: sparrowCurve, OutputHeadphone: sparrowCurve}
	}
}
