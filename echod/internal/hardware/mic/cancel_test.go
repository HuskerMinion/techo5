package mic

import (
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

func cancelTone(hz, dbfs float64) []int16 {
	frame := make([]int16, FrameSamples)
	amp := math.Pow(10, dbfs/20) * fullScale * math.Sqrt2
	for i := range frame {
		frame[i] = int16(amp * math.Sin(2*math.Pi*hz*float64(i)/Rate))
	}
	return frame
}

func cancelNoise(dbfs float64, seed uint64) []int16 {
	frame := make([]int16, FrameSamples)
	rms := math.Pow(10, dbfs/20) * fullScale
	// Uniform [-a, a] has RMS a / sqrt(3).
	amp := rms * math.Sqrt(3)
	r := rand.New(rand.NewPCG(seed, 19))
	for i := range frame {
		v := (r.Float64()*2 - 1) * amp
		if v > math.MaxInt16 {
			v = math.MaxInt16
		} else if v < math.MinInt16 {
			v = math.MinInt16
		}
		frame[i] = int16(v)
	}
	return frame
}

func cancelSum(a, b []int16) []int16 {
	out := make([]int16, len(a))
	for i := range a {
		v := int(a[i]) + int(b[i])
		if v > math.MaxInt16 {
			v = math.MaxInt16
		} else if v < math.MinInt16 {
			v = math.MinInt16
		}
		out[i] = int16(v)
	}
	return out
}

func dbfsToMS(dbfs float64) float64 {
	return math.Pow(10, dbfs/10) * fullScale * fullScale
}

// Near-end speech over far-end playback must clear nearOverEchoFrame, while far-end echo alone
// (converged or cold, built-in or WebRTC), quiet room noise, room noise at -51 dBFS, silent-ref
// pauses, and late reverberation tails must not.
func TestNearOverEchoFrame(t *testing.T) {
	echo := cancelTone(400, -35)
	near := cancelTone(700, -25)
	quietFloor := dbfsToMS(-65)
	roomFloor51 := dbfsToMS(-51)

	for _, tc := range []struct {
		name      string
		mic       []int16
		out       []int16
		ref       []int16
		external  bool
		converged bool
		floor     float64
		tailMS    float64
		tailRefMS float64
		want      bool
	}{
		{
			name:      "converged builtin, far-end echo only",
			mic:       cancelTone(400, -20),
			out:       cancelTone(400, -35),
			ref:       cancelTone(400, -25),
			converged: true,
			floor:     quietFloor,
			want:      false,
		},
		{
			name:      "converged builtin, near-end voice over echo",
			mic:       cancelSum(echo, near),
			out:       near,
			ref:       cancelTone(400, -35),
			converged: true,
			floor:     quietFloor,
			want:      true,
		},
		{
			name:      "converged builtin, quiet room noise",
			mic:       cancelTone(400, -65),
			out:       cancelTone(400, -65),
			ref:       cancelTone(400, -70),
			converged: true,
			floor:     quietFloor,
			want:      false,
		},
		{
			name:      "converged builtin, -51 dBFS room floor during silent far-end pause",
			mic:       cancelNoise(-51, 1),
			out:       cancelNoise(-51, 1),
			ref:       make([]int16, FrameSamples),
			converged: true,
			floor:     roomFloor51,
			want:      false,
		},
		{
			name:      "converged builtin, -51 dBFS room floor during quiet far-end hiss",
			mic:       cancelNoise(-51, 2),
			out:       cancelNoise(-51, 2),
			ref:       cancelTone(400, -68),
			converged: true,
			floor:     roomFloor51,
			want:      false,
		},
		{
			name:      "unconverged builtin, pure echo at high mic gain",
			mic:       cancelTone(400, -28),
			out:       cancelTone(400, -28),
			ref:       cancelTone(400, -40),
			converged: false,
			floor:     quietFloor,
			want:      false,
		},
		{
			name:      "unconverged builtin, loud near-end over quiet far-end (#484)",
			mic:       cancelTone(700, -32),
			out:       cancelTone(700, -32),
			ref:       cancelTone(400, -66),
			converged: false,
			floor:     roomFloor51,
			want:      true,
		},
		{
			name:      "converged webrtc, far-end echo only",
			mic:       cancelTone(400, -20),
			out:       cancelTone(400, -45),
			ref:       cancelTone(400, -25),
			external:  true,
			converged: true,
			floor:     quietFloor,
			want:      false,
		},
		{
			name:      "converged webrtc, near-end voice over echo",
			mic:       cancelTone(700, -25),
			out:       cancelTone(700, -29),
			ref:       cancelTone(400, -35),
			external:  true,
			converged: true,
			floor:     quietFloor,
			want:      true,
		},
		{
			name:      "converged builtin, late tail after loud far-end syllable",
			mic:       cancelTone(400, -35),
			out:       cancelTone(400, -35),
			ref:       cancelTone(400, -55),
			converged: true,
			floor:     quietFloor,
			tailMS:    dbfsToMS(-22),
			want:      false,
		},
	} {
		if got := nearOverEchoFrame(tc.mic, tc.out, tc.ref, tc.external, tc.converged, tc.floor, tc.tailMS, tc.tailRefMS); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// NearOverEcho requires sustained convergence and consecutive near-end frames (rejecting a
// single-frame click), holds long enough for a wake or stop detection to fire after the word's
// peak, and reads false while idle.
func TestCancellerNearOverEchoStreakAndHold(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := &canceller{now: func() time.Time { return now }}
	c.active.Store(true)
	s := &Source{cancel: c}

	ref := cancelNoise(-35, 188) // broadband playback (a tone reads as a chime)
	echo := cancelTone(400, -35)
	near := cancelTone(700, -25)
	both := cancelSum(echo, near)
	residual := cancelTone(400, -50)

	// Reach sustained convergence on pure far-end echo (15 frames at 15 dB ERLE, after the 100 ms the
	// reference takes to count as broadband).
	for range nearConvFrames + 5 {
		c.noteNear(echo, residual, ref, 15)
		now = now.Add(20 * time.Millisecond)
	}
	if s.NearOverEcho() {
		t.Fatal("pure far-end echo latched NearOverEcho")
	}

	// One near-end frame followed by an echo-only frame must not latch.
	c.noteNear(both, near, ref, 15)
	if s.NearOverEcho() {
		t.Fatal("a single near-end frame latched NearOverEcho")
	}
	c.noteNear(echo, residual, ref, 15)
	if s.NearOverEcho() {
		t.Fatal("an echo-only frame latched NearOverEcho")
	}

	// Two consecutive near-end frames latch and stay latched within nearHold.
	c.noteNear(both, near, ref, 2) // ERLE drops during speech; sustained convergence holds
	c.noteNear(both, near, ref, 2)
	if !s.NearOverEcho() {
		t.Fatal("consecutive near-end frames did not latch NearOverEcho")
	}

	now = now.Add(nearHold / 2)
	if !s.NearOverEcho() {
		t.Fatal("NearOverEcho expired before nearHold")
	}

	// While the canceller is idle, NearOverEcho reports false.
	c.active.Store(false)
	if s.NearOverEcho() {
		t.Fatal("NearOverEcho reported true while canceller was idle")
	}
	c.active.Store(true)

	// Past nearHold, it expires.
	now = now.Add(nearHold)
	if s.NearOverEcho() {
		t.Fatal("NearOverEcho stayed true past nearHold")
	}
}

// Room noise at -51 dBFS (measured on Echo Show 8 and Echo Dot 3 at 26 dB gain) during far-end
// pauses must never latch NearOverEcho, on either built-in or WebRTC.
func TestNearOverEchoRoomFloor51DuringFarEndPauses(t *testing.T) {
	for _, external := range []bool{false, true} {
		name := "builtin"
		if external {
			name = "webrtc"
		}
		t.Run(name, func(t *testing.T) {
			now := time.Unix(1_700_000_000, 0)
			c := &canceller{now: func() time.Time { return now }}
			if external {
				c.ext = &externalStub
			}
			c.active.Store(true)
			s := &Source{cancel: c}

			// Learn the -51 dBFS idle room floor before playback.
			for i := range 50 {
				c.updateFloor(meanSquare(cancelNoise(-51, uint64(i+1))))
				now = now.Add(20 * time.Millisecond)
			}

			// Converge on active far-end playback (20 dB ERLE).
			ref := cancelTone(400, -25)
			farMic := cancelTone(400, -20)
			farOut := cancelNoise(-51, 100)
			for range nearConvFrames + 5 {
				c.noteNear(farMic, farOut, ref, 20)
				now = now.Add(20 * time.Millisecond)
			}
			if s.NearOverEcho() {
				t.Fatal("NearOverEcho latched during pure far-end playback")
			}

			// Far end pauses silently while -51 dBFS room noise stays on the mic.
			silent := make([]int16, FrameSamples)
			for i := range 20 {
				room := cancelNoise(-51, uint64(200+i))
				c.noteNear(room, room, silent, 0)
				now = now.Add(20 * time.Millisecond)
				if s.NearOverEcho() {
					t.Fatalf("NearOverEcho false-triggered on -51 dBFS room floor during silent pause at frame %d", i)
				}
			}

			// Far end leaves quiet -68 dBFS background hiss while -51 dBFS room noise stays.
			hiss := cancelTone(400, -68)
			for i := range 20 {
				room := cancelNoise(-51, uint64(300+i))
				c.noteNear(room, room, hiss, 0)
				now = now.Add(20 * time.Millisecond)
				if s.NearOverEcho() {
					t.Fatalf("NearOverEcho false-triggered on -51 dBFS room floor over quiet far-end hiss at frame %d", i)
				}
			}
		})
	}
}

// externalStub is a non-nil *external sentinel used by unit tests that call noteNear directly
// without starting a helper subprocess.
var externalStub external

// WebRTC at 3-6 dB ERLE on pure far-end audio (warmup, transient, or distortion) must never
// false-trigger NearOverEcho because its sustained convergence bar sits strictly above its 6 dB
// survival ratio.
func TestNearOverEchoWebRTC3To6DBPureFarEnd(t *testing.T) {
	for _, erleDB := range []float64{3.2, 4.5, 5.8} {
		now := time.Unix(1_700_000_000, 0)
		c := &canceller{ext: &externalStub, now: func() time.Time { return now }}
		c.active.Store(true)
		s := &Source{cancel: c}

		ref := cancelTone(400, -25)
		mic := cancelTone(400, -20)
		out := cancelTone(400, -20-erleDB)
		for i := range 40 {
			c.noteNear(mic, out, ref, erleDB)
			now = now.Add(20 * time.Millisecond)
			if s.NearOverEcho() {
				t.Fatalf("WebRTC at %.1f dB ERLE on pure far-end audio false-triggered at frame %d", erleDB, i)
			}
		}
	}
}

// A late room reverberation tail (64-140 ms after a loud far-end syllable stops) must not look
// like near-end speech, whether the far end goes silent or drops to a quiet background.
func TestNearOverEchoLateTailAfterLoudSyllable(t *testing.T) {
	for _, tc := range []struct {
		name     string
		external bool
		converge bool
	}{
		{"converged builtin", false, true},
		{"converged webrtc", true, true},
		{"unconverged builtin", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1_700_000_000, 0)
			c := &canceller{now: func() time.Time { return now }}
			if tc.external {
				c.ext = &externalStub
			}
			c.active.Store(true)
			s := &Source{cancel: c}

			// Quiet room (-65 dBFS) so the -35 dBFS late tail is well above the room floor.
			for i := range 10 {
				c.updateFloor(meanSquare(cancelNoise(-65, uint64(i+1))))
				now = now.Add(20 * time.Millisecond)
			}

			// Loud far-end syllable (-15 dBFS echo, -20 dBFS ref) for 400 ms.
			loudRef := cancelTone(400, -20)
			loudMic := cancelTone(400, -15)
			loudOut := cancelTone(400, -35)
			erle := 20.0
			if !tc.converge {
				loudOut = loudMic
				erle = 0
			}
			for range 20 {
				c.noteNear(loudMic, loudOut, loudRef, erle)
				now = now.Add(20 * time.Millisecond)
			}

			// 60-120 ms after the syllable ends: 3 frames inside the 64 ms tail, then 3 frames
			// past 64 ms where the filter stops predicting and a -35 dBFS late room tail rings.
			quietRef := cancelTone(400, -58)
			silentRef := make([]int16, FrameSamples)
			for i := range 3 {
				// Still inside 64 ms filter reach: small residual.
				c.noteNear(cancelTone(400, -30-float64(i)*3), cancelTone(400, -50), quietRef, erle)
				now = now.Add(20 * time.Millisecond)
			}
			for i := range 4 {
				tail := cancelTone(400, -35-float64(i)*2)
				ref := quietRef
				if i%2 == 0 {
					ref = silentRef
				}
				c.noteNear(tail, tail, ref, 0)
				now = now.Add(20 * time.Millisecond)
				if s.NearOverEcho() {
					t.Fatalf("late room tail after loud far-end syllable false-triggered at frame %d", i)
				}
			}
		})
	}
}

// Real near-end speech over far-end TV (#948) and over quiet far-end call audio (#484) must latch
// NearOverEcho even in a -51 dBFS room.
func TestNearOverEchoRealSpeechAt484And948Levels(t *testing.T) {
	t.Run("948 converged builtin over far-end TV", func(t *testing.T) {
		now := time.Unix(1_700_000_000, 0)
		c := &canceller{now: func() time.Time { return now }}
		c.active.Store(true)
		s := &Source{cancel: c}

		// -51 dBFS room floor (Show 8 / Dot 3 at 26 dB gain).
		for i := range 20 {
			c.updateFloor(meanSquare(cancelNoise(-51, uint64(i+1))))
			now = now.Add(20 * time.Millisecond)
		}

		// Far-end TV playing steadily at -30 dBFS ref, -25 dBFS echo, canceled 20 dB.
		tvRef := cancelNoise(-30, 408) // a TV is broadband
		tvEcho := cancelTone(400, -25)
		tvResidual := cancelTone(400, -45)
		for range nearConvFrames + 5 {
			c.noteNear(tvEcho, tvResidual, tvRef, 20)
			now = now.Add(20 * time.Millisecond)
		}
		if s.NearOverEcho() {
			t.Fatal("TV alone latched NearOverEcho")
		}

		// Local user says wake/stop word at -20 dBFS over the TV (pulling ERLE down to 2 dB).
		near := cancelTone(700, -20)
		both := cancelSum(tvEcho, near)
		c.noteNear(both, near, tvRef, 2)
		now = now.Add(20 * time.Millisecond)
		c.noteNear(both, near, tvRef, 2)
		if !s.NearOverEcho() {
			t.Fatal("real near speech over far-end TV (builtin) did not latch NearOverEcho")
		}
	})

	t.Run("948 converged webrtc over far-end TV", func(t *testing.T) {
		now := time.Unix(1_700_000_000, 0)
		c := &canceller{ext: &externalStub, now: func() time.Time { return now }}
		c.active.Store(true)
		s := &Source{cancel: c}

		for i := range 20 {
			c.updateFloor(meanSquare(cancelNoise(-51, uint64(50+i))))
			now = now.Add(20 * time.Millisecond)
		}

		tvRef := cancelNoise(-30, 441) // a TV is broadband
		tvEcho := cancelTone(400, -25)
		tvOut := cancelTone(400, -45)
		for range nearConvFrames + 5 {
			c.noteNear(tvEcho, tvOut, tvRef, 20)
			now = now.Add(20 * time.Millisecond)
		}
		if s.NearOverEcho() {
			t.Fatal("TV alone (webrtc) latched NearOverEcho")
		}

		// Local user speaks at -19 dBFS; WebRTC --ns low passes it 4 dB down at -23 dBFS.
		mic := cancelTone(700, -19)
		out := cancelTone(700, -23)
		c.noteNear(mic, out, tvRef, 4)
		now = now.Add(20 * time.Millisecond)
		c.noteNear(mic, out, tvRef, 4)
		if !s.NearOverEcho() {
			t.Fatal("real near speech over far-end TV (webrtc) did not latch NearOverEcho")
		}
	})

	t.Run("484 unconverged Dot 3 quiet ref and loud near speech", func(t *testing.T) {
		now := time.Unix(1_700_000_000, 0)
		c := &canceller{now: func() time.Time { return now }}
		c.active.Store(true)
		s := &Source{cancel: c}

		for i := range 20 {
			c.updateFloor(meanSquare(cancelNoise(-51, uint64(100+i))))
			now = now.Add(20 * time.Millisecond)
		}

		// #484 levels: ref at -66 dBFS, local speech at -32 dBFS, 0 dB ERLE.
		quietRef := cancelTone(400, -66)
		near := cancelTone(700, -32)
		c.noteNear(near, near, quietRef, 0)
		now = now.Add(20 * time.Millisecond)
		c.noteNear(near, near, quietRef, 0)
		if !s.NearOverEcho() {
			t.Fatal("real near speech at #484 levels did not latch NearOverEcho")
		}
	})
}

// Sustained convergence requires nearConvFrames consecutive frames and expires after nearConvHold
// of low ERLE, so stale all-time peak ERLE (e.g. from "Calling...") cannot haunt a call.
func TestNearOverEchoSustainedConvergenceExpiry(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := &canceller{ext: &externalStub, now: func() time.Time { return now }}
	c.active.Store(true)
	s := &Source{cancel: c}

	ref := cancelTone(400, -25)
	mic := cancelTone(400, -20)
	outLow := cancelTone(400, -24) // 4 dB ERLE (pure far-end leakage if treated as converged)

	// A single 20 dB ERLE spike must not mark the filter converged.
	c.noteNear(mic, cancelTone(400, -40), ref, 20)
	now = now.Add(20 * time.Millisecond)
	c.noteNear(mic, outLow, ref, 4)
	now = now.Add(20 * time.Millisecond)
	c.noteNear(mic, outLow, ref, 4)
	if s.NearOverEcho() {
		t.Fatal("a single high-ERLE frame marked WebRTC converged")
	}

	// Converge properly, then let nearConvHold elapse with low ERLE: convergence must expire.
	for range nearConvFrames {
		c.noteNear(mic, cancelTone(400, -40), ref, 20)
		now = now.Add(20 * time.Millisecond)
	}
	now = now.Add(nearConvHold + time.Second)
	c.noteNear(mic, outLow, ref, 4)
	now = now.Add(20 * time.Millisecond)
	c.noteNear(mic, outLow, ref, 4)
	if s.NearOverEcho() {
		t.Fatal("stale convergence did not expire after nearConvHold")
	}
}

// Switching engines and falling back from a broken WebRTC helper must clear best, erle, nearAt,
// nearStreak, and convergence state so a fresh cold filter is never treated as converged.
func TestCancellerResetsStatsOnEngineSwitchAndFallback(t *testing.T) {
	c := newCanceller()
	if c == nil {
		t.Fatal("newCanceller returned nil")
	}
	now := time.Unix(1_700_000_000, 0)
	c.now = func() time.Time { return now }
	c.active.Store(true)
	s := &Source{cancel: c}

	seedDirty := func() {
		c.best.Store(25000)
		c.erle.Store(20000)
		c.nearAt.Store(monoNS(now))
		c.nearStreak = 3
		c.convAt = monoNS(now)
		c.convStreak = nearConvFrames
		c.tailMS = dbfsToMS(-20)
		c.tailRefMS = dbfsToMS(-20)
		c.winCount = 5
		c.leak = 0.02
		c.leakSet = true
	}
	checkClean := func(where string) {
		t.Helper()
		if c.best.Load() != 0 || c.erle.Load() != 0 || c.nearAt.Load() != 0 ||
			c.nearStreak != 0 || c.convAt != 0 || c.convStreak != 0 ||
			c.tailMS != 0 || c.tailRefMS != 0 || c.winCount != 0 || c.leakSet {
			t.Fatalf("%s did not reset stats: best=%d erle=%d nearAt=%d nearStreak=%d convAt=%d convStreak=%d winCount=%d leakSet=%v",
				where, c.best.Load(), c.erle.Load(), c.nearAt.Load(), c.nearStreak, c.convAt, c.convStreak, c.winCount, c.leakSet)
		}
		if s.NearOverEcho() {
			t.Fatalf("%s left NearOverEcho true", where)
		}
	}

	// 1. setEngine("builtin") resets stats.
	seedDirty()
	c.setEngine("builtin")
	checkClean("setEngine(builtin)")

	// 2. setEngine("webrtc") resets stats even when falling back to builtin.
	seedDirty()
	c.setEngine("webrtc")
	checkClean("setEngine(webrtc)")

	// 3. WebRTC helper failure fallback inside process() resets stats before running builtin.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	broken := &external{cmd: &exec.Cmd{}, in: w}
	broken.broken.Store(true)

	seedDirty()
	c.ext = broken
	c.engine = "webrtc"
	if _, _, err := c.process(make([]int16, FrameSamples), make([]int16, FrameSamples)); err != nil {
		t.Fatalf("process fallback failed: %v", err)
	}
	if c.ext != nil || c.engine != "builtin" {
		t.Fatalf("broken helper did not fall back to builtin: ext=%v engine=%q", c.ext, c.engine)
	}
	checkClean("process webrtc fallback")
}

// Turning echo cancellation off via SetCanceling(false) clears active and near-end state right away.
func TestSetCancelingFalseClearsNearOverEcho(t *testing.T) {
	c := newCanceller()
	if c == nil {
		t.Fatal("newCanceller returned nil")
	}
	now := time.Unix(1_700_000_000, 0)
	c.now = func() time.Time { return now }
	c.active.Store(true)
	c.hold = refHold
	c.nearAt.Store(monoNS(now))
	c.nearStreak = nearFrames
	s := &Source{cancel: c, canceling: true}

	if !s.Canceling() || !s.NearOverEcho() {
		t.Fatal("expected Canceling and NearOverEcho true before SetCanceling(false)")
	}
	s.SetCanceling(false)
	if s.Canceling() {
		t.Fatal("Canceling stayed true after SetCanceling(false)")
	}
	if s.NearOverEcho() {
		t.Fatal("NearOverEcho stayed true after SetCanceling(false)")
	}
	if c.hold != 0 || c.nearStreak != 0 || c.nearAt.Load() != 0 {
		t.Fatalf("SetCanceling(false) left stale state: hold=%d nearStreak=%d nearAt=%d",
			c.hold, c.nearStreak, c.nearAt.Load())
	}
}

// End-to-end canceller.apply with concurrent NearOverEcho reads under -race.
func TestCancellerApplyAndNearOverEchoConcurrent(t *testing.T) {
	c := newCanceller()
	if c == nil {
		t.Fatal("newCanceller returned nil")
	}
	s := &Source{cancel: c, canceling: true}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				_ = s.NearOverEcho()
				_ = s.NearOverEchoInfo()
				_ = s.Canceling()
				_ = s.ERLE()
			}
		}
	}()

	for i := range 25 {
		raw := rawFrame(i, true)
		c.apply(raw, Average{}.Mix(Decode(raw)))
	}
	s.SetCanceling(false)
	close(done)
	wg.Wait()
}

