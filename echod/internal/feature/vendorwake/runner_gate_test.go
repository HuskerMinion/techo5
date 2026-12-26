package vendorwake

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

// fakeClock is a wall clock a test moves by hand; the Runner reads it from its own goroutine.
type fakeClock struct{ ns atomic.Int64 }

func useFakeClock(t *testing.T) *fakeClock {
	c := &fakeClock{}
	c.ns.Store(time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC).UnixNano())
	swap(t, &clock, c.now)
	return c
}

func (c *fakeClock) now() time.Time         { return time.Unix(0, c.ns.Load()) }
func (c *fakeClock) add(d time.Duration)    { c.ns.Add(int64(d)) }
func (c *fakeClock) since(t0 time.Time) int { return int(c.now().Sub(t0) / time.Millisecond) }

// feedTo feeds 20 ms frames until the helper has been written at least samples in all.
func feedTo(t *testing.T, r *Runner, fh *fakeHelper, samples int) {
	t.Helper()
	eventually(t, "frames never reached the helper", func() bool {
		fh.mu.Lock()
		n := fh.frames * FrameSamples
		fh.mu.Unlock()
		if n >= samples {
			return true
		}
		for range 32 {
			r.Feed(make([]int16, FrameSamples))
		}
		return false
	})
}

// settle waits until the Runner has taken every queued detection, and a moment for the last one.
func settle(t *testing.T, fh *fakeHelper) {
	t.Helper()
	eventually(t, "detections never taken", func() bool { return len(fh.lines) == 0 })
	time.Sleep(30 * time.Millisecond)
}

func startGateRunner(t *testing.T) (*Runner, *fakeHelper) {
	t.Helper()
	fh := &fakeHelper{lines: make(chan sandbox.Detection, 16)}
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) { return fh, nil })
	r := Start(adoptedStore(t), Locale, nil, nil)
	t.Cleanup(r.Stop)
	eventually(t, "never ready", r.Ready)
	return r, fh
}

// An engine whose first accept ends far past the stream (the Echo 2nd gen's older engine, #866) wakes
// on every later word, warns once about its positions, and still tells a quick repeat apart by time.
func TestRunnerWakesAfterAGarbageEnd(t *testing.T) {
	logs := captureLogs(t)
	c := useFakeClock(t)
	r, fh := startGateRunner(t)
	feedTo(t, r, fh, 16000)

	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 8000, End: 1 << 40}
	eventually(t, "first word not heard", r.heardAlexa)
	for _, d := range []sandbox.Detection{
		{Keyword: "ALEXA", Type: 2, Begin: 9000, End: 1 << 40},
		{Keyword: "ALEXA", Type: 2, Begin: 10000, End: 18000},
		{Keyword: "ALEXA", Type: 2, Begin: 3 << 30, End: 1<<40 + 7},
	} {
		c.add(15 * time.Second)
		fh.lines <- d
		eventually(t, "a word 15 s after a garbage end not heard", r.heardAlexa)
	}

	// The same word reported again by an engine whose positions cannot be used: a repeat within
	// repeatWithinByTime, a new word after it.
	c.add(15 * time.Second)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 8000, End: 1 << 40}
	eventually(t, "word not heard", r.heardAlexa)
	c.add(500 * time.Millisecond)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 8000, End: 1 << 40}
	settle(t, fh)
	if r.Heard(wordKeyword) {
		t.Fatal("a report 0.5 s after a wake with unusable positions woke again")
	}
	c.add(1100 * time.Millisecond)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 8000, End: 1 << 40}
	eventually(t, "a word 1.6 s after a wake with unusable positions not heard", r.heardAlexa)

	if got := logs.matching(slog.LevelWarn, "vendor wake: engine positions out of range; telling a repeated report apart by time"); len(got) != 1 {
		t.Fatalf("out-of-range warnings = %d, want 1 per helper", len(got))
	} else {
		wantUint64Attr(t, got[0], "end", 1<<40)
	}
	// A word is heard a moment before its line is logged.
	eventually(t, "the last word was not logged", func() bool {
		return len(logs.matching(slog.LevelInfo, "vendor wake: word accepted")) >= 6
	})
	accepted := logs.matching(slog.LevelInfo, "vendor wake: word accepted")
	if len(accepted) != 6 {
		t.Fatalf("word accepted lines = %d, want 6", len(accepted))
	}
	if u, _ := accepted[0].attrs["positions_usable"].(bool); u {
		t.Error("the garbage end was logged as usable")
	}
	if u, _ := accepted[2].attrs["positions_usable"].(bool); !u {
		t.Error("a sane accept was logged as unusable")
	}
	if n, _ := accepted[5].attrs["repeats_before"].(int64); n != 1 {
		t.Errorf("repeats_before = %v, want 1", accepted[5].attrs["repeats_before"])
	}
}

