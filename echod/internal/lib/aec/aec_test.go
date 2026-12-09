package aec

import (
	"math"
	"math/rand/v2"
	"strconv"
	"sync"
	"testing"
)

const frame = 320

// echoed passes ref through h and returns it as a microphone signal would arrive.
func echoed(ref []int16, h []float64) []int16 {
	out := make([]int16, len(ref))
	for i := range ref {
		var v float64
		for k, c := range h {
			if i-k >= 0 {
				v += c * float64(ref[i-k])
			}
		}
		out[i] = int16(v)
	}
	return out
}

func noiseAt(n int, amp float64, seed uint64) []int16 {
	out := make([]int16, n)
	r := rand.New(rand.NewPCG(seed, 7))
	for i := range out {
		out[i] = int16((r.Float64()*2 - 1) * amp)
	}
	return out
}

// erle is measured directly from the signals rather than trusting the Canceller's own report.
func erle(mic, out []int16) float64 {
	var d, e float64
	for i := range mic {
		d += float64(mic[i]) * float64(mic[i])
		e += float64(out[i]) * float64(out[i])
	}
	if e == 0 {
		return math.Inf(1)
	}
	return 10 * math.Log10(d/e)
}

// run feeds everything through in frames, and returns the output of the last part only, with the
// filter frozen for it. Scoring on data the filter is still adapting to would be in-sample.
func run(t *testing.T, c *Canceller, mic, ref []int16, holdOut int) (gotMic, gotOut []int16) {
	t.Helper()

	split := len(mic) - holdOut
	for i := 0; i < len(mic); i += frame {
		end := min(i+frame, len(mic))
		if i >= split {
			c.SetAdapting(false)
		}

		out, err := c.Process(mic[i:end], ref[i:end])
		if err != nil {
			t.Fatal(err)
		}
		if i >= split {
			gotOut = append(gotOut, out...)
			gotMic = append(gotMic, mic[i:end]...)
		}
	}
	return gotMic, gotOut
}

// A pure delay is the easiest path there is, and the filter has to reach past it: the delay here is
// longer than the hardware's ~30 samples.
func TestCancelsAPureDelay(t *testing.T) {
	c, err := New(Config{Taps: 128, Mu: 0.5})
	if err != nil {
		t.Fatal(err)
	}

	h := make([]float64, 40)
	h[30] = 0.5

	ref := noiseAt(48000, 8000, 1)
	mic := echoed(ref, h)

	gotMic, gotOut := run(t, c, mic, ref, 8000)
	if got := erle(gotMic, gotOut); got < 30 {
		t.Fatalf("erle %.1f dB on a pure delay, want at least 30", got)
	}
}

// A decaying random tail is the real shape: the measurement on the device showed the echo spread
// over tens of milliseconds rather than arriving as one reflection.
func TestCancelsADispersiveTail(t *testing.T) {
	c, err := New(Config{Taps: 512, Mu: 0.5})
	if err != nil {
		t.Fatal(err)
	}

	r := rand.New(rand.NewPCG(3, 9))
	h := make([]float64, 300)
	for k := 30; k < len(h); k++ {
		h[k] = (r.Float64()*2 - 1) * 0.4 * math.Exp(-float64(k-30)/80)
	}

	ref := noiseAt(160000, 8000, 2)
	mic := echoed(ref, h)

	gotMic, gotOut := run(t, c, mic, ref, 16000)
	if got := erle(gotMic, gotOut); got < 20 {
		t.Fatalf("erle %.1f dB on a dispersive tail, want at least 20", got)
	}
}

// The filter must not treat a talking room as an echo of silence. This is the failure that matters:
// adapting against a silent reference drives the coefficients anywhere at all.
func TestSilentReferenceDoesNotDiverge(t *testing.T) {
	c, err := New(Config{Taps: 256, Mu: 0.5})
	if err != nil {
		t.Fatal(err)
	}

	ref := make([]int16, 48000)
	mic := noiseAt(48000, 6000, 4)

	for i := 0; i < len(mic); i += frame {
		end := min(i+frame, len(mic))
		out, err := c.Process(mic[i:end], ref[i:end])
		if err != nil {
			t.Fatal(err)
		}
		for j := range out {
			if out[j] != mic[i+j] {
				t.Fatalf("output changed with no reference: mic %d became %d", mic[i+j], out[j])
			}
		}
	}

	for k, v := range c.w {
		if v != 0 {
			t.Fatalf("filter learned something from silence: w[%d] = %v", k, v)
		}
	}
}

