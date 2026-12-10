package aec

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
)

// The double-talk detector freezes adaptation while the microphone stops following the echo
// estimate. These tests look for the way that can go wrong on ordinary playback, with nobody
// talking: a room that changes slowly, or a speaker that distorts at high volume, keeps the
// microphone a little off the estimate, and a filter that then stays frozen never learns the
// change. Each runs music-like playback only, with a little room noise, and checks that the
// filter keeps adapting most of the time and keeps cancelling.

// decayingPath is a dispersive echo path of n taps: a delay, then a decaying random tail.
func decayingPath(n, delay int, gain float64, seed uint64) []float64 {
	r := rand.New(rand.NewPCG(seed, 11))
	h := make([]float64, n)
	for k := delay; k < n; k++ {
		h[k] = gain * (r.Float64()*2 - 1) * math.Exp(-float64(k-delay)/24)
	}
	h[delay] = gain
	return h
}

// driftingEcho is ref through a path that moves from h1 to h2 across the whole signal, then
// through shape (nil for a linear speaker), plus noise.
func driftingEcho(ref []int16, h1, h2 []float64, shape func(float64) float64, noise []int16) []int16 {
	out := make([]int16, len(ref))
	n := len(ref)
	for i := range ref {
		a := float64(i) / float64(n)
		var v float64
		for k := range h1 {
			if i-k < 0 {
				break
			}
			v += ((1-a)*h1[k] + a*h2[k]) * float64(ref[i-k])
		}
		if shape != nil {
			v = shape(v)
		}
		out[i] = clampInt16(v + float64(noise[i]))
	}
	return out
}

// musicLike is playback with a level that comes and goes, as music and speech do, rather than
// steady noise.
func musicLike(n int, amp float64, seed uint64) []int16 {
	base := noiseAt(n, amp, seed)
	out := make([]int16, n)
	for i := range base {
		env := 0.55 + 0.45*math.Sin(2*math.Pi*float64(i)/16000*1.3)
		out[i] = int16(float64(base[i]) * env)
	}
	return out
}

type driftResult struct {
	frozen    float64   // share of frames that ended with adaptation held off
	erleBySec []float64 // ERLE per second, measured from the signals
}

func runDrift(t *testing.T, mic, ref []int16) driftResult {
	t.Helper()
	c, err := New(Config{Taps: 1024, Mu: 0.1})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int16, 0, len(mic))
	frames, frozen := 0, 0
	for i := 0; i+frame <= len(mic); i += frame {
		got, err := c.Process(mic[i:i+frame], ref[i:i+frame])
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got...)
		frames++
		if c.dtdHold > 0 {
			frozen++
		}
	}
	var res driftResult
	res.frozen = float64(frozen) / float64(frames)
	for s := 0; s+16000 <= len(out); s += 16000 {
		res.erleBySec = append(res.erleBySec, erle(mic[s:s+16000], out[s:s+16000]))
	}
	return res
}

func checkDrift(t *testing.T, res driftResult, maxFrozen, minLastERLE float64) {
	t.Helper()
	last := res.erleBySec[len(res.erleBySec)-1]
	t.Logf("frozen %.1f%% of frames; ERLE by second: %.1f", 100*res.frozen, res.erleBySec)
	if res.frozen > maxFrozen {
		t.Errorf("adaptation was held off %.1f%% of the time with nobody talking, want at most %.0f%%",
			100*res.frozen, 100*maxFrozen)
	}
	if last < minLastERLE {
		t.Errorf("ERLE after the drift is %.1f dB, want at least %.0f dB", last, minLastERLE)
	}
}

const driftSeconds = 20

// TestSlowRoomDriftKeepsAdapting: the echo path moves from one room to another over 20 s (someone
// moving about, a door, the Dot picked up and set down slowly), with playback only.
func TestSlowRoomDriftKeepsAdapting(t *testing.T) {
	n := driftSeconds * 16000
	ref := musicLike(n, 6000, 1)
	h1 := decayingPath(200, 20, 0.6, 2)
	h2 := decayingPath(200, 45, 0.6, 3)
	mic := driftingEcho(ref, h1, h2, nil, noiseAt(n, 30, 4))
	checkDrift(t, runDrift(t, mic, ref), 0.10, 15)
}