// The Dot 4 and Dot 5 engine's double report of one word (here the same begin and end twice, ms
// apart) gives one wake.
func TestRunnerDoubleReportOneWake(t *testing.T) {
	useFakeClock(t)
	r, fh := startGateRunner(t)
	feedTo(t, r, fh, 48000)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 20000, End: 30000}
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 20000, End: 30000}
	eventually(t, "word not heard", r.heardAlexa)
	settle(t, fh)
	if r.Heard(wordKeyword) {
		t.Fatal("one word reported twice woke twice")
	}
}

// STOP right after a wake whose end is garbage is still taken, by time; one past stopWithin is not.
func TestRunnerStopAfterAGarbageEnd(t *testing.T) {
	c := useFakeClock(t)
	r, fh := startGateRunner(t)
	feedTo(t, r, fh, 48000)

	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 8000, End: 1 << 40}
	eventually(t, "word not heard", r.heardAlexa)
	c.add(800 * time.Millisecond)
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: 30000, End: 40000}
	eventually(t, "STOP after a garbage-end wake not reported", r.heardStopAlexa)
	if r.Heard(wordKeyword) {
		t.Fatal("STOP woke")
	}

	c.add(15 * time.Second)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 8000, End: 1 << 40}
	eventually(t, "word not heard", r.heardAlexa)
	c.add(2500 * time.Millisecond)
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: 30000, End: 40000}
	settle(t, fh)
	if r.HeardStop(wordKeyword) {
		t.Fatal("STOP 2.5 s after the wake was reported")
	}
}

// Zero-length positions (0..0, or begin == end) take the time rule: a repeat within 1.5 s is the same
// word, a STOP right after the wake is taken, and a fresh word later wakes again.
func TestRunnerZeroLengthPositions(t *testing.T) {
	for _, pos := range []uint64{0, 16000} {
		c := useFakeClock(t)
		r, fh := startGateRunner(t)
		feedTo(t, r, fh, 48000)
		word := sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: pos, End: pos}
		fh.lines <- word
		eventually(t, "word not heard", r.heardAlexa)
		c.add(time.Second)
		fh.lines <- word
		settle(t, fh)
		if r.Heard(wordKeyword) {
			t.Fatalf("%d..%d: the same word 1 s later woke again", pos, pos)
		}
		c.add(500 * time.Millisecond)
		fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: pos, End: pos}
		eventually(t, "STOP right after a zero-length wake not reported", r.heardStopAlexa)
		c.add(15 * time.Second)
		fh.lines <- word
		eventually(t, "a fresh word 15 s later not heard", r.heardAlexa)
	}
}

// With usable positions, two real words 3 s apart both wake; and an accept that begins inside the last
// word is a repeat only within repeatWithin, so it cannot keep the word out for longer.
func TestRunnerUsablePositionsTwoWords(t *testing.T) {
	c := useFakeClock(t)
	r, fh := startGateRunner(t)
	feedTo(t, r, fh, 160000)

	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 16000, End: 28000}
	eventually(t, "first word not heard", r.heardAlexa)
	c.add(3 * time.Second)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 64000, End: 76000}
	eventually(t, "second word 3 s later not heard", r.heardAlexa)

	c.add(time.Second)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 70000, End: 90000}
	settle(t, fh)
	if r.Heard(wordKeyword) {
		t.Fatal("a report beginning inside the last word, 1 s later, woke")
	}
	c.add(1500 * time.Millisecond)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 70000, End: 92000}
	eventually(t, "a report 2.5 s after the wake was kept out", r.heardAlexa)
}