// Near-end speech over the echo is what freezing exists for. A filter that keeps adapting through it
// is fitting the wrong signal, so it should end up worse than one that was told to stop.
func TestFreezingSurvivesDoubleTalk(t *testing.T) {
	h := make([]float64, 80)
	for k := 30; k < len(h); k++ {
		h[k] = 0.3 * math.Exp(-float64(k-30)/20)
	}

	ref := noiseAt(96000, 8000, 5)
	echo := echoed(ref, h)

	// Train both on echo alone.
	train := 64000
	var cs [2]*Canceller
	for i := range cs {
		c, err := New(Config{Taps: 256, Mu: 0.5})
		if err != nil {
			t.Fatal(err)
		}
		for j := 0; j < train; j += frame {
			if _, err := c.Process(echo[j:j+frame], ref[j:j+frame]); err != nil {
				t.Fatal(err)
			}
		}
		cs[i] = c
	}

	// Then put a loud voice on top, one still adapting and one frozen.
	voice := noiseAt(len(ref), 9000, 6)
	both := make([]int16, len(ref))
	for i := range both {
		both[i] = echo[i] + voice[i]
	}
	cs[1].SetAdapting(false)

	// Measure how well each still cancels the echo afterwards, on echo alone.
	var got [2]float64
	for i, c := range cs {
		for j := train; j < len(both); j += frame {
			if _, err := c.Process(both[j:j+frame], ref[j:j+frame]); err != nil {
				t.Fatal(err)
			}
		}
		c.SetAdapting(false)

		var mics, outs []int16
		for j := 0; j < 16000; j += frame {
			out, err := c.Process(echo[j:j+frame], ref[j:j+frame])
			if err != nil {
				t.Fatal(err)
			}
			outs = append(outs, out...)
			mics = append(mics, echo[j:j+frame]...)
		}
		got[i] = erle(mics, outs)
	}

	if got[1] <= got[0] {
		t.Fatalf("freezing did not help through double talk: adapting %.1f dB, frozen %.1f dB", got[0], got[1])
	}
}

func TestResetForgets(t *testing.T) {
	c, err := New(Config{Taps: 128, Mu: 0.5})
	if err != nil {
		t.Fatal(err)
	}

	h := make([]float64, 40)
	h[30] = 0.5
	ref := noiseAt(32000, 8000, 7)
	mic := echoed(ref, h)

	for i := 0; i+frame <= len(mic); i += frame {
		if _, err := c.Process(mic[i:i+frame], ref[i:i+frame]); err != nil {
			t.Fatal(err)
		}
	}
	if c.ERLE() <= 0 {
		t.Fatal("nothing was canceled before the reset")
	}

	c.Reset()
	if c.ERLE() != 0 {
		t.Fatalf("ERLE survived a reset: %v", c.ERLE())
	}
	for k, v := range c.w {
		if v != 0 {
			t.Fatalf("the filter survived a reset: w[%d] = %v", k, v)
		}
	}

	// Only the first sample is a guarantee. Reset does not stop it learning, so by the end of this
	// same frame it has started predicting again, which is what it should do.
	out, err := c.Process(mic[:frame], ref[:frame])
	if err != nil {
		t.Fatal(err)
	}
	if out[0] != mic[0] {
		t.Fatalf("the filter still canceled the first sample after a reset: %d became %d", mic[0], out[0])
	}
}

// BenchmarkProcess is in units that mean something on the device: a frame is 20 ms of audio, so
// ns/op divided by 20,000,000 is the fraction of one core the filter costs while audio is playing.
func BenchmarkProcess(b *testing.B) {
	for _, taps := range []int{256, 512, 1024, 2048} {
		c, err := New(Config{Taps: taps, Mu: 0.3})
		if err != nil {
			b.Fatal(err)
		}

		mic, ref := noiseAt(frame, 6000, 1), noiseAt(frame, 8000, 2)

		b.Run(strconv.Itoa(taps), func(b *testing.B) {
			for range b.N {
				if _, err := c.Process(mic, ref); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/200000, "%core")
		})
	}
}

func TestRejectsBadConfigAndLengths(t *testing.T) {
	for _, cfg := range []Config{{Taps: 0, Mu: 0.3}, {Taps: -1, Mu: 0.3}, {Taps: 64, Mu: 0}, {Taps: 64, Mu: 2}} {
		if _, err := New(cfg); err == nil {
			t.Errorf("New(%+v) was accepted", cfg)
		}
	}

	c, err := New(Config{Taps: 64, Mu: 0.3})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Process(make([]int16, 10), make([]int16, 11)); err != ErrLength {
		t.Fatalf("mismatched lengths gave %v, want ErrLength", err)
	}
}