// TestLoudSpeakerDistortionKeepsAdapting: the same drift with the speaker soft-clipping at high
// volume, so part of the echo is not a linear copy of the reference and no filter can match it.
// The filter can only cancel the linear part; what matters here is that it keeps tracking.
func TestLoudSpeakerDistortionKeepsAdapting(t *testing.T) {
	n := driftSeconds * 16000
	ref := musicLike(n, 14000, 5)
	h1 := decayingPath(200, 20, 0.9, 6)
	h2 := decayingPath(200, 45, 0.9, 7)
	clip := func(v float64) float64 { return 9000 * math.Tanh(v/9000) }
	mic := driftingEcho(ref, h1, h2, clip, noiseAt(n, 30, 8))
	checkDrift(t, runDrift(t, mic, ref), 0.25, 6)
}

// TestRoomNoiseDuringPlaybackKeepsAdapting: playback at a low level in a noisy room (a fan, a
// dishwasher): the microphone is never a clean copy of the echo, which keeps the correlation down.
func TestRoomNoiseDuringPlaybackKeepsAdapting(t *testing.T) {
	n := driftSeconds * 16000
	ref := musicLike(n, 3000, 9)
	h1 := decayingPath(200, 20, 0.5, 10)
	h2 := decayingPath(200, 45, 0.5, 11)
	mic := driftingEcho(ref, h1, h2, nil, noiseAt(n, 500, 12))
	// The noise holds adaptation off for a good part of the time, which costs nothing here: the noise
	// caps the ERLE either way (the canceller without the detector ended at 11.3 dB on this signal,
	// this one at 11.9).
	checkDrift(t, runDrift(t, mic, ref), 0.50, 9)
}

// TestPartialPathJumpRelearns: at 5 s the room changes at once, but only partly (half the old path,
// half a new one), so the error grows without passing the microphone's own level, which is what lets
// a frozen filter recover from a full change. The filter must still learn the new path.
func TestPartialPathJumpRelearns(t *testing.T) {
	n := driftSeconds * 16000
	ref := musicLike(n, 6000, 13)
	h1 := decayingPath(200, 20, 0.6, 14)
	h2 := decayingPath(200, 60, 0.6, 15)
	mixed := make([]float64, len(h1))
	for k := range h1 {
		mixed[k] = 0.5*h1[k] + 0.5*h2[k]
	}
	noise := noiseAt(n, 30, 16)
	jump := 5 * 16000
	before := driftingEcho(ref[:jump], h1, h1, nil, noise[:jump])
	after := driftingEcho(ref, mixed, mixed, nil, noise)[jump:]
	mic := append(before, after...)
	res := runDrift(t, mic, ref)
	checkDrift(t, res, 0.10, 15)
}

