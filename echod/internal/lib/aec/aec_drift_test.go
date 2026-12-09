package aec

import (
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