// Monotonic time in nearAt ignores wall-clock adjustments (backward NTP steps) when using time.Now().
func TestNearAtUsesMonotonicClock(t *testing.T) {
	c := &canceller{}
	c.active.Store(true)
	// Strip monotonic reading on a wall clock shifted 10 s earlier: monoNS on real time.Now()
	// uses monotonic delta from cancelEpoch, so nearAt stays well-behaved across real clocks.
	t0 := time.Now()
	c.nearAt.Store(monoNS(t0))
	if !c.nearOverEcho(t0.Add(nearHold / 2)) {
		t.Fatal("nearOverEcho was false inside nearHold")
	}
	if c.nearOverEcho(t0.Add(nearHold)) {
		t.Fatal("nearOverEcho stayed true at nearHold")
	}
	// A clock read just before another goroutine stored nearAt is near-end speech right now.
	if !c.nearOverEcho(t0.Add(-10 * time.Millisecond)) {
		t.Fatal("nearOverEcho was false on a clock read just before nearAt was stored")
	}
	// A timestamp well earlier than nearAt (negative elapsed) must not stay stuck true.
	if c.nearOverEcho(t0.Add(-5 * time.Second)) {
		t.Fatal("nearOverEcho stayed true on negative elapsed duration")
	}
}

// speechLikeFarEnd generates deterministic speech-like talk-radio audio (formant-shaped spectrum
// with syllabic modulation) at targetDBFS RMS, with an embedded 0.4 s "stop"-like word starting
// at farStopAt (in samples).
func speechLikeFarEnd(n int, targetDBFS float64, farStopAt int, seed uint64) []int16 {
	r := rand.New(rand.NewPCG(seed, 91))
	raw := make([]float64, n)
	var lp1, lp2, hp float64
	for i := range n {
		t := float64(i) / Rate
		w := r.NormFloat64()
		// Simple 2-pole low-pass (~1.8 kHz) + 1-pole high-pass (~180 Hz) for speech-band color.
		lp1 += 0.45 * (w - lp1)
		lp2 += 0.45 * (lp1 - lp2)
		hp += 0.07 * (lp2 - hp)
		band := lp2 - hp
		// Add mild voiced harmonic content + 3.5 Hz syllabic modulation (steady talk radio).
		voice := 0.35*math.Sin(2*math.Pi*165*t+0.3*math.Sin(2*math.Pi*4.1*t)) +
			0.25*math.Sin(2*math.Pi*495*t) +
			0.15*math.Sin(2*math.Pi*1150*t)
		mod := 0.85 + 0.25*math.Sin(2*math.Pi*3.5*t)*(0.7+0.3*math.Sin(2*math.Pi*1.1*t+0.8))
		raw[i] = (band + 0.4*voice) * mod
	}
	// Normalize base speech to targetDBFS.
	var sq float64
	for _, v := range raw {
		sq += v * v
	}
	scale := math.Pow(10, targetDBFS/20) * fullScale / math.Sqrt(sq/float64(n))
	for i := range raw {
		raw[i] *= scale
	}

	// Embed a 0.4 s "stop"-like word inside the far-end signal (+4 dB over average talk radio).
	if farStopAt >= 0 && farStopAt+Rate*2/5 <= n {
		word := stopWordSignal(targetDBFS+4, seed+1000)
		for i, v := range word {
			raw[farStopAt+i] = float64(v)
		}
	}

	out := make([]int16, n)
	for i, v := range raw {
		if v > math.MaxInt16 {
			v = math.MaxInt16
		} else if v < math.MinInt16 {
			v = math.MinInt16
		}
		out[i] = int16(v)
	}
	return out
}