// TestDoubleTalkAfterPartialPathJump verifies that the path-change escape does not re-open the
// #484 double-talk failure: after a partial echo path jump, near-end speech at #484 levels must
// still come through cleanly and must not blow up the re-learned filter.
func TestDoubleTalkAfterPartialPathJump(t *testing.T) {
	h1 := decayingPath(200, 20, 0.6, 14)
	h2 := decayingPath(200, 60, 0.6, 15)
	mixed := make([]float64, len(h1))
	for k := range h1 {
		mixed[k] = 0.5*h1[k] + 0.5*h2[k]
	}

	cases := []struct {
		name        string
		relearnSec  int
		dtRefAmp    float64
		dtNearAmp   float64
		minCorr     float64
		recoverSec  int
		minPostERLE float64
	}{
		{
			// Filter re-learns the jumped path, then sees #484-level quiet far-end (-53 dBFS)
			// with loud near-end speech (-19 dBFS peak).
			name:        "after relearn quiet ref",
			relearnSec:  4,
			dtRefAmp:    120,
			dtNearAmp:   7000,
			minCorr:     0.98,
			recoverSec:  0,
			minPostERLE: 15,
		},
		{
			// Filter re-learns the jumped path, then sees a louder call reference (-40 dBFS) with
			// loud near-end speech so mic/ref power sits below the +20 dB cold-start ceiling and
			// the converged DTD itself must hold through 3 s of continuous double talk.
			name:        "after relearn moderate ref",
			relearnSec:  4,
			dtRefAmp:    550,
			dtNearAmp:   7000,
			minCorr:     0.95,
			recoverSec:  0,
			minPostERLE: 15,
		},
		{
			// Double talk at #484 levels arrives while the filter is still escaping and re-learning
			// right after the partial path jump; voice must survive and the filter must finish
			// converging once only the far end plays.
			name:        "during relearn quiet ref",
			relearnSec:  1,
			dtRefAmp:    120,
			dtNearAmp:   7000,
			minCorr:     0.98,
			recoverSec:  4,
			minPostERLE: 15,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(Config{Taps: 1024, Mu: 0.1})
			if err != nil {
				t.Fatal(err)
			}

			const (
				trainLen = 5 * 16000
				dtLen    = 3 * 16000
				afterLen = 1 * 16000
			)
			relearnLen := tc.relearnSec * 16000
			recoverLen := tc.recoverSec * 16000

			// Phase 1: converge on h1, then jump to mixed (0.5*h1 + 0.5*h2).
			preRef := musicLike(trainLen+relearnLen, 6000, 17)
			preNoise := noiseAt(len(preRef), 30, 18)
			before := driftingEcho(preRef[:trainLen], h1, h1, nil, preNoise[:trainLen])
			afterJump := driftingEcho(preRef, mixed, mixed, nil, preNoise)[trainLen:]
			preMic := append(before, afterJump...)
			for i := 0; i < len(preMic); i += frame {
				if _, err := c.Process(preMic[i:i+frame], preRef[i:i+frame]); err != nil {
					t.Fatal(err)
				}
			}
			if tc.recoverSec == 0 && c.ERLE() < 15 {
				t.Fatalf("pre-double-talk ERLE after partial jump is %.1f dB, want at least 15", c.ERLE())
			}

			// Phase 2: double talk at #484 levels on the post-jump path.
			dtRef := noiseAt(dtLen, tc.dtRefAmp, 19)
			dtEcho := echoed(dtRef, mixed)
			near := speechLike(dtLen, tc.dtNearAmp)
			dtMic := addSignals(dtEcho, near)
			dtOut := make([]int16, 0, dtLen)
			for i := 0; i < dtLen; i += frame {
				out, err := c.Process(dtMic[i:i+frame], dtRef[i:i+frame])
				if err != nil {
					t.Fatal(err)
				}
				dtOut = append(dtOut, out...)
			}
			const skip = 1600
			corr := correlation(dtOut[skip:], near[skip:])

			// Phase 3: optional far-end playback to finish converging when double talk interrupted
			// re-learning, followed by frozen ERLE measurement on the post-jump path.
			postRef := musicLike(recoverLen+afterLen, 6000, 20)
			postNoise := noiseAt(len(postRef), 30, 21)
			postMicAll := driftingEcho(postRef, mixed, mixed, nil, postNoise)
			for i := 0; i < recoverLen; i += frame {
				if _, err := c.Process(postMicAll[i:i+frame], postRef[i:i+frame]); err != nil {
					t.Fatal(err)
				}
			}

			c.SetAdapting(false)
			var postMic, postOut []int16
			for i := recoverLen; i < len(postMicAll); i += frame {
				out, err := c.Process(postMicAll[i:i+frame], postRef[i:i+frame])
				if err != nil {
					t.Fatal(err)
				}
				postMic = append(postMic, postMicAll[i:i+frame]...)
				postOut = append(postOut, out...)
			}
			postERLE := erle(postMic, postOut)
			t.Logf("near voice corr=%.4f, post-DT ERLE=%.1f dB", corr, postERLE)

			if corr < tc.minCorr {
				t.Fatalf("near-end voice correlation %.4f during double talk, want at least %.2f", corr, tc.minCorr)
			}
			if postERLE < tc.minPostERLE {
				t.Fatalf("post-double-talk ERLE %.1f dB, want at least %.0f", postERLE, tc.minPostERLE)
			}
		})
	}
}

// chimeSignal builds a 350 ms two-tone chime (such as the 660 + 880 Hz ring/wake chime).
func chimeSignal(f1, f2, amp float64, ms int) []int16 {
	const rate = 16000
	n := rate * ms / 1000
	out := make([]int16, n)
	for i := range out {
		t := float64(i) / rate
		env := math.Min(1, math.Min(float64(i), float64(n-i))/(rate/100))
		v := 0.5*math.Sin(2*math.Pi*f1*t) + 0.5*math.Sin(2*math.Pi*f2*t)
		out[i] = clampInt16(amp * env * v)
	}
	return out
}

// TestChimeThenBroadbandKeepsAdapting verifies that a narrowband chime (350 ms of two tones) does
// not latch the converged detector and freeze subsequent broadband music playback.
func TestChimeThenBroadbandKeepsAdapting(t *testing.T) {
	for _, tc := range []struct {
		name   string
		f1, f2 float64
	}{
		{"wake chime 660+880 Hz", 660, 880},
		{"alternate two tones 440+1320 Hz", 440, 1320},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chime := chimeSignal(tc.f1, tc.f2, 9000, 350)
			gap := make([]int16, 16000/10) // 100 ms gap
			music := musicLike(10*16000, 6000, 31)
			ref := make([]int16, 0, len(chime)+len(gap)+len(music))
			ref = append(ref, chime...)
			ref = append(ref, gap...)
			ref = append(ref, music...)

			h := decayingPath(200, 20, 0.6, 32)
			mic := driftingEcho(ref, h, h, nil, noiseAt(len(ref), 30, 33))
			res := runDrift(t, mic, ref)
			checkDrift(t, res, 0.05, 30)
		})
	}
}

