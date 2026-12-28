package speaker

import "github.com/HuskerMinion/techo5/echod/internal/lib/asp"

// ToneWithoutTuning is whether a board that plays without the driver tuning (DriverTuning) has Bass and
// Treble all the same, from a stage of their own (asp.PlainTone, #1339). A board gets it once somebody has
// listened to it there: what a small speaker makes of +6 dB is not to be read off anything. Only for a
// board with one mono speaker path.
var ToneWithoutTuning = false

// ToneAvailable is whether Bass and Treble do anything on this board. The screen, the setup page and Home
// Assistant all ask it, and leave the two out where they would do nothing. A variable for the tests.
var ToneAvailable = func() bool { return DriverTuning || ToneWithoutTuning }

// plainCeiling is the loudest sample the untuned path sends (limit), as a share of full scale: a boost
// may bring quieter sound up to it, and nothing past it.
var plainCeiling = float64(limit(full)) / full

func newPlainTone() *asp.PlainTone {
	return asp.NewPlainTone(period, Rate, plainCeiling)
}

// plainToneFor is the tone for the untuned path. There is no vendor's rule to play alarms flat, and Clearer
// speech has no bass lift to take down, so both stay out of it.
func (p *Player) plainToneFor() asp.Tone {
	want, _ := p.tone.Load().(asp.Tone)
	want.Peaks, _ = p.addonTone.Load().([asp.MaxTonePeaks]asp.Peak)
	return want
}
