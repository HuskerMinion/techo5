package aec

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"os"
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

// darkSpeech is a recorded voice through a steep low-pass (four poles, a few hundred Hz): what reaches the
// reference in a call, where the far end is a voice heard across a room, is as dark as this or darker.
func darkSpeech(t *testing.T) []int16 {
	t.Helper()
	b, err := os.ReadFile("../mwwfront/testdata/hey_jarvis.wav")
	if err != nil {
		t.Fatal(err)
	}
	b = b[44:]
	out := make([]int16, len(b)/2)
	var y [4]float64
	for i := range out {
		x := float64(int16(binary.LittleEndian.Uint16(b[2*i:])))
		y[0] += 0.15 * (x - y[0])
		for k := 1; k < len(y); k++ {
			y[k] += 0.15 * (y[k-1] - y[k])
		}
		out[i] = int16(max(-32768, min(32767, 8*y[3])))
	}
	return out
}

// broadbandShare is the share of a signal's loud frames that BandCheck called broadband.
func broadbandShare(s []int16) float64 {
	var b BandCheck
	loud, yes := 0, 0
	for i := 0; i+320 <= len(s); i += 320 {
		f := s[i : i+320]
		bb := b.Frame(f)
		var ms float64
		for _, v := range f {
			ms += float64(v) * float64(v)
		}
		if ms/320 < 2.5e-8*32768*32768 {
			continue
		}
		loud++
		if bb {
			yes++
		}
	}
	return float64(yes) / float64(max(loud, 1))
}

// A call's far end counts as broadband: under the filter's own 8% bar no frame of it did, and the call's
// near-voice check never learned that its canceller had converged (#948). The call's Chime ring, two
// short two-tone bursts with soft edges, still never does.
func TestBandCheckCallAndChimeRing(t *testing.T) {
	if got := broadbandShare(darkSpeech(t)); got < 0.6 {
		t.Errorf("a call's far end counted as broadband in %.0f%% of its frames, want most", 100*got)
	}
	var ring []int16
	burst := func(f1, f2 float64, ms int) {
		n := 16000 * ms / 1000
		for i := range n {
			tt := float64(i) / 16000
			env := math.Min(1, math.Min(float64(i), float64(n-i))/160)
			ring = append(ring, int16(9000*env*(0.5*math.Sin(2*math.Pi*f1*tt)+0.5*math.Sin(2*math.Pi*f2*tt))))
		}
	}
	for range 3 {
		burst(660, 880, 350)
		ring = append(ring, make([]int16, 16000*150/1000)...)
		burst(880, 1100, 350)
		ring = append(ring, make([]int16, 2*16000)...)
	}
	if got := broadbandShare(ring); got != 0 {
		t.Errorf("the Chime ring counted as broadband in %.0f%% of its frames", 100*got)
	}
}
