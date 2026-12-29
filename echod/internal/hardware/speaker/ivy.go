//go:build !dot && !spot && !panel

package speaker

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Lenovo Smart Display 7 plays DL1 (hw:0,4, MultiMedia1_PLayback) into the AFE's O03/O04 and over
// I2S, the very route the Smart Clock uses (sparrowOpen), to a TAS5805M amplifier which TECHO5 sets up
// itself once the stream runs (ivy_amp.go). The codec's own "Audio Amp Playback Volume" boots at 0 and is
// raised with the route, as it was when the speaker was first heard (2026-12-24). The card is sent 48 kHz
// in 32-bit containers, and DL1's ring is held over its small AFE SRAM as on the clock.
//
// The volume curve and the 10 dB card trim are the clock's, and were judged right by ear on a unit with the
// factory firmware. One with the retail firmware, whose table is louder, is brought to its level first
// (ivyAmpLevelGain).
const ivyTrimDB = -10.0

// ivyCurve is the clock's curve (sparrowCurve).
var ivyCurve = sparrowCurve

func init() {
	if layout.Ivy() {
		DriverTuning = false
		ToneWithoutTuning = true
		periodStep = 1024
		minPeriods = 6
		volumeCurves = map[Output][VolumeSteps + 1]float64{OutputSpeaker: ivyCurve, OutputHeadphone: ivyCurve}
		PlaybackDevice = 4
		// A copy, so that sparrowOpen (shared with the clock) is untouched.
		openSequence = append(append([]kctl{}, sparrowOpen...), kctl{name: "Audio Amp Playback Volume", level: 5})
		hwTrimDB = ivyTrimDB
		hwBits = 32
		DRAMHold = ""
	}
}
