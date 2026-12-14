package vendorwake

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

// adoptedStore makes a store that already holds the en-US manifest.
func adoptedStore(t *testing.T) string {
	t.Helper()
	store := t.TempDir()
	m, _ := sandbox.DefaultManifest(Locale)
	p := filepath.Join(store, DirName, filepath.FromSlash(strings.TrimPrefix(m, "/")))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	return store
}

type fakeHelper struct {
	mu     sync.Mutex
	frames int
	lines  chan sandbox.Detection
	closed bool
}

func (f *fakeHelper) Write(pcm []int16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frames++
	return nil
}
func (f *fakeHelper) Lines() <-chan sandbox.Detection { return f.lines }
func (f *fakeHelper) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func swap[T any](t *testing.T, p *T, v T) {
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

// A unit whose Fire OS has no engine gives up with a reason for the owner, and never spawns.
func TestRunnerAdoptFailureIsReported(t *testing.T) {
	swap(t, &adoptRun, func(context.Context, string) (string, int, error) { return "no engine\n", 6, nil })
	swap(t, &spawn, func(context.Context, string, string) (helper, error) {
		t.Error("spawned without an adopted engine")
		return nil, errors.New("no")
	})
	r := Start(t.TempDir(), Locale, nil)
	defer r.Stop()
	eventually(t, "no failure reported", func() bool { _, ok := r.Failed(); return ok })
	if msg, _ := r.Failed(); !strings.Contains(msg, "no Amazon wake engine") {
		t.Errorf("reason %q", msg)
	}
}

// Adopting succeeds when the script leaves the manifest; a script that says 0 but leaves none fails.
func TestEnsureAdopted(t *testing.T) {
	store := t.TempDir()
	swap(t, &adoptRun, func(context.Context, string) (string, int, error) { return "", 0, nil })
	if err := EnsureAdopted(context.Background(), store, Locale); err == nil {
		t.Fatal("no manifest after adopting: want an error")
	}
	calls := 0
	swap(t, &adoptRun, func(context.Context, string) (string, int, error) { calls++; return "", 0, nil })
	if err := EnsureAdopted(context.Background(), adoptedStore(t), Locale); err != nil || calls != 0 {
		t.Fatalf("already adopted: err=%v calls=%d", err, calls)
	}
}

// Frames reach the helper; an accepted detection is heard once, a turned-down candidate never.
func TestRunnerFeedsAndHears(t *testing.T) {
	fh := &fakeHelper{lines: make(chan sandbox.Detection, 4)}
	swap(t, &spawn, func(context.Context, string, string) (helper, error) { return fh, nil })
	r := Start(adoptedStore(t), Locale, nil)
	defer r.Stop()
	eventually(t, "frames never reached the helper", func() bool {
		r.Feed(make([]int16, 320))
		fh.mu.Lock()
		defer fh.mu.Unlock()
		return fh.frames > 0
	})
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 0}
	time.Sleep(50 * time.Millisecond)
	if r.Heard() {
		t.Fatal("a turned-down candidate was heard")
	}
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2}
	eventually(t, "accepted detection not heard", r.Heard)
	if r.Heard() {
		t.Error("heard twice for one detection")
	}
}

// One word reported twice (the Dot 4 and Dot 5 engine's second report, beginning inside the first) wakes
// once, a STOP the ALEXA set spots right after it reports a stop rather than a second wake, and the next
// word wakes again (bench Dot 5).
func TestRunnerHearsEachWordOnce(t *testing.T) {
	fh := &fakeHelper{lines: make(chan sandbox.Detection, 4)}
	swap(t, &spawn, func(context.Context, string, string) (helper, error) { return fh, nil })
	r := Start(adoptedStore(t), Locale, nil)
	defer r.Stop()
	eventually(t, "never ready", r.Ready)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 111040, End: 120000}
	eventually(t, "first report not heard", r.Heard)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 118880, End: 136320}
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: 137000, End: 142000}
	eventually(t, "STOP after ALEXA not reported", r.HeardStop)
	if r.Heard() {
		t.Fatal("the same word, or its STOP, was heard as a wake again")
	}
	if r.HeardStop() {
		t.Fatal("STOP reported twice for one detection")
	}
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 150560, End: 158400}
	eventually(t, "the next word not heard", r.Heard)
}