// stopWordSignal builds a 0.4 s (6400 samples) speech-like "stop" utterance (/s/ + /t/ closure +
// /a/ vowel + /p/ burst) normalized to targetDBFS RMS across the 0.4 s word.
func stopWordSignal(targetDBFS float64, seed uint64) []int16 {
	const n = Rate * 2 / 5 // 0.4 s = 6400 samples
	r := rand.New(rand.NewPCG(seed, 37))
	raw := make([]float64, n)
	var prev float64
	for i := range n {
		t := float64(i) / Rate
		switch {
		case i < 1600: // 0..100 ms: /s/ high-frequency fricative
			w := r.NormFloat64()
			hf := w - 0.85*prev
			prev = w
			env := math.Sin(math.Pi * float64(i) / 1600)
			raw[i] = 0.55 * env * hf
		case i < 2080: // 100..130 ms: /t/ closure (quiet)
			raw[i] = 0.05 * r.NormFloat64()
		case i < 5280: // 130..330 ms: /a/ voiced vowel (200 ms)
			u := float64(i-2080) / 3200
			env := 0.4 + 0.6*math.Sin(math.Pi*u)
			v := 0.55*math.Sin(2*math.Pi*140*t) +
				0.65*math.Sin(2*math.Pi*730*t+0.4) +
				0.45*math.Sin(2*math.Pi*1120*t+1.1) +
				0.20*math.Sin(2*math.Pi*2450*t+0.7)
			raw[i] = 1.15 * env * v
		default: // 330..400 ms: /p/ plosive release
			u := float64(i-5280) / float64(n-5280)
			env := math.Exp(-4 * u)
			raw[i] = 0.55 * env * r.NormFloat64()
		}
	}
	var sq float64
	for _, v := range raw {
		sq += v * v
	}
	scale := math.Pow(10, targetDBFS/20) * fullScale / math.Sqrt(sq/float64(n))
	out := make([]int16, n)
	for i, v := range raw {
		s := v * scale
		if s > math.MaxInt16 {
			s = math.MaxInt16
		} else if s < math.MinInt16 {
			s = math.MinInt16
		}
		out[i] = int16(s)
	}
	return out
}