// speechWithPauses builds broadband speech-like phrases separated by silence pauses longer than the
// filter window (so reference power and echo-estimate power decay to zero between phrases).
func speechWithPauses(seconds int, amp float64, seed uint64) []int16 {
	const (
		rate   = 16000
		phrase = 600 * rate / 1000 // 600 ms talking
		pause  = 400 * rate / 1000 // 400 ms silence
		cycle  = phrase + pause
	)
	n := seconds * rate
	base := noiseAt(n, amp, seed)
	out := make([]int16, n)
	for i := range out {
		pos := i % cycle
		if pos >= phrase {
			continue
		}
		// Smooth 10 ms fade on phrase edges and syllable modulation inside.
		edge := math.Min(1, math.Min(float64(pos), float64(phrase-pos))/(rate/100))
		syll := 0.6 + 0.4*math.Sin(2*math.Pi*4.0*float64(pos)/rate)
		out[i] = clampInt16(float64(base[i]) * edge * syll)
	}
	return out
}

// TestSpeechWithPausesKeepsAdapting verifies that phrase onsets after pauses do not freeze a
// converged filter for 100 ms during the acoustic delay.
func TestSpeechWithPausesKeepsAdapting(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delay int
	}{
		{"internal speaker delay 30", 30},
		{"aux speaker delay 200", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := speechWithPauses(15, 6000, 41)
			h := decayingPath(tc.delay+180, tc.delay, 0.6, 42)
			mic := driftingEcho(ref, h, h, nil, noiseAt(len(ref), 30, 43))
			res := runDrift(t, mic, ref)
			checkDrift(t, res, 0.05, 25)
		})
	}
}

// scaledPath scales a dispersive echo path so its squared norm matches couplingDB (dB).
func scaledPath(n, delay int, couplingDB float64, seed uint64) []float64 {
	h := decayingPath(n, delay, 1.0, seed)
	var sumSq float64
	for _, v := range h {
		sumSq += v * v
	}
	scale := math.Sqrt(math.Pow(10, couplingDB/10) / sumSq)
	for i := range h {
		h[i] *= scale
	}
	return h
}

// TestHighCouplingColdStartKeepsAdapting verifies that high physical speaker-to-mic coupling
// (+13 dB on Echo Dot 3 at 26 dB mic gain, up through +18, +22, and +24 dB at higher mic gain)
// converges from cold start nearly as quickly as an unprotected NLMS filter without freezing.
func TestHighCouplingColdStartKeepsAdapting(t *testing.T) {
	for _, tc := range []struct {
		name        string
		couplingDB  float64
		refAmp      float64
		min500msDB  float64
		min1sDB     float64
		minSteadyDB float64
	}{
		{"dot3 +13 dB coupling", 13, 1400, 5.0, 12.0, 40.0},
		{"mid-high gain +18 dB coupling", 18, 800, 6.0, 12.0, 40.0},
		{"high gain +22 dB coupling", 22, 500, 6.0, 12.0, 40.0},
		{"near-freeze +24 dB coupling", 24, 400, 5.5, 12.0, 40.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const totalSec = 5
			n := totalSec * 16000
			ref := noiseAt(n, tc.refAmp, 51)
			h := scaledPath(200, 20, tc.couplingDB, 52)
			mic := driftingEcho(ref, h, h, nil, noiseAt(n, 20, 53))

			c, err := New(Config{Taps: 1024, Mu: 0.1})
			if err != nil {
				t.Fatal(err)
			}
			out := make([]int16, 0, n)
			frames, frozen := 0, 0
			for i := 0; i+frame <= n; i += frame {
				got, err := c.Process(mic[i:i+frame], ref[i:i+frame])
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, got...)
				frames++
				if c.dtdHold > 0 {
					frozen++
				}
			}
			// Measure ERLE in 250-500 ms, 750-1000 ms, and the final second.
			e500 := erle(mic[4000:8000], out[4000:8000])
			e1000 := erle(mic[12000:16000], out[12000:16000])
			eLast := erle(mic[n-16000:n], out[n-16000:n])
			frozenShare := float64(frozen) / float64(frames)
			t.Logf("frozen %.1f%%; ERLE 250-500ms=%.1f dB, 750-1000ms=%.1f dB, last=%.1f dB",
				100*frozenShare, e500, e1000, eLast)
			if frozenShare > 0.02 {
				t.Errorf("cold start froze %.1f%% of frames, want <= 2%%", 100*frozenShare)
			}
			if e500 < tc.min500msDB {
				t.Errorf("ERLE at 250-500 ms is %.1f dB, want >= %.1f dB", e500, tc.min500msDB)
			}
			if e1000 < tc.min1sDB {
				t.Errorf("ERLE at 750-1000 ms is %.1f dB, want >= %.1f dB", e1000, tc.min1sDB)
			}
			if eLast < tc.minSteadyDB {
				t.Errorf("steady ERLE is %.1f dB, want >= %.1f dB", eLast, tc.minSteadyDB)
			}
		})
	}
}