// STOP is reported only once within stopWindowSamples (2 s) after an accepted ALEXA wake; STOP alone,
// outside the window, at or before the wake's end, turned down (Type 0), or after a duplicate ALEXA
// report is ignored.
func TestRunnerStopWindow(t *testing.T) {
	fh := &fakeHelper{lines: make(chan sandbox.Detection, 16)}
	swap(t, &spawn, func(context.Context, string, string) (helper, error) { return fh, nil })
	r := Start(adoptedStore(t), Locale, nil)
	defer r.Stop()
	eventually(t, "never ready", r.Ready)

	// STOP without a preceding ALEXA is ignored.
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: 1000, End: 8000}
	time.Sleep(50 * time.Millisecond)
	if r.Heard() || r.HeardStop() {
		t.Fatal("STOP alone woke or stopped without a preceding ALEXA")
	}

	// ALEXA followed by a candidate STOP (Type 0), an out-of-order STOP ending at wakeEnd, and then
	// an accepted STOP right at the 2 s window edge: only the accepted STOP fires, once.
	const wake1End = 32000
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 20000, End: wake1End}
	eventually(t, "wake 1 not heard", r.Heard)
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 0, Begin: wake1End + 1000, End: wake1End + 6000}
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: wake1End - 4000, End: wake1End}
	time.Sleep(50 * time.Millisecond)
	if r.HeardStop() {
		t.Fatal("candidate STOP or STOP at wakeEnd fired")
	}
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: wake1End + 24000, End: wake1End + stopWindowSamples}
	eventually(t, "STOP at window edge not reported", r.HeardStop)
	// A second STOP for the same wake and a duplicate overlapping ALEXA after it do not fire or re-arm.
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: wake1End + 26000, End: wake1End + stopWindowSamples}
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: wake1End - 1000, End: wake1End + 8000}
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: wake1End + 9000, End: wake1End + 14000}
	time.Sleep(50 * time.Millisecond)
	if r.Heard() || r.HeardStop() {
		t.Fatal("second STOP or duplicate ALEXA woke or re-armed STOP")
	}

	// ALEXA followed by STOP just past the 2 s window (wakeEnd + stopWindowSamples + 1) is ignored.
	const wake2End = 120000
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 110000, End: wake2End}
	eventually(t, "wake 2 not heard", r.Heard)
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: wake2End + 25000, End: wake2End + stopWindowSamples + 1}
	time.Sleep(50 * time.Millisecond)
	if r.HeardStop() {
		t.Fatal("STOP outside the 2 s window was reported")
	}
}

// A helper that keeps stopping is restarted with a pause, then given up on after crashCap stops.
func TestRunnerGivesUpAfterCrashes(t *testing.T) {
	swap(t, &backoffMin, time.Millisecond)
	swap(t, &backoffMax, 4*time.Millisecond)
	var mu sync.Mutex
	spawns := 0
	swap(t, &spawn, func(context.Context, string, string) (helper, error) {
		mu.Lock()
		spawns++
		mu.Unlock()
		lines := make(chan sandbox.Detection)
		close(lines) // ends at once, as a crashed helper's output does
		return &fakeHelper{lines: lines}, nil
	})
	r := Start(adoptedStore(t), Locale, nil)
	defer r.Stop()
	eventually(t, "never gave up", func() bool { _, ok := r.Failed(); return ok })
	mu.Lock()
	defer mu.Unlock()
	if spawns != crashCap {
		t.Errorf("spawned %d times, want %d", spawns, crashCap)
	}
}

