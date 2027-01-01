package mic

import (
	"math"
	"testing"
	"time"
)

// A filter that knows a loud echo path, in a room where hardly any echo comes back, puts its wrong guess
// into the sound. With learning off it can't put itself right, and the microphone is handed on instead.
func TestAFilterThatMakesItLouderIsPassedOver(t *testing.T) {
	eachChimeFilter(t, func(t *testing.T, cascaded bool) {
		r := newChimeRoom(t, cascaded, 6)
		r.play(speechLikeFarEnd(6*Rate, -25, 6*Rate, 11), nil)
		if r.c.louder.frames > 5 {
			t.Errorf("a filter that works was passed over for %d frames", r.c.louder.frames)
		}
		r.quiet(time.Second)
		for k := range r.path {
			r.path[k] *= 0.03 // 30 dB less echo
		}
		if db := r.wake(false, nil); db < -8 {
			t.Errorf("the wake sound came out %.1f dB louder than it went in", -db)
		}
	})
}

// The switch, and what it leaves alone.
func TestLouderSwitches(t *testing.T) {
	level := func(v int16) []int16 {
		s := make([]int16, FrameSamples)
		for i := range s {
			s[i] = v
		}
		return s
	}
	var l louder
	out := level(900)
	l.fix(level(1000), out)
	if out[0] != 900 || out[FrameSamples-1] != 900 || l.frames != 0 {
		t.Fatalf("a quieter output was changed: %d, %d", out[0], out[FrameSamples-1])
	}
	for range 4 {
		out = level(8000)
		l.fix(level(1000), out)
	}
	if out[0] != 1000 || out[FrameSamples-1] != 1000 || l.frames == 0 {
		t.Fatalf("a louder output was kept: %d, %d", out[0], out[FrameSamples-1])
	}
	for i := 0; l.passing; i++ {
		if i > 20 {
			t.Fatal("never went back to the filter")
		}
		out = level(100)
		l.fix(level(1000), out)
	}
	// The frame it went back on fades from the microphone to the filter without a step.
	if out[0] != 1000 || out[FrameSamples-1] != 100 {
		t.Errorf("faded from %d to %d, want 1000 to 100", out[0], out[FrameSamples-1])
	}
	for i := 1; i < len(out); i++ {
		if math.Abs(float64(out[i])-float64(out[i-1])) > 20 {
			t.Fatalf("a step of %d at %d", out[i]-out[i-1], i)
		}
	}
	silent := level(0)
	l.fix(level(0), silent)
	if l.passing {
		t.Error("two silent frames switched it")
	}
	if n := testing.AllocsPerRun(100, func() { l.fix(silent, out) }); n != 0 {
		t.Errorf("%v allocations a frame", n)
	}
}