// TestHighCouplingColdStartWithNearEnd verifies that when near-end speech begins 150 ms into a
// +22 dB cold start (the user talking over the first reply), the lifted cold-start step bound does
// not let the filter weights blow up, and ERLE after the speech recovers to match aecbase.
func TestHighCouplingColdStartWithNearEnd(t *testing.T) {
	const (
		leadN  = 2400  // 150 ms pure echo cold start
		dtN    = 32000 // 2 s near-end speech over the reply
		afterN = 80000 // 5 s far-end playback after speech
	)
	h := scaledPath(200, 20, 22, 52)
	var hNormSq float64
	for _, v := range h {
		hNormSq += v * v
	}

	for _, tc := range []struct {
		name            string
		dtRefAmp        float64
		nearAmp         float64
		minPost1sERLE   float64
		minPostLastERLE float64
	}{
		{"loud near over reply", 500, 12000, 22.0, 49.0},
		{"loud near over quiet reply", 120, 7000, 15.0, 49.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leadRef := noiseAt(leadN, 500, 81)
			dtRef := noiseAt(dtN, tc.dtRefAmp, 82)
			afterRef := noiseAt(afterN, 500, 83)
			ref := make([]int16, 0, leadN+dtN+afterN)
			ref = append(ref, leadRef...)
			ref = append(ref, dtRef...)
			ref = append(ref, afterRef...)

			echo := driftingEcho(ref, h, h, nil, noiseAt(len(ref), 20, 84))
			near := speechLike(dtN, tc.nearAmp)
			mic := make([]int16, len(echo))
			copy(mic, echo)
			for i := range dtN {
				mic[leadN+i] = clampInt16(float64(echo[leadN+i]) + float64(near[i]))
			}

			c, err := New(Config{Taps: 1024, Mu: 0.1})
			if err != nil {
				t.Fatal(err)
			}
			out := make([]int16, 0, len(mic))
			var wAfterDT, wTailAfterDT float64
			checkedDT := false
			for i := 0; i+frame <= len(mic); i += frame {
				got, err := c.Process(mic[i:i+frame], ref[i:i+frame])
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, got...)
				if !checkedDT && i+frame >= leadN+dtN {
					checkedDT = true
					for k, w := range c.w {
						wf := float64(w)
						wAfterDT += wf * wf
						if delay := c.taps - 1 - k; delay >= len(h) {
							wTailAfterDT += wf * wf
						}
					}
				}
			}

			postStart := leadN + dtN
			ePost1s := erle(mic[postStart+12000:postStart+16000], out[postStart+12000:postStart+16000])
			ePostLast := erle(mic[len(mic)-16000:], out[len(out)-16000:])
			t.Logf("||h||^2=%.1f ||w||^2@afterDT=%.1f ||w_tail||^2=%.2f post750-1000ms=%.1f dB postLast=%.1f dB",
				hNormSq, wAfterDT, wTailAfterDT, ePost1s, ePostLast)

			// Weights must stay bounded relative to the true echo path (no quiet-ref blow-up) and
			// the taps beyond h must not accumulate significant near-end energy.
			if wAfterDT > 1.25*hNormSq {
				t.Errorf("weights blew up during near-end speech: ||w||^2 = %.1f, want <= %.1f (1.25*||h||^2)",
					wAfterDT, 1.25*hNormSq)
			}
			if wTailAfterDT > 0.05*hNormSq {
				t.Errorf("out-of-path weights grew too large: ||w_tail||^2 = %.2f, want <= %.2f",
					wTailAfterDT, 0.05*hNormSq)
			}
			if ePost1s < tc.minPost1sERLE {
				t.Errorf("post-speech 750-1000 ms ERLE is %.1f dB, want >= %.1f dB", ePost1s, tc.minPost1sERLE)
			}
			if ePostLast < tc.minPostLastERLE {
				t.Errorf("post-speech steady ERLE is %.1f dB, want >= %.1f dB", ePostLast, tc.minPostLastERLE)
			}
		})
	}
}

