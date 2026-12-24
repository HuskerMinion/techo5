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
	pitchWin  = 640 // 40 ms, three periods of a low voice
	pitchStep = 160
	pitchLow  = 222 // the longest period, 72 Hz
	pitchHigh = 32  // the shortest, 500 Hz
	pitchSure = 0.7 // how alike one period and the next are in a voice
	pitchHeld = 12  // the steps in a row a pitch holds
)

// Voiced is whether somebody's voice is in pcm, 16 kHz.
func Voiced(pcm []int16) bool {
	x := smooth(smooth(pcm))
	loudest := 0.0
	for i := 0; i+Window <= len(x); i += Window / 2 {
		loudest = max(loudest, rms(x[i:i+Window]))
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

// smooth is pcm without what is far over a voice's pitch: the mean of each ten samples.
func smooth[T int16 | float64](pcm []T) []float64 {
	const over = 10
	out, sum := make([]float64, len(pcm)), 0.0
	for i, s := range pcm {
		sum += float64(s)
		if i >= over {
			sum -= float64(pcm[i-over])
		}
		out[i] = sum / over
	}
	return out
}

func rms(x []float64) float64 {
	sum := 0.0
	for _, v := range x {
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(x)))
}

// period is the period of win in samples, or 0 for none a voice has.
func period(win []float64) int {
	mean := 0.0
	for _, v := range win {
		mean += v
	}
	mean /= float64(len(win))
	alike := func(lag int) float64 {
		var both, a, b float64
		for i := lag; i < len(win); i++ {
			now, then := win[i]-mean, win[i-lag]-mean
			both += now * then
			a += then * then
			b += now * now
		}
		if a == 0 || b == 0 {
			return 0
		}
		return both / math.Sqrt(a*b)
	}
	// The first peak about as good as the best is the period, the later ones being its multiples. One
	// shorter than any voice's is a ring, of metal or of a timer.
	var peaks [pitchLow]float64
	best := 0.0
	before, here := alike(3), alike(4)
	for lag := 4; lag < pitchLow; lag++ {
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
