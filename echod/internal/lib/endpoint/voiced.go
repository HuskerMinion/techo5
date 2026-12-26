package endpoint

import (
	"math"
	"slices"
	"time"
)

// Telling somebody's voice from a thud or a clatter, for when speech-to-text wrote a word that it also
// writes for noise: a voice holds a pitch for a tenth of a second and more in any such word.
//
// Measured with "yeah", "you", "thank you" and seven more in six voices, 55 of 60 are told as a voice; a
// thud and a bump a Show 8 took for "Yeah" and "You" are not. A thing that rings low can still pass.

const (
	// In samples at 8 kHz, half of what the microphone gives: a pitch needs no more, at a quarter the work.
	pitchWin  = 320 // 40 ms, three periods of a low voice
	pitchStep = 80
	pitchLow  = 111 // the longest period, 72 Hz
	pitchHigh = 16  // the shortest, 500 Hz
	pitchSure = 0.7 // how alike one period and the next are in a voice
	pitchHeld = 12  // the steps in a row a pitch holds
)

// Voiced is whether somebody's voice is in pcm, 16 kHz.
func Voiced(pcm []int16) bool {
	x := halved(pcm)
	loudest := float32(0)
	for i := 0; i+Window/2 <= len(x); i += Window / 4 {
		loudest = max(loudest, rms(x[i:i+Window/2]))
	}
	floor := max(loudest/10, 15)
	run, last := 0, 0
	for i := 0; i+pitchWin <= len(x); i += pitchStep {
		p := 0
		if win := x[i : i+pitchWin]; rms(win) > floor {
			p = period(win)
		}
		switch {
		case p == 0:
			run = 0
		case run > 0 && math.Abs(float64(p-last)) <= 0.12*float64(last):
			run++
		default:
			run = 1
		}
		if last = p; run >= pitchHeld {
			return true
		}
	}
	return false
}

// Loud is how long pcm, 16 kHz, is well over its own quiet: about how long somebody could have been
// speaking in it. The gaps between words are not counted, nor is speech nearly as quiet as the room.
func Loud(pcm []int16) time.Duration {
	const win = 320 // 20 ms
	var levels []float64
	for i := 0; i+win <= len(pcm); i += win {
		var sum float64
		for _, s := range pcm[i : i+win] {
			sum += float64(s) * float64(s)
		}
		levels = append(levels, math.Sqrt(sum/win))
	}
	if len(levels) == 0 {
		return 0
	}
	sorted := slices.Clone(levels)
	slices.Sort(sorted)
	over := max(2.5*max(sorted[len(sorted)/5], 20), sorted[len(sorted)-1]/20)
	n := 0
	for _, l := range levels {
		if l > over {
			n++
		}
	}
	return time.Duration(n) * 20 * time.Millisecond
}

// halved is every other sample of pcm without what is far over a voice's pitch: the mean of each ten
// samples, twice.
func halved(pcm []int16) []float32 {
	const over = 10
	out := make([]float32, 0, len(pcm)/2+1)
	var once [over]int32
	var sum, twice int32
	for i, s := range pcm {
		sum += int32(s)
		if i >= over {
			sum -= int32(pcm[i-over])
		}
		twice += sum - once[i%over]
		once[i%over] = sum
		if i%2 == 0 {
			out = append(out, float32(twice)/(over*over))
		}
	}
	return out
}

func rms(x []float32) float32 {
	var sum float32
	for _, v := range x {
		sum += v * v
	}
	return float32(math.Sqrt(float64(sum / float32(len(x)))))
}

// period is the period of win in samples, or 0 for none a voice has.
func period(win []float32) int {
	var x [pitchWin]float32
	var energy [pitchWin + 1]float32 // of the samples before each
	mean := float32(0)
	for _, v := range win {
		mean += v
	}
	mean /= pitchWin
	for i, v := range win {
		x[i] = v - mean
		energy[i+1] = energy[i] + x[i]*x[i]
	}
	alike := func(lag int) float32 {
		now, then := x[lag:], x[:pitchWin-lag]
		both := float32(0)
		for i, v := range then {
			both += v * now[i]
		}
		a, b := energy[pitchWin-lag], energy[pitchWin]-energy[lag]
		if a <= 0 || b <= 0 {
			return 0
		}
		return both / float32(math.Sqrt(float64(a)*float64(b)))
	}
	// The first peak about as good as the best is the period, the later ones being its multiples. One
	// shorter than any voice's is a ring, of metal or of a timer.
	var peaks [pitchLow]float32
	best := float32(0)
	before, here := alike(1), alike(2)
	for lag := 2; lag < pitchLow; lag++ {
		after := alike(lag + 1)
		if here > before && here >= after {
			peaks[lag] = here
			best = max(best, here)
		}
		before, here = here, after
	}
	if best < pitchSure {
		return 0
	}
	for lag, c := range peaks {
		if c >= 0.9*best {
			if lag < pitchHigh {
				return 0
			}
			return lag
		}
	}
	return 0
}
