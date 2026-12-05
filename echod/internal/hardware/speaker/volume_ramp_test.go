package speaker

import (
	"encoding/binary"
	"math"
	"testing"
)

// A change of volume ramps across the next period from where the last one ended, rather than stepping
// at its start; a steady volume plays every sample at it.
func TestAVolumeChangeRampsAcrossAPeriod(t *testing.T) {
	p := newTestPlayer()
	p.out = OutputSpeaker
	p.outNow.Store(OutputSpeaker)
	buf := make([]byte, period*Channels*2)
	left := func(j int) float64 { return float64(int16(binary.LittleEndian.Uint16(buf[j*Channels*2:]))) }

	queueChannel(p, 10000, 10000)
	p.fill(buf)
	steady := left(0)
	for j := range period {
		if left(j) != steady {
			t.Fatalf("a steady volume: sample %d is %g, not %g", j, left(j), steady)
		}
	}

	p.volume.Store(math.Float32bits(0.5))
	queueChannel(p, 10000, 10000)
	p.fill(buf)
	step := steady / 2 / period
	if left(0) < steady-step-1 {
		t.Errorf("the period starts at %g, a step down from %g", left(0), steady)
	}
	if got := left(period - 1); math.Abs(got-steady/2) > 1 {
		t.Errorf("the period ends at %g, not %g", got, steady/2)
	}
	for j := 1; j < period; j++ {
		if d := left(j-1) - left(j); d < -1 || d > step+1 {
			t.Fatalf("sample %d moves %g from the one before", j, d)
		}
	}
}

// When a louder ring ends over quieter music on a post-gain chain (Show-shaped: no volume curve of
// its own), mediaK jumps back to 1 at the start of the period. The output gain must step with it
// rather than ramping down from the ring's gain, or music blasts for the length of the period.
func TestARingEndingDoesNotBlastMusic(t *testing.T) {
	p := newTestPlayer()
	p.out = OutputSpeaker
	p.outNow.Store(OutputSpeaker)
	p.step.Store(2)
	p.volume.Store(math.Float32bits(p.gainFor(2)))
	p.bellStep.Store(VolumeSteps)

	buf := make([]byte, period*Channels*2)
	peak := func() float64 {
		var m float64
		for j := range period {
			if a := math.Abs(float64(int16(binary.LittleEndian.Uint16(buf[j*Channels*2:])))); a > m {
				m = a
			}
		}
		return m
	}

	// Steady music at step 2.
	p.bed = make([]int16, period*Channels)
	for i := range p.bed {
		p.bed[i] = 10000
	}
	p.fill(buf)
	steady := peak()
	if steady == 0 {
		t.Fatal("steady music produced silence")
	}

	// Ring at full step over the same music.
	p.ringing.Store(true)
	p.bed = make([]int16, period*Channels)
	for i := range p.bed {
		p.bed[i] = 10000
	}
	p.fill(buf)

	// Ring ends: music must return at its steady level, never spiking toward the ring's gain.
	p.ringing.Store(false)
	p.bed = make([]int16, period*Channels)
	for i := range p.bed {
		p.bed[i] = 10000
	}
	p.fill(buf)
	if got := peak(); got > steady+2 {
		t.Fatalf("after ring ended, music peaked at %g, steady was %g (%.1f dB overshoot)",
			got, steady, 20*math.Log10(got/steady))
	}
}
