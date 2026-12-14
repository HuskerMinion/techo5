package speaker

import (
	"math"
	"sync"
)

// Siren sounds: what a critical notification can ring with when it says what kind of danger it is
// about (notify_siren). Each is made here, in code, so nothing is recorded or licensed, and each
// follows the pattern people already know from the alarm of its kind, so a fire sounds like a
// smoke alarm and not like a timer:
//
//   - fire: the temporal-three pattern of smoke alarms (ISO 8201, NFPA 72): three half-second
//     beeps half a second apart, then a second and a half of quiet. The beeps are a 520 Hz square
//     wave, the low-frequency signal NFPA 72 asks for in sleeping rooms because it wakes people a
//     high beep does not.
//   - co: the temporal-four pattern of carbon monoxide alarms (NFPA 720, UL 2034): four tenth-second
//     beeps a tenth apart, then five seconds of quiet, so it is not taken for fire.
//   - burglary: a yelp, a fast rising sweep over and over, as a burglar alarm's siren.
//   - water: three short falling blips, then quiet: urgent, but plainly not fire or a break-in.
//
// Each can be a recording of the owner's own instead (siren_<name>.wav in SoundsDir).

// SirenCritical is the siren name for a critical notification's own ring, the default.
const SirenCritical = "critical"

var (
	ClipSirenFire     = &Clip{file: "siren_fire"}
	ClipSirenCO       = &Clip{file: "siren_co"}
	ClipSirenBurglary = &Clip{file: "siren_burglary"}
	ClipSirenWater    = &Clip{file: "siren_water"}
)

// sirens are the siren sounds after the default, in the order they are offered. Each is one round
// of the pattern, repeated while it rings (ring/bell.go). A round longer than the bell's two
// seconds is followed by ringBreath, 0.7 s, before the next; the rests at the end of each round
// are cut by that much so the quiet between rounds comes out as the standard asks. The yelp is two
// seconds exactly, so its rounds follow on with no gap at all.
var sirens = []struct {
	name  string
	clip  *Clip
	notes func() []Note
}{
	{"fire", ClipSirenFire, sync.OnceValue(func() []Note {
		beep := Synth(squareBeep(520, 500))
		return []Note{beep, {Ms: 500}, beep, {Ms: 500}, beep, {Ms: 1500 - 700}}
	})},
	{"co", ClipSirenCO, sync.OnceValue(func() []Note {
		beep := Synth(squareBeep(520, 100))
		return []Note{beep, {Ms: 100}, beep, {Ms: 100}, beep, {Ms: 100}, beep, {Ms: 5000 - 700}}
	})},
	{"burglary", ClipSirenBurglary, sync.OnceValue(func() []Note {
		// Eight sweeps of 250 ms: two seconds, the bell's own round.
		sweep := Synth(sweepSamples(700, 1600, 250, 3))
		notes := make([]Note, 8)
		for i := range notes {
			notes[i] = sweep
		}
		return notes
	})},
	{"water", ClipSirenWater, sync.OnceValue(func() []Note {
		blip := Synth(sweepSamples(1400, 700, 120, 1))
		return []Note{blip, {Ms: 80}, blip, {Ms: 80}, blip}
	})},
}

// SirenSounds lists the siren names in the order they are offered, the default first.
func SirenSounds() []string {
	names := []string{SirenCritical}
	for _, s := range sirens {
		names = append(names, s.name)
	}
	return names
}

// SirenSound is one round of the named siren: the owner's recording for it where there is one,
// else the one made here. It says false for a name that is not a siren, critical included, which
// rings with the critical notification's own tone.
func SirenSound(name string) ([]Note, bool) {
	for _, s := range sirens {
		if s.name == name {
			return ownOr(s.clip, s.notes()), true
		}
	}
	return nil, false
}

// squareBeep is a square wave at freq for ms, made of its first odd harmonics only, so it is harsh
// without aliasing, with 5 ms fades so the beep starts and stops without a click.
func squareBeep(freq float64, ms int) []int16 {
	n := ms * Rate / 1000
	out := make([]int16, n)
	for i := range out {
		t := float64(i) / Rate
		var v float64
		for h := 1; h <= 7; h += 2 {
			v += math.Sin(2*math.Pi*freq*float64(h)*t) / float64(h)
		}
		out[i] = int16(math.Round(v * fade(i, n) * 0.8 * math.MaxInt16 / 1.2))
	}
	return out
}

// sweepSamples is a tone gliding from one frequency to another over ms, with harmonics up to the
// odd harmonic given (1 for a pure tone), and the same fades as squareBeep.
func sweepSamples(from, to float64, ms, harmonics int) []int16 {
	n := ms * Rate / 1000
	out := make([]int16, n)
	var phase float64
	for i := range out {
		f := from + (to-from)*float64(i)/float64(n)
		phase += 2 * math.Pi * f / Rate
		var v float64
		for h := 1; h <= harmonics; h += 2 {
			v += math.Sin(phase*float64(h)) / float64(h)
		}
		out[i] = int16(math.Round(v * fade(i, n) * 0.8 * math.MaxInt16 / 1.2))
	}
	return out
}

// fade is the gain at sample i of n: up over the first 5 ms, down over the last 5 ms, 1 between.
func fade(i, n int) float64 {
	edge := 5 * Rate / 1000
	switch {
	case i < edge:
		return float64(i) / float64(edge)
	case n-1-i < edge:
		return float64(n-1-i) / float64(edge)
	}
	return 1
}