// positions are unusable when the end is not past the begin, the word is longer than 3 s, or the end is
// more than 1 s past the samples fed.
func TestUsablePositions(t *testing.T) {
	for _, tc := range []struct {
		begin, end, fed uint64
		want            bool
	}{
		{16000, 28000, 32000, true},
		{16000, 28000, 12000, true}, // within the slack
		{16000, 28001, 12000, false},
		{28000, 16000, 32000, false},
		{0, maxWordSamples, 64000, true},
		{0, maxWordSamples + 1, 64000, false},
		{8000, 1 << 40, 32000, false},
		{0, 0, 32000, false}, // a word with no length says nothing about where it was
		{16000, 16000, 32000, false},
	} {
		d := sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: tc.begin, End: tc.end}
		if got := usablePositions(d, tc.fed); got != tc.want {
			t.Errorf("usablePositions(%d..%d, fed %d) = %v, want %v", tc.begin, tc.end, tc.fed, got, tc.want)
		}
	}
}

// At most wakeLogBurst "word accepted" lines per wakeLogInterval; the first line after says how many
// were left out.
func TestWakeLogRateLimit(t *testing.T) {
	logs := captureLogs(t)
	c := useFakeClock(t)
	var l wakeLog
	d := sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 1, End: 2}
	t0 := c.now()
	for range 25 {
		l.wake(d, true, 0, c.now())
		c.add(time.Second)
	}
	if got := logs.matching(slog.LevelInfo, "vendor wake: word accepted"); len(got) != wakeLogBurst {
		t.Fatalf("lines in %d ms = %d, want %d", c.since(t0), len(got), wakeLogBurst)
	}
	c.add(wakeLogInterval)
	l.wake(d, true, 0, c.now())
	got := logs.matching(slog.LevelInfo, "vendor wake: word accepted")
	if len(got) != wakeLogBurst+1 {
		t.Fatalf("lines after the interval = %d, want %d", len(got), wakeLogBurst+1)
	}
	wantUint64Attr(t, got[wakeLogBurst], "lines_left_out", 15)
	if _, ok := got[0].attrs["lines_left_out"]; ok {
		t.Error("lines_left_out on a line with nothing left out")
	}
}

// The end the engine reports becomes a time: how far it is behind the audio written to the helper and the
// audio still waiting for it. An end that cannot be the word just heard is none (#1155).
func TestWordEnd(t *testing.T) {
	now := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	const ms = sandbox.SampleRate / 1000
	for _, l := range []struct {
		name             string
		usable           bool
		end, fed, queued uint64
		want             time.Duration // before now; -1 for none
	}{
		{"reported 150 ms after", true, 10000 * ms, 10150 * ms, 0, 150 * time.Millisecond},
		{"with 40 ms waiting", true, 10000 * ms, 10150 * ms, 40 * ms, 190 * time.Millisecond},
		{"at the last sample", true, 10000 * ms, 10000 * ms, 0, 0},
		{"positions unusable", false, 10000 * ms, 10150 * ms, 0, -1},
		{"ahead of the audio", true, 10151 * ms, 10150 * ms, 0, -1},
		{"long past", true, 1000 * ms, 10150 * ms, 0, -1},
		{"at the limit", true, 10000 * ms, 10600 * ms, 0, maxEndAge},
		{"past the limit", true, 10000 * ms, 10600*ms + 1, 0, -1},
		{"near zero, so long ago that the time wraps round to 100 ms", true, 0, 18446744074 + 100*ms, 0, -1},
	} {
		got := wordEnd(l.usable, l.end, l.fed, l.queued, now)
		switch {
		case l.want < 0 && got != nil:
			t.Errorf("%s: %v, want none", l.name, *got)
		case l.want >= 0 && (got == nil || now.Sub(*got) != l.want):
			t.Errorf("%s: %v, want %v before %v", l.name, got, l.want, now)
		}
	}
}