// Reproduces the 2026-12-09 Echo Dot 3 Drop In call: steady speech-like far-end playback arriving
// at ~-28 dBFS reference, acoustic coupling giving 12-20 dB ERLE after convergence (via realistic
// late room tail + mild speaker nonlinearity + -51 dBFS ambient room floor), a "stop"-like word
// inside the far-end audio with no near speech (must stay false), followed by a real ~0.4 s near
// "stop" word at -32 dBFS (must report NearOverEcho true during the word and when detection fires).
func TestNearOverEchoLoudSteadyFarEndDot3(t *testing.T) {
	for _, tc := range []struct {
		name       string
		couplingDB float64 // speaker-to-mic acoustic coupling (dB)
		tailGain   float64 // unmodeled late room tail (>64 ms) relative to early path
		nonlin     float64 // mild speaker saturation
		nearDBFS   float64 // near-end "stop" RMS over 0.4 s
		minERLEDB  float64
		maxERLEDB  float64
	}{
		{
			name:       "0 dB coupling, 12-14 dB ERLE, -32 dBFS near stop",
			couplingDB: 0,
			tailGain:   0.25,
			nonlin:     0.15,
			nearDBFS:   -32,
			minERLEDB:  12.0,
			maxERLEDB:  14.5,
		},
		{
			name:       "0 dB coupling, 13-15 dB ERLE, -32 dBFS near stop",
			couplingDB: 0,
			tailGain:   0.19,
			nonlin:     0.12,
			nearDBFS:   -32,
			minERLEDB:  12.0,
			maxERLEDB:  16.5,
		},
		{
			name:       "0 dB coupling, 17-20 dB ERLE, -32 dBFS near stop",
			couplingDB: 0,
			tailGain:   0.095,
			nonlin:     0.05,
			nearDBFS:   -32,
			minERLEDB:  16.5,
			maxERLEDB:  21.0,
		},
		{
			name:       "+6 dB coupling, 17-20 dB ERLE, -32 dBFS near stop",
			couplingDB: 6,
			tailGain:   0.10,
			nonlin:     0.05,
			nearDBFS:   -32,
			minERLEDB:  16.5,
			maxERLEDB:  21.0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCanceller()
			if c == nil {
				t.Fatal("newCanceller returned nil")
			}
			now := time.Unix(1_700_000_000, 0)
			c.now = func() time.Time { return now }
			c.active.Store(true)
			s := &Source{cancel: c}

			// Learn -51 dBFS idle room floor before the call (Dot 3 at 26 dB mic gain).
			for i := range 50 {
				c.updateFloor(meanSquare(cancelNoise(-51, uint64(10+i))))
				now = now.Add(20 * time.Millisecond)
			}

			const (
				totalSec   = 22
				farStopSec = 10
				nearAtSec  = 20
				totalN     = totalSec * Rate
			)
			ref := speechLikeFarEnd(totalN, -28, farStopSec*Rate, 42)
			nearWord := stopWordSignal(tc.nearDBFS, 777)

			// Build realistic Dot 3 room impulse response:
			// - Early path (within 1024 taps = 64 ms) scaled to couplingDB.
			// - Late reverberation tail (68..135 ms, beyond 1024-tap filter reach) giving 12-20 dB ERLE.
			rng := rand.New(rand.NewPCG(123, 456))
			early := make([]float64, 512)
			early[24] = 0.82
			for k := 25; k < len(early); k++ {
				early[k] = (rng.Float64()*2 - 1) * 0.14 * math.Exp(-float64(k-24)/90)
			}
			var earlyE float64
			for _, v := range early {
				earlyE += v * v
			}
			couplingScale := math.Pow(10, tc.couplingDB/20)
			for k := range early {
				early[k] *= couplingScale / math.Sqrt(earlyE)
			}
			const lateStart, lateLen = 1080, 1000
			late := make([]float64, lateLen)
			var lateE float64
			for k := range late {
				v := (rng.Float64()*2 - 1) * math.Exp(-float64(k)/350)
				late[k] = v
				lateE += v * v
			}
			for k := range late {
				late[k] *= couplingScale * tc.tailGain / math.Sqrt(lateE)
			}

			// Synthesize microphone signal: early echo (with mild speaker nonlinearity) + late tail + -51 dBFS room noise.
			micSig := make([]int16, totalN)
			noiseRMS := math.Pow(10, -51.0/20) * fullScale
			for i := range totalN {
				var eEarly float64
				for k, h := range early {
					if i-k >= 0 {
						eEarly += h * float64(ref[i-k])
					}
				}
				if tc.nonlin > 0 {
					// Mild soft saturation at speaker scale.
					x := eEarly / (fullScale * 0.12)
					eEarly = eEarly * (1 - tc.nonlin*math.Min(1, x*x))
				}
				var eLate float64
				for k, h := range late {
					idx := i - (lateStart + k)
					if idx >= 0 {
						eLate += h * float64(ref[idx])
					}
				}
				room := rng.NormFloat64() * noiseRMS
				v := eEarly + eLate + room
				if i >= nearAtSec*Rate && i < nearAtSec*Rate+len(nearWord) {
					v += float64(nearWord[i-nearAtSec*Rate])
				}
				if v > math.MaxInt16 {
					v = math.MaxInt16
				} else if v < math.MinInt16 {
					v = math.MinInt16
				}
				micSig[i] = int16(v)
			}

			var (
				steadyERLESum   float64
				steadyERLECount int
				farFalseFrames  int
				nearTrueFrames  int
				nearTrueAtFire  bool
				erleAtFire      float64
				infoAtFire      NearOverEchoInfo
				infoAtFarStop   NearOverEchoInfo
			)
			farStopCheck := (farStopSec*Rate + Rate*2/5) / FrameSamples
			fireFrame := (nearAtSec*Rate + len(nearWord) + Rate*3/10) / FrameSamples // 300 ms after word ends
			for f := 0; f*FrameSamples+FrameSamples <= totalN; f++ {
				at := f * FrameSamples
				m := micSig[at : at+FrameSamples]
				r := ref[at : at+FrameSamples]
				out, erleDB, err := c.process(m, r)
				if err != nil {
					t.Fatal(err)
				}
				c.erle.Store(int64(erleDB * 1000))
				c.noteNear(m, out, r, erleDB)

				got := s.NearOverEcho()
				if at >= 8*Rate && at < nearAtSec*Rate {
					steadyERLESum += erleDB
					steadyERLECount++
				}
				if at < nearAtSec*Rate && got {
					farFalseFrames++
				}
				if f == farStopCheck {
					infoAtFarStop = s.NearOverEchoInfo()
				}
				if at >= nearAtSec*Rate && at < nearAtSec*Rate+len(nearWord)+Rate/2 && got {
					nearTrueFrames++
				}
				if f == fireFrame {
					nearTrueAtFire = got
					erleAtFire = erleDB
					infoAtFire = s.NearOverEchoInfo()
				}
				now = now.Add(20 * time.Millisecond)
			}

			steadyERLE := steadyERLESum / float64(steadyERLECount)
			t.Logf("ref=%.1f dBFS mic=%.1f dBFS steady_erle=%.1f dB erle_at_fire=%.1f dB far_false=%d near_true_frames=%d near_at_fire=%v room_floor=%.1f dBFS sustained_erle=%.1f dB far_stop=(out_win=%.1f est_win=%.1f failed=%s) at_fire=(out_win=%.1f est_win=%.1f failed=%s)",
				blockDBFS(ref[:nearAtSec*Rate]), blockDBFS(micSig[:nearAtSec*Rate]),
				steadyERLE, erleAtFire, farFalseFrames, nearTrueFrames, nearTrueAtFire,
				infoAtFire.RoomFloorDBFS, infoAtFire.SustainedERLEDB,
				infoAtFarStop.OutWinDBFS, infoAtFarStop.EstWinDBFS, infoAtFarStop.Failed,
				infoAtFire.OutWinDBFS, infoAtFire.EstWinDBFS, infoAtFire.Failed)

			if steadyERLE < tc.minERLEDB || steadyERLE > tc.maxERLEDB {
				t.Fatalf("steady ERLE %.1f dB outside expected [%.1f, %.1f] dB", steadyERLE, tc.minERLEDB, tc.maxERLEDB)
			}
			if farFalseFrames > 0 {
				t.Errorf("pure far-end speech (including far-end stop word) false-triggered NearOverEcho on %d frames", farFalseFrames)
			}
			if nearTrueFrames == 0 {
				t.Errorf("near-end -32 dBFS stop word never latched NearOverEcho (steady_erle=%.1f dB, erle_at_fire=%.1f dB)", steadyERLE, erleAtFire)
			}
			if !nearTrueAtFire {
				t.Errorf("NearOverEcho was false 300 ms after near-end stop word ended (erle_at_fire=%.1f dB)", erleAtFire)
			}
		})
	}
}

