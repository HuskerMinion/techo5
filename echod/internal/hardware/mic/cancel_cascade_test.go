package mic

import (
	"math"
	"math/rand"
	"testing"
)

// The cascade cancels a room's echo, passes SetAdapting to both its filters, and is what newFilter
// builds only where freqCancel says.
func TestCascadeCancels(t *testing.T) {
	c, err := newCascade(1024)
	if err != nil {
		t.Fatal(err)
	}
	if c.Taps() != 1024 {
		t.Errorf("taps %d", c.Taps())
	}

	rng := rand.New(rand.NewSource(4))
	const frame, n = 320, 16000 * 6
	ref := make([]int16, n)
	var lp float64
	for i := range ref {
		lp = 0.9*lp + rng.NormFloat64()
		ref[i] = int16(max(-32767, min(32767, lp*1500)))
	}
	mic := make([]int16, n)
	for i := range mic {
		var acc float64
		for k, h := range []float64{0, 0, 0, 0, 0, 0.4, -0.2, 0.1} {
			if i-k >= 0 {
				acc += h * float64(ref[i-k])
			}
		}
		mic[i] = int16(acc + rng.NormFloat64()*3)
	}
	for at := 0; at+frame <= n; at += frame {
		if _, err := c.Process(mic[at:at+frame], ref[at:at+frame]); err != nil {
			t.Fatal(err)
		}
	}
	if e := c.ERLE(); math.IsNaN(e) || e < 15 {
		t.Errorf("ERLE %.1f dB after six seconds of echo", e)
	}

	c.SetAdapting(false)
	if c.Adapting() || c.freq.Adapting() || c.tail.Adapting() {
		t.Error("SetAdapting(false) left a filter learning")
	}
	c.SetAdapting(true)
	if !c.freq.Adapting() || !c.tail.Adapting() {
		t.Error("SetAdapting(true) left a filter held")
	}

	if _, err := c.Process(make([]int16, 100), make([]int16, 100)); err == nil {
		t.Error("a frame of 100 samples, not whole blocks, was taken")
	}

	f, err := newFilter(1024)
	if err != nil {
		t.Fatal(err)
	}
	if _, isCascade := f.(*cascade); isCascade != freqCancel {
		t.Errorf("newFilter built a %T with freqCancel %v", f, freqCancel)
	}
}

