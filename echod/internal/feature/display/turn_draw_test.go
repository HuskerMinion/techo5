//go:build !dot

package display

import (
	"math"
	"testing"
	"time"
)

// eqVoice is a made-up voice's spectrum: most of it low, a little higher up.
func eqVoice(amp float64, seed int) (level, peak []float64) {
	level, peak = make([]float64, eqBands), make([]float64, eqBands)
	for i := range level {
		f := float64(i) / (eqBands - 1)
		env := 0.85*math.Exp(-(f-0.28)*(f-0.28)/0.05) + 0.25*math.Exp(-(f-0.62)*(f-0.62)/0.02)
		wobble := 0.75 + 0.5*math.Abs(math.Sin(float64(i*7+seed)))
		level[i] = min(1, max(0.04, amp*env*wobble))
		peak[i] = min(1, level[i]+0.06+0.1*math.Abs(math.Cos(float64(i*3+seed))))
	}
	return level, peak
}

// A frame's wait is what is left of its period after the frame itself, and never less than the frame took
// or than turnBreath.
func TestTurnPaceCountsFromTheStartOfTheFrame(t *testing.T) {
	const every = 40 * time.Millisecond
	for _, c := range []struct{ took, want time.Duration }{
		{0, every},
		{15 * time.Millisecond, 25 * time.Millisecond},
		{25 * time.Millisecond, 25 * time.Millisecond},
		{every, every},
		{300 * time.Millisecond, 300 * time.Millisecond},
	} {
		if got := turnPace(every, c.took); got != c.want {
			t.Errorf("turnPace(%v, %v) = %v, want %v", every, c.took, got, c.want)
		}
	}
	if got := turnPace(10*time.Millisecond, 5*time.Millisecond); got != turnBreath {
		t.Errorf("turnPace(10ms, 5ms) = %v, want turnBreath (%v)", got, turnBreath)
	}
}

// With a pack over a page, a faster page or light keeps its pace, but never below the rest a slow frame
// earned (the time it took), nor below turnBreath.
func TestPackPaceKeepsTheRestAFrameEarned(t *testing.T) {
	ms := time.Millisecond
	for _, c := range []struct{ next, every, took, want time.Duration }{
		{time.Second, 100 * ms, 10 * ms, 90 * ms}, // the pack's own pace
		{50 * ms, 100 * ms, 10 * ms, 50 * ms},     // a faster page keeps its pace
		{100 * ms, 100 * ms, 200 * ms, 200 * ms},  // a slow frame rests as long as it took, cue or not
		{20 * ms, 33 * ms, 5 * ms, 20 * ms},       // rainbow's breath
		{time.Second, 33 * ms, 1 * ms, 32 * ms},
		{1 * ms, 33 * ms, 1 * ms, turnBreath},
	} {
		if got := packPace(c.next, c.every, c.took); got != c.want {
			t.Errorf("packPace(%v, %v, %v) = %v, want %v", c.next, c.every, c.took, got, c.want)
		}
	}
}
