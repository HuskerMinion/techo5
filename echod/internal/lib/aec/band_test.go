package aec

import (
	"math"
	"math/rand/v2"
	"testing"
)

// A two-tone chime is narrowband and white-ish noise is broadband; silence is neither.
func TestBandCheck(t *testing.T) {
	frame := make([]int16, 320)
	var tone BandCheck
	var last bool
	for f := range 50 {
		for i := range frame {
			tt := float64(f*len(frame)+i) / 16000
			frame[i] = int16(3000 * (math.Sin(2*math.Pi*660*tt) + math.Sin(2*math.Pi*880*tt)))
		}
		last = tone.Frame(frame)
	}
	if last {
		t.Error("a 660+880 Hz chime counted as broadband")
	}
	var noise BandCheck
	rng := rand.New(rand.NewPCG(3, 4))
	for range 50 {
		var lp float64
		for i := range frame {
			lp = 0.5*lp + rng.NormFloat64()
			frame[i] = int16(2000 * lp)
		}
		last = noise.Frame(frame)
	}
	if !last {
		t.Error("noise did not count as broadband")
	}
	// A chime's onset is not broadband either, before the predictor has locked on.
	var onset BandCheck
	for f := range 3 {
		for i := range frame {
			tt := float64(f*len(frame)+i) / 16000
			frame[i] = int16(3000 * (math.Sin(2*math.Pi*660*tt) + math.Sin(2*math.Pi*880*tt)))
		}
		if onset.Frame(frame) {
			t.Errorf("a chime's frame %d counted as broadband", f)
		}
	}
	var quiet BandCheck
	clear(frame)
	if quiet.Frame(frame) {
		t.Error("silence counted as broadband")
	}
}
