package mic

import (
	"math"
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

// Near-end speech over far-end playback must clear nearOverEchoFrame, while far-end echo alone
// (converged or cold, built-in or WebRTC) and quiet room noise must not.
func TestNearOverEchoFrame(t *testing.T) {
	echo := cancelTone(400, -35)
	near := cancelTone(700, -25)

	for _, tc := range []struct {
		name      string
		mic       []int16
		out       []int16
		ref       []int16
		external  bool
		converged bool
		want      bool
	}{
		{
			name:      "converged builtin, far-end echo only",
			mic:       cancelTone(400, -20),
			out:       cancelTone(400, -35),
			ref:       cancelTone(400, -25),
			converged: true,
			want:      false,
		},
		{
			name:      "converged builtin, near-end voice over echo",
			mic:       cancelSum(echo, near),
			out:       near,
			ref:       cancelTone(400, -35),
			converged: true,
			want:      true,
		},
		{
			name:      "converged builtin, quiet room noise",
			mic:       cancelTone(400, -65),
			out:       cancelTone(400, -65),
			ref:       cancelTone(400, -70),
			converged: true,
			want:      false,
		},
		{
			name:      "unconverged builtin, pure echo at high mic gain",
			mic:       cancelTone(400, -28),
			out:       cancelTone(400, -28),
			ref:       cancelTone(400, -40),
			converged: false,
			want:      false,
		},
		{
			name:      "unconverged builtin, loud near-end over quiet far-end",
			mic:       cancelTone(700, -25),
			out:       cancelTone(700, -25),
			ref:       cancelTone(400, -55),
			converged: false,
			want:      true,
		},
		{
			name:      "converged webrtc, far-end echo only",
			mic:       cancelTone(400, -20),
			out:       cancelTone(400, -45),
			ref:       cancelTone(400, -25),
			external:  true,
			converged: true,
			want:      false,
		},
		{
			name:      "converged webrtc, near-end voice over echo",
			mic:       cancelTone(700, -25),
			out:       cancelTone(700, -29),
			ref:       cancelTone(400, -35),
			external:  true,
			converged: true,
			want:      true,
		},
	} {
		if got := nearOverEchoFrame(tc.mic, tc.out, tc.ref, tc.external, tc.converged); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// NearOverEcho requires consecutive near-end frames (rejecting a single-frame click), holds long
// enough for a wake or stop detection to fire after the word's peak, and reads false while idle.
func TestCancellerNearOverEchoStreakAndHold(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := &canceller{now: func() time.Time { return now }}
	c.active.Store(true)
	c.best.Store(15000) // 15 dB converged
	s := &Source{cancel: c}

	ref := cancelTone(400, -35)
	echo := cancelTone(400, -35)
	near := cancelTone(700, -25)
	both := cancelSum(echo, near)
	residual := cancelTone(400, -50)

	// One near-end frame followed by an echo-only frame must not latch.
	c.noteNear(both, near, ref)
	if s.NearOverEcho() {
		t.Fatal("a single near-end frame latched NearOverEcho")
	}
	c.noteNear(echo, residual, ref)
	if s.NearOverEcho() {
		t.Fatal("an echo-only frame latched NearOverEcho")
	}

	// Two consecutive near-end frames latch and stay latched within nearHold.
	c.noteNear(both, near, ref)
	c.noteNear(both, near, ref)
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