// NearOverEchoInfo reports every check input in dBFS, sustained pure-echo ERLE, and which bar
// failed, while noteNear performs zero heap allocations on the audio path.
func TestNearOverEchoInfoDiagnosticsAndZeroAlloc(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := &canceller{now: func() time.Time { return now }}
	s := &Source{cancel: c}

	// Idle state reports "idle".
	if info := s.NearOverEchoInfo(); info.Active || info.Near || info.Failed != "idle" {
		t.Fatalf("idle info = %+v, want Active=false Near=false Failed=idle", info)
	}

	c.active.Store(true)
	silent := make([]int16, FrameSamples)

	// Silent reference reports "ref_quiet".
	c.noteNear(silent, silent, silent, 0)
	if info := s.NearOverEchoInfo(); info.Failed != "ref_quiet" {
		t.Fatalf("ref_quiet info = %+v, want Failed=ref_quiet", info)
	}

	// Quiet output below nearMinMS reports "min_out".
	c.resetStats()
	c.noteNear(cancelTone(400, -65), cancelTone(400, -65), cancelTone(400, -50), 0)
	if info := s.NearOverEchoInfo(); info.Failed != "min_out" {
		t.Fatalf("min_out info = %+v, want Failed=min_out", info)
	}

	// Output below 10*roomFloor reports "room_floor".
	c.resetStats()
	for i := range 20 {
		c.updateFloor(meanSquare(cancelNoise(-51, uint64(i+1))))
	}
	c.noteNear(cancelTone(400, -45), cancelTone(400, -45), cancelTone(400, -50), 0)
	if info := s.NearOverEchoInfo(); info.Failed != "room_floor" {
		t.Fatalf("room_floor info = %+v, want Failed=room_floor", info)
	}

	// Unconverged echo fails "ref_bar".
	c.resetStats()
	c.noteNear(cancelTone(400, -28), cancelTone(400, -28), cancelTone(400, -40), 0)
	if info := s.NearOverEchoInfo(); info.Failed != "ref_bar" || info.Converged {
		t.Fatalf("ref_bar info = %+v, want Failed=ref_bar Converged=false", info)
	}

	// Converged pure echo fails "echo_bar" with sustained ERLE populated (quiet room floor so
	// output clears 10*roomFloor and specifically hits echo_bar).
	c.resetStats()
	c.roomFloor = nearMinFloorMS
	c.floorSet = true
	ref := cancelNoise(-28, 1042) // broadband playback
	echo := cancelTone(400, -28)
	res := cancelTone(400, -46) // 18 dB ERLE (-46 > -54 room floor bar, < -40 echo bar)
	for range nearConvFrames + 5 {
		c.noteNear(echo, res, ref, 18)
		now = now.Add(20 * time.Millisecond)
	}
	info := s.NearOverEchoInfo()
	// echo (-28 dBFS) minus in-phase residual (-46 dBFS) yields est ~ -29.2 dBFS, so est/out ~ 16.8 dB.
	if info.Near || !info.Converged || info.Failed != "echo_bar" || info.SustainedERLEDB < 16 || info.SustainedERLEDB > 18 {
		t.Fatalf("converged echo info = %+v, want Near=false Converged=true Failed=echo_bar SustainedERLEDB~16.8", info)
	}
	// First near frame fails "streak", second latches "none".
	near := cancelTone(700, -25)
	both := cancelSum(echo, near)
	c.noteNear(both, near, ref, 2)
	if info := s.NearOverEchoInfo(); info.Near || info.Failed != "streak" {
		t.Fatalf("first near frame info = %+v, want Near=false Failed=streak", info)
	}
	now = now.Add(20 * time.Millisecond)
	c.noteNear(both, near, ref, 2)
	if info := s.NearOverEchoInfo(); !info.Near || info.Failed != "none" {
		t.Fatalf("second near frame info = %+v, want Near=true Failed=none", info)
	}

	// LogAttrs includes every expected diagnostic key.
	attrs := s.NearOverEchoInfo().LogAttrs()
	keys := map[string]bool{}
	for i := 0; i+1 < len(attrs); i += 2 {
		if k, ok := attrs[i].(string); ok {
			keys[k] = true
		}
	}
	for _, want := range []string{
		"out_dbfs", "est_dbfs", "out_win_dbfs", "est_win_dbfs",
		"tail_dbfs", "ref_dbfs", "tail_ref_dbfs", "room_floor_dbfs",
		"sustained_erle_db", "converged", "failed",
	} {
		if !keys[want] {
			t.Errorf("LogAttrs missing key %q", want)
		}
	}

	// noteNear must perform zero heap allocations on the audio path.
	allocs := testing.AllocsPerRun(200, func() {
		c.noteNear(echo, res, ref, 18)
	})
	if allocs != 0 {
		t.Errorf("noteNear allocated %.2f times/call, want 0", allocs)
	}
}