// The switch is thrown from somewhere else. The conversation turns learning off the moment it starts
// listening to somebody, on its own goroutine, while the capture loop is reading the flag once per
// sample. Under the race detector this is the test that says so; without it, it still says the filter
// keeps working while the flag moves under it.
func TestAdaptingCanBeSwitchedWhileProcessing(t *testing.T) {
	c, err := New(Config{Taps: 128, Mu: 0.5})
	if err != nil {
		t.Fatal(err)
	}

	ref := noiseAt(32000, 8000, 5)
	h := make([]float64, 20)
	for k := range h {
		h[k] = 0.4 * math.Exp(-float64(k)/8)
	}
	echo := echoed(ref, h)

	done := make(chan struct{})
	var flips sync.WaitGroup
	flips.Add(1)
	go func() {
		defer flips.Done()
		for on := false; ; on = !on {
			select {
			case <-done:
				return
			default:
			}
			c.SetAdapting(on)
			_ = c.Adapting()
		}
	}()

	for j := 0; j+frame <= len(echo); j += frame {
		out, err := c.Process(echo[j:j+frame], ref[j:j+frame])
		if err != nil {
			t.Fatal(err)
		}
		if len(out) != frame {
			t.Fatalf("got %d samples back, want %d", len(out), frame)
		}
	}
	close(done)
	flips.Wait()

	c.SetAdapting(true)
	if !c.Adapting() {
		t.Error("the last setting did not stick")
	}
}

func clampInt16(v float64) int16 {
	if v > math.MaxInt16 {
		return math.MaxInt16
	}
	if v < math.MinInt16 {
		return math.MinInt16
	}
	return int16(v)
}

func addSignals(a, b []int16) []int16 {
	out := make([]int16, len(a))
	for i := range a {
		out[i] = clampInt16(float64(a[i]) + float64(b[i]))
	}
	return out
}

// speechLike builds a voice-band harmonic signal modulated by a syllable envelope, independent of
// the random reference noise, for testing double talk.
func speechLike(n int, amp float64) []int16 {
	out := make([]int16, n)
	for i := range out {
		t := float64(i) / 16000.0
		env := 0.5 + 0.5*math.Sin(2*math.Pi*2.5*t)
		v := 0.5*math.Sin(2*math.Pi*220*t) +
			0.3*math.Sin(2*math.Pi*440*t+0.4) +
			0.15*math.Sin(2*math.Pi*880*t+1.1) +
			0.05*math.Sin(2*math.Pi*1320*t+2.0)
		out[i] = clampInt16(amp * env * v)
	}
	return out
}

func correlation(a, b []int16) float64 {
	var ab, aa, bb float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		ab += fa * fb
		aa += fa * fa
		bb += fb * fb
	}
	if aa == 0 || bb == 0 {
		return 0
	}
	return ab / math.Sqrt(aa*bb)
}

// During a call the filter stays adapting through double talk (far-end audio plus independent
// near-end speech). The double-talk detector must freeze adaptation so the near-end voice passes
// through intact and the echo path learned earlier stays converged once only the far end talks.
func TestDoubleTalkPreservesNearEndVoice(t *testing.T) {
	c, err := New(Config{Taps: 1024, Mu: 0.1})
	if err != nil {
		t.Fatal(err)
	}

	r := rand.New(rand.NewPCG(13, 29))
	h := make([]float64, 200)
	h[30] = 0.4
	for k := 31; k < len(h); k++ {
		h[k] = (r.Float64()*2 - 1) * 0.15 * math.Exp(-float64(k-30)/40)
	}

	const (
		trainLen = 64000 // 4 s far-end only
		dtLen    = 48000 // 3 s double talk
		afterLen = 16000 // 1 s far-end only verification
	)
	ref := noiseAt(trainLen+dtLen+afterLen, 6000, 11)
	echo := echoed(ref, h)
	near := speechLike(dtLen, 7000)

	// Train on far-end echo alone.
	for i := 0; i < trainLen; i += frame {
		if _, err := c.Process(echo[i:i+frame], ref[i:i+frame]); err != nil {
			t.Fatal(err)
		}
	}
	if got := c.ERLE(); got < 15 {
		t.Fatalf("pre-double-talk ERLE %.1f dB, want at least 15", got)
	}

	// Run double talk with adaptation still enabled; the detector must protect both near-end
	// speech and the learned echo path.
	both := addSignals(echo[trainLen:trainLen+dtLen], near)
	dtOut := make([]int16, 0, dtLen)
	for i := 0; i < dtLen; i += frame {
		out, err := c.Process(both[i:i+frame], ref[trainLen+i:trainLen+i+frame])
		if err != nil {
			t.Fatal(err)
		}
		dtOut = append(dtOut, out...)
	}

	// Skip the opening 100 ms so the measurement reflects steady double talk.
	const skip = 1600
	if corr := correlation(dtOut[skip:], near[skip:]); corr < 0.95 {
		t.Fatalf("near-end voice correlation %.3f during double talk, want at least 0.95", corr)
	}

	// Freeze and check how much echo the filter still cancels right after double talk.
	c.SetAdapting(false)
	var postMic, postOut []int16
	start := trainLen + dtLen
	for i := 0; i < afterLen; i += frame {
		out, err := c.Process(echo[start+i:start+i+frame], ref[start+i:start+i+frame])
		if err != nil {
			t.Fatal(err)
		}
		postMic = append(postMic, echo[start+i:start+i+frame]...)
		postOut = append(postOut, out...)
	}
	if got := erle(postMic, postOut); got < 15 {
		t.Fatalf("post-double-talk ERLE %.1f dB, want at least 15", got)
	}
}

