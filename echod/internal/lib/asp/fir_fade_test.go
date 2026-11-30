package asp

import (
	"math"
	"testing"
)

// A change of filter fades over the set's frames: the first frame after it is the old filter alone,
// frame k has k/frames of the new one, and the new one plays alone after the last. The first filter
// chosen is taken at once.
func TestFIRFadesBetweenFilters(t *testing.T) {
	const frames, frame, block = 5, 64, 160
	taps := func(g float32) []float32 { h := make([]float32, 8); h[0] = g; return h }
	f := newFIR([][]float32{taps(1), taps(3)}, block)
	f.fade(frames, frame)

	x := make([]float32, block)
	one := func() []float32 {
		for i := range x {
			x[i] = 1
		}
		f.process(x)
		return append([]float32(nil), x...)
	}
	f.use(0)
	if y := one(); math.Abs(float64(y[block-1])-1) > 1e-5 {
		t.Fatalf("first filter faded in: %g", y[block-1])
	}
	f.use(1)
	var out []float32
	for range 3 {
		out = append(out, one()...)
	}
	for i, v := range out {
		k := min(i/frame, frames)
		want := 1 + 2*float32(k)/frames
		if math.Abs(float64(v-want)) > 1e-4 {
			t.Fatalf("sample %d after the change: %g, want %g", i, v, want)
		}
	}
	if f.fading {
		t.Error("still fading after the last frame")
	}
}

// A change during a fade carries on from the blend it had reached.
func TestFIRFadeRestartsFromTheBlend(t *testing.T) {
	const frames, frame, block = 4, 32, 64
	taps := func(g float32) []float32 { h := make([]float32, 4); h[0] = g; return h }
	f := newFIR([][]float32{taps(1), taps(5)}, block)
	f.fade(frames, frame)
	x := make([]float32, block)
	f.use(0)
	f.use(1)
	for i := range x {
		x[i] = 1
	}
	f.process(x) // two frames in: w = 0, then 1/4
	f.use(0)     // the blend playing at the change is 1 + 4*(2/4) = 3
	for i := range x {
		x[i] = 1
	}
	f.process(x)
	if math.Abs(float64(x[0])-3) > 1e-4 {
		t.Errorf("fade restarted from %g, want 3", x[0])
	}
}