// TestZeroMicWhilePlayingRecovers checks that after a converged filter's weights decay toward 0
// during 2 s of zero mic with playback running (for example a muted or blocked microphone), when
// the echo returns the filter recovers ERLE to within 1 dB of aecbase within a few seconds rather
// than stalling with converged still latched and pY tiny.
func TestZeroMicWhilePlayingRecovers(t *testing.T) {
	const (
		trainSec   = 4
		zeroSec    = 2
		recoverSec = 5
		totalSec   = trainSec + zeroSec + recoverSec
	)
	for _, tc := range []struct {
		name        string
		taps        int
		mu          float64
		refAmp      float64
		minBaseAt3s float64
		minBaseAt5s float64
	}{
		// Production built-in config at normal and quiet playback levels, plus shorter faster filter
		// where 2 s of zero mic drives weights all the way near 0. Thresholds are aecbase - 1.0 dB
		// (measured in internal/lib/aecbase/aec_drift_test.go TestZeroMicWhilePlayingRecovers).
		{"taps1024 mu0.1 normal ref", 1024, 0.1, 6000, 33.6, 45.9},
		{"taps1024 mu0.1 quiet ref", 1024, 0.1, 1500, 30.3, 34.2},
		{"taps256 mu0.3 normal ref", 256, 0.3, 6000, 45.6, 46.7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := totalSec * 16000
			ref := musicLike(n, tc.refAmp, 91)
			h := decayingPath(200, 20, 0.6, 92)
			echo := driftingEcho(ref, h, h, nil, noiseAt(n, 20, 93))

			mic := make([]int16, n)
			copy(mic, echo)
			zeroStart := trainSec * 16000
			zeroEnd := (trainSec + zeroSec) * 16000
			clear(mic[zeroStart:zeroEnd])

			c, err := New(Config{Taps: tc.taps, Mu: tc.mu})
			if err != nil {
				t.Fatal(err)
			}
			out := make([]int16, 0, n)
			var convBeforeZero, convAfterZero bool
			var pYAfterZero, wNormAfterZero float64
			for i := 0; i+frame <= n; i += frame {
				got, err := c.Process(mic[i:i+frame], ref[i:i+frame])
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, got...)
				if i+frame == zeroStart {
					convBeforeZero = c.converged
				}
				if i+frame == zeroEnd {
					convAfterZero = c.converged
					pYAfterZero = c.pY
					for _, w := range c.w {
						wNormAfterZero += float64(w) * float64(w)
					}
				}
			}

			var recERLE []float64
			for s := range recoverSec {
				a := zeroEnd + s*16000
				recERLE = append(recERLE, erle(mic[a:a+16000], out[a:a+16000]))
			}
			t.Logf("convBeforeZero=%v convAfterZero=%v pYAfterZero=%.3e ||w||^2@afterZero=%.3e convEnd=%v recERLE(1..5s)=%.1f",
				convBeforeZero, convAfterZero, pYAfterZero, wNormAfterZero, c.converged, recERLE)

			if !convBeforeZero {
				t.Fatal("filter did not converge before zero-mic interval")
			}
			if recERLE[2] < tc.minBaseAt3s {
				t.Errorf("recovery ERLE at sec 3 is %.1f dB, want >= %.1f dB", recERLE[2], tc.minBaseAt3s)
			}
			if recERLE[4] < tc.minBaseAt5s {
				t.Errorf("recovery ERLE at sec 5 is %.1f dB, want >= %.1f dB", recERLE[4], tc.minBaseAt5s)
			}
		})
	}
}

// runConvergedAfter runs mic and ref through the production filter and reports whether it was
// converged at sample `from` and whether it ever left convergence after that.
func runConvergedAfter(t *testing.T, mic, ref []int16, from int) (convAt, lostAfter bool) {
	t.Helper()
	c, err := New(Config{Taps: 1024, Mu: 0.1})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+frame <= len(mic); i += frame {
		if _, err := c.Process(mic[i:i+frame], ref[i:i+frame]); err != nil {
			t.Fatal(err)
		}
		if i+frame == from {
			convAt = c.converged
		}
		if i+frame > from && convAt && !c.converged {
			lostAfter = true
		}
	}
	return convAt, lostAfter
}

