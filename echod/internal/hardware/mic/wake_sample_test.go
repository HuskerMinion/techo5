package mic

import (
	"testing"
)

// History tracks monotonic sample positions across wraps and slices exact sample ranges.
func TestHistoryFromSample(t *testing.T) {
	var h history
	frame1 := make([]int16, FrameSamples)
	frame2 := make([]int16, FrameSamples)
	for i := range frame1 {
		frame1[i] = int16(i + 1)
		frame2[i] = int16(FrameSamples + i + 1)
	}

	if pos := h.add(frame1); pos != 0 {
		t.Fatalf("first add pos = %d, want 0", pos)
	}
	if pos := h.add(frame2); pos != FrameSamples {
		t.Fatalf("second add pos = %d, want %d", pos, FrameSamples)
	}
	if got := h.totalSamples(); got != 2*FrameSamples {
		t.Fatalf("totalSamples = %d, want %d", got, 2*FrameSamples)
	}

	// Slice starting mid-frame through end.
	got, start, end := h.fromSample(100)
	if start != 100 || end != 2*FrameSamples || len(got) != 2*FrameSamples-100 {
		t.Fatalf("fromSample(100) = len %d [%d..%d], want len %d [100..%d]", len(got), start, end, 2*FrameSamples-100, 2*FrameSamples)
	}
	if got[0] != 101 || got[len(got)-1] != int16(2*FrameSamples) {
		t.Fatalf("fromSample(100) edge values = %d..%d, want 101..%d", got[0], got[len(got)-1], 2*FrameSamples)
	}

	// Asking at or past the boundary returns empty with start == end.
	got, start, end = h.fromSample(2 * FrameSamples)
	if len(got) != 0 || start != 2*FrameSamples || end != 2*FrameSamples {
		t.Fatalf("fromSample(end) = len %d [%d..%d]", len(got), start, end)
	}
	got, start, end = h.fromSample(2*FrameSamples + 500)
	if len(got) != 0 || start != 2*FrameSamples || end != 2*FrameSamples {
		t.Fatalf("fromSample(future) = len %d [%d..%d]", len(got), start, end)
	}

	// Fill past the ring capacity so older samples are evicted, and verify clamping.
	chunk := make([]int16, 1000)
	for n := 0; n < historySamples/1000+5; n++ {
		for i := range chunk {
			chunk[i] = int16((n*1000 + i) % 30000)
		}
		h.add(chunk)
	}
	total := h.totalSamples()
	oldest := total - uint64(historySamples)
	got, start, end = h.fromSample(0)
	if start != oldest || end != total || len(got) != historySamples {
		t.Fatalf("evicted fromSample(0) = len %d [%d..%d], want len %d [%d..%d]", len(got), start, end, historySamples, oldest, total)
	}
	// Requesting just the last 250 samples across a wrap returns exact values.
	got, start, end = h.fromSample(total - 250)
	if start != total-250 || end != total || len(got) != 250 {
		t.Fatalf("tail fromSample = len %d [%d..%d]", len(got), start, end)
	}
}

// ListenStamped tags each frame with its history sample position and ListenFromSample hands off to
// live frames at the exact capture boundary without a gap or overlap.
func TestListenStampedAndFromSample(t *testing.T) {
	s := New()
	stamped, unsubStamped := s.ListenStamped("test-stamped")
	defer unsubStamped()

	raw := make([]byte, FrameSamples*Channels*Bits/8)
	s.broadcastWithCut(raw, false)
	s.broadcastWithCut(raw, false)

	f1 := <-stamped
	f2 := <-stamped
	if f1.SamplePos != 0 || f2.SamplePos != FrameSamples {
		t.Fatalf("SamplePos = %d, %d; want 0, %d", f1.SamplePos, f2.SamplePos, FrameSamples)
	}
	if f1.At.IsZero() || f2.At.Before(f1.At) {
		t.Fatalf("timestamps out of order: %v, %v", f1.At, f2.At)
	}

	live, pre, start, end, unsubLive := s.ListenFromSample("test-live", 160)
	defer unsubLive()
	if start != 160 || end != 2*FrameSamples || len(pre) != 2*FrameSamples-160 {
		t.Fatalf("ListenFromSample = len %d [%d..%d]", len(pre), start, end)
	}

	// Next broadcast arrives on both live and stamped at position 2*FrameSamples.
	s.broadcastWithCut(raw, false)
	f3 := <-stamped
	liveFrame := <-live
	if f3.SamplePos != end || len(liveFrame) != FrameSamples {
		t.Fatalf("handoff mismatch: f3.SamplePos=%d end=%d len(live)=%d", f3.SamplePos, end, len(liveFrame))
	}
}