// Pure far-end speech-like echo (including a louder "stop"-like far-end word) on an unconverged
// canceller at high physical speaker-to-mic coupling (+22 and +24 dB, matching aec.dtdMaxColdGainSq)
// must never latch NearOverEcho.
func TestNearOverEchoUnconvergedHighCouplingPureFarEnd(t *testing.T) {
	for _, tc := range []struct {
		name       string
		couplingDB float64
		adapting   bool
		farStopMS  int
	}{
		{"+22 dB unconverged (adapting off)", 22, false, 2000},
		{"+24 dB unconverged (adapting off)", 24, false, 2000},
		{"+22 dB cold start (early far stop)", 22, true, 100},
		{"+24 dB cold start (early far stop)", 24, true, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCanceller()
			if c == nil {
				t.Fatal("newCanceller returned nil")
			}
			now := time.Unix(1_700_000_000, 0)
			c.now = func() time.Time { return now }
			c.active.Store(true)
			c.adapting.Store(tc.adapting)
			c.filter.Load().SetAdapting(tc.adapting)
			s := &Source{cancel: c}

			// Learn -51 dBFS idle room floor before playback.
			for i := range 50 {
				c.updateFloor(meanSquare(cancelNoise(-51, uint64(400+i))))
				now = now.Add(20 * time.Millisecond)
			}

			const totalSec = 4
			totalN := totalSec * Rate
			// -46 dBFS ref keeps +24 dB echo at -22 dBFS (and +4 dB far "stop" at -18 dBFS),
			// cleanly above -51 dBFS room noise without clipping int16.
			ref := speechLikeFarEnd(totalN, -46, tc.farStopMS*Rate/1000, 99)

			rng := rand.New(rand.NewPCG(321, 654))
			path := make([]float64, 512)
			path[24] = 0.82
			for k := 25; k < len(path); k++ {
				path[k] = (rng.Float64()*2 - 1) * 0.14 * math.Exp(-float64(k-24)/90)
			}
			var pathE float64
			for _, v := range path {
				pathE += v * v
			}
			scale := math.Pow(10, tc.couplingDB/20) / math.Sqrt(pathE)
			for k := range path {
				path[k] *= scale
			}

			micSig := make([]int16, totalN)
			noiseRMS := math.Pow(10, -51.0/20) * fullScale
			for i := range totalN {
				var v float64
				for k, h := range path {
					if i-k >= 0 {
						v += h * float64(ref[i-k])
					}
				}
				v += rng.NormFloat64() * noiseRMS
				if v > math.MaxInt16 {
					v = math.MaxInt16
				} else if v < math.MinInt16 {
					v = math.MinInt16
				}
				micSig[i] = int16(v)
			}

			farStopEndFrame := (tc.farStopMS*Rate/1000 + Rate*2/5) / FrameSamples
			var (
				falseFrames   int
				firstFalse    = -1
				infoAtFarStop NearOverEchoInfo
			)
			for f := 0; f*FrameSamples+FrameSamples <= totalN; f++ {
				at := f * FrameSamples
				m := micSig[at : at+FrameSamples]
				r := ref[at : at+FrameSamples]
				out, erleDB, err := c.process(m, r)
				if err != nil {
					t.Fatal(err)
				}
				c.erle.Store(int64(erleDB * 1000))
				c.noteNear(m, out, r, erleDB)

				if s.NearOverEcho() {
					falseFrames++
					if firstFalse < 0 {
						firstFalse = f
					}
				}
				if f == farStopEndFrame {
					infoAtFarStop = s.NearOverEchoInfo()
				}
				now = now.Add(20 * time.Millisecond)
			}

			t.Logf("ref=%.1f dBFS mic=%.1f dBFS false_frames=%d first_false=%d far_stop=(out_win=%.1f ref_dbfs=%.1f converged=%v failed=%s)",
				blockDBFS(ref), blockDBFS(micSig), falseFrames, firstFalse,
				infoAtFarStop.OutWinDBFS, infoAtFarStop.RefDBFS, infoAtFarStop.Converged, infoAtFarStop.Failed)

			if falseFrames > 0 {
				t.Errorf("pure far-end speech at +%.0f dB coupling false-triggered NearOverEcho on %d frames (first at frame %d)",
					tc.couplingDB, falseFrames, firstFalse)
			}
			if !tc.adapting && infoAtFarStop.Converged {
				t.Errorf("expected unconverged filter with adapting off, got converged=true")
			}
		})
	}
}

// A muted mic (all zeros) heard nobody: an engine that hands on its echo estimate there (WebRTC's, or
// any filter's -estimate) must not make NearOverEcho report a voice during the mute or after it.
func TestNearOverEchoNeverOnAMutedMic(t *testing.T) {
	for _, ext := range []bool{false, true} {
		now := time.Unix(1_700_000_000, 0)
		c := &canceller{now: func() time.Time { return now }}
		if ext {
			c.ext = &externalStub
		}
		c.active.Store(true)
		s := &Source{cancel: c}

		ref := cancelTone(400, -20)
		mic := make([]int16, len(ref))
		out := cancelTone(400, -22)
		for i := range 40 {
			c.noteNear(mic, out, ref, 12)
			now = now.Add(20 * time.Millisecond)
			if s.NearOverEcho() {
				t.Fatalf("external=%v: a muted mic counted as a voice at frame %d", ext, i)
			}
		}
	}
}