// TestSmallEchoGainDropStaysConverged: the echo drops 15% (a volume step or a speaker limiter on
// peaks) while cancellation stays good. The filter over-subtracts a little, so the error is
// strongly anti-correlated with the estimate until it tracks the change, but nothing has broken:
// it must stay converged, or near-end detection falls back to its much stricter unconverged bar.
func TestSmallEchoGainDropStaysConverged(t *testing.T) {
	const trainSec, afterSec = 4, 4
	n := (trainSec + afterSec) * 16000
	ref := musicLike(n, 6000, 101)
	h := decayingPath(200, 20, 0.6, 102)
	clean := driftingEcho(ref, h, h, nil, make([]int16, n))
	noise := noiseAt(n, 20, 103)
	mic := make([]int16, n)
	step := trainSec * 16000
	for i := range mic {
		g := 1.0
		if i >= step {
			g = 0.85
		}
		mic[i] = clampInt16(g*float64(clean[i]) + float64(noise[i]))
	}
	convAt, lost := runConvergedAfter(t, mic, ref, step)
	if !convAt {
		t.Fatal("not converged before the gain drop")
	}
	if lost {
		t.Error("a 15% echo gain drop with cancellation still working unlatched convergence")
	}
}

// TestBassOnlyPlaybackStaysConverged: after converging on broadband playback, the far end plays
// mostly bass, which this speaker barely makes. The echo estimate's gain against the reference
// falls far below the broadband gain taken earlier, but the filter is still right (the error stays
// tiny), so it must stay converged.
func TestBassOnlyPlaybackStaysConverged(t *testing.T) {
	// Bass echo well above the room noise, and quiet bass in a noisy room, where the echo sits
	// near or under the noise and the residual is mostly room noise that says nothing about the
	// filter (both held converged before this canceller's silent-mic recovery was added).
	for _, tc := range []struct{ lowGain, noise float64 }{{3, 20}, {0.3, 100}, {0.3, 300}} {
		t.Run(fmt.Sprintf("bass gain %g noise %g", tc.lowGain, tc.noise), func(t *testing.T) {
			bassOnlyStaysConverged(t, tc.lowGain, tc.noise)
		})
	}
}

func bassOnlyStaysConverged(t *testing.T, lowGain, noise float64) {
	const trainSec, afterSec = 4, 4
	n := (trainSec + afterSec) * 16000
	step := trainSec * 16000
	ref := musicLike(n, 6000, 111)
	// Low-pass the second part with a 32-sample moving average (mostly under ~250 Hz).
	low := make([]int16, n)
	var acc float64
	for i := range ref {
		acc += float64(ref[i])
		if i >= 32 {
			acc -= float64(ref[i-32])
		}
		low[i] = clampInt16(acc / 32 * lowGain)
	}
	copy(ref[step:], low[step:])
	// A small speaker: the room path after a first difference, so little bass reaches the mic.
	h := decayingPath(200, 20, 0.6, 112)
	hp := make([]float64, len(h)+1)
	for k := range h {
		hp[k] += h[k]
		hp[k+1] -= h[k]
	}
	mic := driftingEcho(ref, hp, hp, nil, noiseAt(n, noise, 113))
	convAt, lost := runConvergedAfter(t, mic, ref, step)
	if !convAt {
		t.Fatal("not converged before the bass-only playback")
	}
	if lost {
		t.Error("bass-only playback the speaker barely makes unlatched convergence on a working filter")
	}
}

// bassThenSegments builds a small-speaker echo (the room path after a first difference, so little
// bass reaches the mic): 4 s of broadband playback to converge, then the given segments, each
// with its own reference (bass or broadband), room noise level, and whether the mic is muted.
type echoSeg struct {
	sec   int
	bass  bool
	noise float64
	muted bool
}

func bassThenSegments(segs []echoSeg) (mic, ref []int16, segStart []int) {
	const trainSec = 4
	total := trainSec
	for _, sg := range segs {
		total += sg.sec
	}
	n := total * 16000
	broad := musicLike(n, 6000, 121)
	low := make([]int16, n)
	var acc float64
	for i := range broad {
		acc += float64(broad[i])
		if i >= 32 {
			acc -= float64(broad[i-32])
		}
		low[i] = clampInt16(acc / 32 * 0.3)
	}
	ref = make([]int16, n)
	copy(ref, broad)
	noise := make([]float64, n)
	for i := range noise[:trainSec*16000] {
		noise[i] = 20
	}
	muted := make([]bool, n)
	at := trainSec * 16000
	for _, sg := range segs {
		segStart = append(segStart, at)
		for i := at; i < at+sg.sec*16000; i++ {
			if sg.bass {
				ref[i] = low[i]
			}
			noise[i] = sg.noise
			muted[i] = sg.muted
		}
		at += sg.sec * 16000
	}
	h := decayingPath(200, 20, 0.6, 122)
	hp := make([]float64, len(h)+1)
	for k := range h {
		hp[k] += h[k]
		hp[k+1] -= h[k]
	}
	clean := driftingEcho(ref, hp, hp, nil, make([]int16, n))
	unit := noiseAt(n, 1000, 123)
	mic = make([]int16, n)
	for i := range mic {
		if muted[i] {
			continue
		}
		mic[i] = clampInt16(float64(clean[i]) + float64(unit[i])*noise[i]/1000)
	}
	return mic, ref, segStart
}