// TestCascadeHandoverAndDoubleTalk checks Finding 6: the 256-tap time-domain tail runs without the
// converged-freeze DTD so it never freezes with stale weights or injects echo when aec.Freq
// converges, while double talk (including #484 quiet-ref / loud-near-end) still preserves voice.
func TestCascadeHandoverAndDoubleTalk(t *testing.T) {
	c, err := newCascade(1024)
	if err != nil {
		t.Fatal(err)
	}

	rng := rand.New(rand.NewSource(17))
	const (
		frame    = 320
		trainSec = 6
		dtSec    = 2
		afterSec = 2
		total    = (trainSec + dtSec + afterSec) * 16000
	)
	ref := make([]int16, total)
	var lp float64
	for i := range ref {
		lp = 0.85*lp + rng.NormFloat64()
		ref[i] = int16(max(-32767, min(32767, lp*1800)))
	}
	h := make([]float64, 120)
	h[12] = 0.5
	for k := 13; k < len(h); k++ {
		h[k] = (rng.Float64()*2 - 1) * 0.15 * math.Exp(-float64(k-12)/25)
	}
	echo := make([]int16, total)
	for i := range echo {
		var acc float64
		for k, coeff := range h {
			if i-k >= 0 {
				acc += coeff * float64(ref[i-k])
			}
		}
		echo[i] = int16(max(-32767, min(32767, acc+rng.NormFloat64()*5)))
	}

	// Phase 1: train from cold start. Check ERLE each second so a 250 ms echo-injection spike when
	// Freq hands over to tail would show up as an ERLE regression.
	trainN := trainSec * 16000
	trainOut := make([]int16, 0, trainN)
	for at := 0; at < trainN; at += frame {
		out, err := c.Process(echo[at:at+frame], ref[at:at+frame])
		if err != nil {
			t.Fatal(err)
		}
		trainOut = append(trainOut, out...)
	}
	var perSec []float64
	for s := 0; s < trainSec; s++ {
		var dSq, eSq float64
		for i := s * 16000; i < (s+1)*16000; i++ {
			dSq += float64(echo[i]) * float64(echo[i])
			eSq += float64(trainOut[i]) * float64(trainOut[i])
		}
		perSec = append(perSec, 10*math.Log10(dSq/max(eSq, 1)))
	}
	t.Logf("cascade convergence ERLE by second: %.1f", perSec)
	if perSec[len(perSec)-1] < 18 {
		t.Fatalf("cascade steady ERLE %.1f dB, want >= 18 dB", perSec[len(perSec)-1])
	}
	for s := 2; s < len(perSec); s++ {
		if perSec[s] < perSec[s-1]-3 {
			t.Fatalf("cascade ERLE regressed from %.1f dB to %.1f dB at second %d (tail injection/freeze)",
				perSec[s-1], perSec[s], s)
		}
	}

	// Phase 2: double talk with quiet far-end reference (#484 regime) and loud near-end voice.
	dtN := dtSec * 16000
	quietRef := make([]int16, dtN)
	near := make([]int16, dtN)
	dtMic := make([]int16, dtN)
	for i := range dtN {
		quietRef[i] = int16((rng.Float64()*2 - 1) * 120)
		tm := float64(i) / 16000
		env := 0.5 + 0.5*math.Sin(2*math.Pi*2.5*tm)
		v := 0.5*math.Sin(2*math.Pi*220*tm) + 0.3*math.Sin(2*math.Pi*440*tm+0.4) + 0.2*math.Sin(2*math.Pi*880*tm+1.1)
		near[i] = int16(7000 * env * v)
		var e float64
		for k, coeff := range h {
			if i-k >= 0 {
				e += coeff * float64(quietRef[i-k])
			}
		}
		dtMic[i] = int16(max(-32767, min(32767, e+float64(near[i]))))
	}
	dtOut := make([]int16, 0, dtN)
	for at := 0; at < dtN; at += frame {
		out, err := c.Process(dtMic[at:at+frame], quietRef[at:at+frame])
		if err != nil {
			t.Fatal(err)
		}
		dtOut = append(dtOut, out...)
	}
	var ab, aa, bb float64
	for i := 1600; i < dtN; i++ {
		fa, fb := float64(dtOut[i]), float64(near[i])
		ab += fa * fb
		aa += fa * fa
		bb += fb * fb
	}
	corr := ab / math.Sqrt(aa*bb)
	t.Logf("cascade quiet-ref double-talk near correlation: %.4f", corr)
	if corr < 0.95 {
		t.Fatalf("cascade double-talk correlation %.4f, want >= 0.95", corr)
	}

	// Phase 3: verify echo cancellation stays high right after double talk.
	start := trainN + dtN
	var postD, postE float64
	for at := start; at < total; at += frame {
		out, err := c.Process(echo[at:at+frame], ref[at:at+frame])
		if err != nil {
			t.Fatal(err)
		}
		if at >= start+16000 {
			for i := range out {
				postD += float64(echo[at+i]) * float64(echo[at+i])
				postE += float64(out[i]) * float64(out[i])
			}
		}
	}
	postERLE := 10 * math.Log10(postD/max(postE, 1))
	t.Logf("cascade post-DT ERLE: %.1f dB", postERLE)
	if postERLE < 18 {
		t.Fatalf("cascade post-DT ERLE %.1f dB, want >= 18 dB", postERLE)
	}
}

// A muted mic (all zeros) on the Dot 5's cascade hands on silence while playback goes on, after the
// filters have learned the room: the frequency stage's minus-estimate must not come out as if heard.
func TestCascadeMutedMicIsSilent(t *testing.T) {
	c, err := newCascade(1024)
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(7))
	const frame = 320
	ref := make([]int16, frame)
	mic := make([]int16, frame)
	for f := 0; f < 300; f++ {
		for i := range ref {
			ref[i] = int16(rng.NormFloat64() * 3000)
			mic[i] = ref[i] / 3
		}
		if _, err := c.Process(mic, ref); err != nil {
			t.Fatal(err)
		}
	}
	clear(mic)
	for f := 0; f < 20; f++ {
		for i := range ref {
			ref[i] = int16(rng.NormFloat64() * 3000)
		}
		out, err := c.Process(mic, ref)
		if err != nil {
			t.Fatal(err)
		}
		for i, v := range out {
			if v != 0 {
				t.Fatalf("frame %d sample %d: a muted mic handed on %d", f, i, v)
			}
		}
	}
}