// Feed never blocks, however far behind the engine is.
func TestRunnerFeedNeverBlocks(t *testing.T) {
	swap(t, &adoptRun, func(ctx context.Context, _ string) (string, int, error) { <-ctx.Done(); return "", 1, nil })
	r := Start(t.TempDir(), Locale, nil)
	defer r.Stop()
	start := time.Now()
	for i := 0; i < 10*frameQueue; i++ {
		r.Feed(make([]int16, 320))
	}
	if time.Since(start) > time.Second || r.dropped.Load() == 0 {
		t.Fatalf("took %v, dropped %d", time.Since(start), r.dropped.Load())
	}
}

// A copy still held by the word's previous run (let go a moment ago) is waited out, not reported.
func TestRunnerWaitsOutABusyCopy(t *testing.T) {
	swap(t, &busyRetry, time.Millisecond)
	store := t.TempDir()
	var mu sync.Mutex
	tries := 0
	swap(t, &adoptRun, func(context.Context, string) (string, int, error) {
		mu.Lock()
		defer mu.Unlock()
		if tries++; tries < 3 {
			return "busy", 4, nil
		}
		// The third try finds the copy free and adopts.
		m, _ := sandbox.DefaultManifest(Locale)
		p := filepath.Join(store, DirName, filepath.FromSlash(strings.TrimPrefix(m, "/")))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("m"), 0o644)
		return "", 0, nil
	})
	fh := &fakeHelper{lines: make(chan sandbox.Detection)}
	spawned := make(chan struct{}, 1)
	swap(t, &spawn, func(context.Context, string, string) (helper, error) {
		select {
		case spawned <- struct{}{}:
		default:
		}
		return fh, nil
	})
	r := Start(store, Locale, nil)
	defer r.Stop()
	select {
	case <-spawned:
	case <-time.After(3 * time.Second):
		t.Fatal("never spawned after the copy came free")
	}
	if why, failed := r.Failed(); failed {
		t.Fatalf("gave up: %s", why)
	}
}

// A Runner waits for the one before it to end, and is not ready until its helper is up.
func TestRunnerWaitsForThePreviousAndReportsReady(t *testing.T) {
	fh := &fakeHelper{lines: make(chan sandbox.Detection)}
	swap(t, &spawn, func(context.Context, string, string) (helper, error) { return fh, nil })
	prev := make(chan struct{})
	r := Start(adoptedStore(t), Locale, prev)
	defer r.Stop()
	time.Sleep(50 * time.Millisecond)
	if r.Ready() {
		t.Fatal("ready while the previous one still runs")
	}
	close(prev)
	eventually(t, "never ready", r.Ready)
}

// Stopped while it waits for the previous one, a Runner ends without starting anything, and is done only
// once the previous one is: a word chosen again after it must still wait for that helper (release review).
func TestRunnerStoppedWhileWaiting(t *testing.T) {
	swap(t, &spawn, func(context.Context, string, string) (helper, error) {
		t.Error("spawned")
		return nil, errors.New("no")
	})
	prev := make(chan struct{})
	r := Start(adoptedStore(t), Locale, prev)
	if r.StopWithin(100 * time.Millisecond) {
		t.Fatal("done while the previous one still runs")
	}
	close(prev)
	if !r.StopWithin(time.Second) {
		t.Fatal("did not stop")
	}
}

// Stopped mid-copy, the script's whole process group gets SIGTERM: its long child ends at once and its
// trap runs (which on a Dot unmounts Fire OS and frees the lock), well inside the wait.
func TestAdoptRunStopsTheScriptsGroupGently(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "adopt")
	mark := filepath.Join(dir, "trapped")
	body := "#!/bin/sh\ntrap 'echo yes > " + mark + "; exit 143' TERM\nsleep 60\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	swap(t, &adoptScript, script)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := adoptRun(ctx, Locale)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the deadline", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v: the child was not stopped with the script", took)
	}
	if b, _ := os.ReadFile(mark); strings.TrimSpace(string(b)) != "yes" {
		t.Error("the script's TERM trap did not run")
	}
}