// TestQuietBassThenNoisyRoomStaysConverged: bass the speaker barely makes, in a quiet room (the mic
// near silent), then the same bass with room noise. Nothing about the filter changed: it must stay
// converged.
func TestQuietBassThenNoisyRoomStaysConverged(t *testing.T) {
	mic, ref, seg := bassThenSegments([]echoSeg{{1, true, 2, false}, {3, true, 200, false}})
	convAt, lost := runConvergedAfter(t, mic, ref, seg[0])
	if !convAt {
		t.Fatal("not converged before the bass")
	}
	if lost {
		t.Error("quiet bass then room noise unlatched convergence on a working filter")
	}
}

// TestMuteAfterBassRecovers: bass with room noise, then the mic muted for 1 s while playback runs
// (the weights shrink toward zero), then broadband echo comes back: the canceller must re-learn.
func TestMuteAfterBassRecovers(t *testing.T) {
	mic, ref, seg := bassThenSegments([]echoSeg{{1, true, 100, false}, {1, false, 0, true}, {5, false, 20, false}})
	c, err := New(Config{Taps: 1024, Mu: 0.1})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int16, 0, len(mic))
	for i := 0; i+frame <= len(mic); i += frame {
		got, err := c.Process(mic[i:i+frame], ref[i:i+frame])
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got...)
	}
	back := seg[2]
	var byS []float64
	for s := back; s+16000 <= len(out); s += 16000 {
		byS = append(byS, erle(mic[s:s+16000], out[s:s+16000]))
	}
	t.Logf("ERLE by second after the echo came back: %.1f", byS)
	if last := byS[len(byS)-1]; last < 20 {
		t.Errorf("ERLE 5 s after the echo came back is %.1f dB, want at least 20 dB (stalled after the mute)", last)
	}
}

// TestMutedMicHandsOnNoPlayback: once converged, a mic that goes to zeros during playback must not
// hand on the echo estimate (the playback itself) while the filter holds its weights.
func TestMutedMicHandsOnNoPlayback(t *testing.T) {
	n := 6 * 16000
	ref := musicLike(n, 6000, 131)
	h := decayingPath(200, 20, 0.6, 132)
	mic := driftingEcho(ref, h, h, nil, noiseAt(n, 20, 133))
	muteAt := 4 * 16000
	clear(mic[muteAt:])
	c, err := New(Config{Taps: 1024, Mu: 0.1})
	if err != nil {
		t.Fatal(err)
	}
	worst := 0
	for i := 0; i+frame <= n; i += frame {
		got, err := c.Process(mic[i:i+frame], ref[i:i+frame])
		if err != nil {
			t.Fatal(err)
		}
		if i == muteAt-frame && !c.converged {
			t.Fatal("not converged before the mute")
		}
		if i >= muteAt {
			for _, v := range got {
				worst = max(worst, abs(int(v)))
			}
		}
	}
	if worst > 0 {
		t.Errorf("a muted mic handed on samples up to %d (the echo estimate), want silence", worst)
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// TestMuteKeepsWeights: a 1 s mute (exact zeros) during playback, then the echo is back. The
// filter must hold its weights from the first muted frame, so it cancels well at once on unmute
// rather than re-learning from weights worn down at mute onset.
func TestMuteKeepsWeights(t *testing.T) {
	n := 7 * 16000
	ref := musicLike(n, 6000, 141)
	h := decayingPath(200, 20, 0.6, 142)
	mic := driftingEcho(ref, h, h, nil, noiseAt(n, 20, 143))
	muteAt, backAt := 4*16000, 5*16000
	before := make([]int16, 4000)
	copy(before, mic[muteAt-4000:muteAt])
	clear(mic[muteAt:backAt])
	c, err := New(Config{Taps: 1024, Mu: 0.1})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int16, 0, n)
	for i := 0; i+frame <= n; i += frame {
		got, err := c.Process(mic[i:i+frame], ref[i:i+frame])
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got...)
	}
	pre := erle(mic[muteAt-4000:muteAt], out[muteAt-4000:muteAt])
	post := erle(mic[backAt:backAt+4000], out[backAt:backAt+4000])
	t.Logf("ERLE 250 ms before the mute %.1f dB, first 250 ms after it %.1f dB", pre, post)
	if post < pre-10 {
		t.Errorf("ERLE right after a 1 s mute is %.1f dB against %.1f dB before it: weights were worn down", post, pre)
	}
}