// Reproduces the #484 call regime on a cold filter: a quiet far-end reference just above the
// adaptation floor (-53 dBFS) while the near-end user speaks loudly (-19 dBFS). Without cold-start
// protection, dividing a large error by tiny reference power blows up the weights and shreds speech.
func TestDoubleTalkQuietRefLoudNearEnd(t *testing.T) {
	c, err := New(Config{Taps: 1024, Mu: 0.1})
	if err != nil {
		t.Fatal(err)
	}

	h := make([]float64, 80)
	h[30] = 0.5
	h[45] = -0.2

	const dtLen = 32000 // 2 s of loud near-end speech over quiet far-end reference
	quietRef := noiseAt(dtLen, 120, 17)
	quietEcho := echoed(quietRef, h)
	loudNear := speechLike(dtLen, 7000)
	mic := addSignals(quietEcho, loudNear)

	outAll := make([]int16, 0, dtLen)
	for i := 0; i < dtLen; i += frame {
		out, err := c.Process(mic[i:i+frame], quietRef[i:i+frame])
		if err != nil {
			t.Fatal(err)
		}
		outAll = append(outAll, out...)
	}

	if corr := correlation(outAll, loudNear); corr < 0.98 {
		t.Fatalf("near-end correlation %.3f over quiet far-end ref, want at least 0.98", corr)
	}
	var wNormSq float64
	for _, w := range c.w {
		wNormSq += float64(w) * float64(w)
	}
	if wNormSq > 0.5 {
		t.Fatalf("filter weights blew up under quiet-ref double talk: ||w||^2 = %.2f, want < 0.5", wNormSq)
	}

	// Once only the far end talks at a normal level, the filter must still converge normally.
	farRef := noiseAt(64000, 6000, 19)
	farEcho := echoed(farRef, h)
	gotMic, gotOut := run(t, c, farEcho, farRef, 8000)
	if got := erle(gotMic, gotOut); got < 15 {
		t.Fatalf("ERLE %.1f dB after quiet-ref double talk, want at least 15", got)
	}
}

// A pure speaker volume jump changes echo amplitude without decorrelating the microphone from the
// echo estimate, so the double-talk detector must not lock adaptation out.
func TestVolumeChangeStillAdapts(t *testing.T) {
	c, err := New(Config{Taps: 256, Mu: 0.3})
	if err != nil {
		t.Fatal(err)
	}

	h1 := make([]float64, 40)
	h1[30] = 0.3
	h2 := make([]float64, 40)
	h2[30] = 0.6

	ref1 := noiseAt(32000, 6000, 21)
	echo1 := echoed(ref1, h1)
	for i := 0; i < len(ref1); i += frame {
		if _, err := c.Process(echo1[i:i+frame], ref1[i:i+frame]); err != nil {
			t.Fatal(err)
		}
	}

	ref2 := noiseAt(48000, 6000, 23)
	echo2 := echoed(ref2, h2)
	gotMic, gotOut := run(t, c, echo2, ref2, 8000)
	if got := erle(gotMic, gotOut); got < 20 {
		t.Fatalf("ERLE %.1f dB after volume jump, want at least 20", got)
	}
}

// If the acoustic echo path changes completely (for example an external speaker moves), the filter's
// old prediction adds energy rather than removing it; the divergence check must drop the converged
// latch so the filter re-converges to the new path.
func TestEchoPathChangeRecovers(t *testing.T) {
	c, err := New(Config{Taps: 256, Mu: 0.3})
	if err != nil {
		t.Fatal(err)
	}

	h1 := make([]float64, 120)
	h1[30] = 0.5
	h2 := make([]float64, 120)
	h2[100] = 0.5

	ref1 := noiseAt(32000, 6000, 25)
	echo1 := echoed(ref1, h1)
	for i := 0; i < len(ref1); i += frame {
		if _, err := c.Process(echo1[i:i+frame], ref1[i:i+frame]); err != nil {
			t.Fatal(err)
		}
	}

	ref2 := noiseAt(64000, 6000, 27)
	echo2 := echoed(ref2, h2)
	gotMic, gotOut := run(t, c, echo2, ref2, 8000)
	if got := erle(gotMic, gotOut); got < 20 {
		t.Fatalf("ERLE %.1f dB after echo path change, want at least 20", got)
	}
}
