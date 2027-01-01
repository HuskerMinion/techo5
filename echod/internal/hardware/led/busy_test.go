package led

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func busyFixture() *Busy { return NewDriver(nil).Busy() }

func TestBusyShowsWorkUntilItIsDone(t *testing.T) {
	b := busyFixture()

	if got := b.claim.get(); !got.empty() {
		t.Fatalf("the ring is showing %+v before any work started", got)
	}

	task := b.Start(WorkWakeWord)
	if !b.Running() {
		t.Error("not running with work started")
	}

	effect, base := WorkWakeWord.appearance()
	if got := b.claim.get(); got.Effect != effect || got.Base != base {
		t.Errorf("showing %q in %+v, want %q in %+v", got.Effect, got.Base, effect, base)
	}

	task.Done()
	if b.Running() {
		t.Error("still running after the work was done")
	}
	if got := b.claim.get(); !got.empty() {
		t.Errorf("the ring is still showing %+v", got)
	}
}

// Several things may be working at once, and the ring is only given back when the last of them
// finishes — otherwise whichever finished first would take the indication away from the rest.
func TestBusyHoldsUntilTheLastWorkFinishes(t *testing.T) {
	b := busyFixture()

	first, second := b.Start(WorkWakeWord), b.Start(WorkWakeWord)

	second.Done()
	if !b.Running() {
		t.Fatal("gave the ring back with work still outstanding")
	}

	first.Done()
	if b.Running() {
		t.Error("still running with nothing outstanding")
	}
}

// Done is what a caller defers, so calling it again must not take the ring away from work that started
// since.
func TestBusyDoneTwiceLeavesOtherWorkAlone(t *testing.T) {
	b := busyFixture()

	task := b.Start(WorkWakeWord)
	task.Done()

	b.Start(WorkWakeWord)
	task.Done()

	if !b.Running() {
		t.Error("a second Done on finished work gave away the ring")
	}
}

func TestBusyDoneOnNothing(t *testing.T) {
	var task *Task
	task.Done()
}

// shortLimit makes the limit short enough to wait out, and gives the test the log.
func shortLimit(t *testing.T, d time.Duration) *bytes.Buffer {
	t.Helper()
	was, wasLog := busyLimit, slog.Default()
	var out bytes.Buffer
	busyLimit = d
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { busyLimit = was; slog.SetDefault(wasLog) })
	return &out
}

// Work that says it is still going keeps the ring past the limit, and ends without the warning for
// work nothing finished: an update's download and install take longer than the limit and report as
// they go.
func TestBusyWorkThatSaysItIsStillGoingKeepsTheRing(t *testing.T) {
	const limit = 150 * time.Millisecond
	out := shortLimit(t, limit)
	b := busyFixture()

	task := b.Start(WorkUpdate)
	for range 6 { // three limits long, a word every half limit
		time.Sleep(limit / 2)
		task.Still()
		if !b.Running() {
			t.Fatalf("the ring was given back with the work still reporting:\n%s", out)
		}
	}
	task.Done()
	if b.Running() {
		t.Error("still running after the work was done")
	}
	time.Sleep(2 * limit)
	if got := out.String(); strings.Contains(got, "giving up a busy indication") {
		t.Errorf("work that finished was given up on:\n%s", got)
	}
}

// Work that goes quiet is still given up on, a limit after its last word, and that is still a warning.
func TestBusyWorkThatGoesQuietIsGivenUpOn(t *testing.T) {
	const limit = 100 * time.Millisecond
	out := shortLimit(t, limit)
	b := busyFixture()

	task := b.Start(WorkUpdate)
	time.Sleep(limit / 2)
	task.Still()
	deadline := time.Now().Add(20 * limit)
	for b.Running() && time.Now().Before(deadline) {
		time.Sleep(limit / 10)
	}
	if b.Running() {
		t.Fatal("work that went quiet still holds the ring")
	}
	if got := out.String(); !strings.Contains(got, `level=WARN msg="giving up a busy indication nothing finished" work=update`) {
		t.Errorf("log:\n%s", got)
	}
	// Over, a late word does not bring it back.
	task.Still()
	if b.Running() {
		t.Error("a word from work that was given up on took the ring again")
	}
}

func TestBusyStillOnNothing(t *testing.T) {
	var task *Task
	task.Still()
}

// A word that the work is going, as the limit runs out, wins over the limit that was already waiting to
// give up on it.
func TestBusyStillAsTheLimitRunsOutKeepsTheRing(t *testing.T) {
	const limit = 100 * time.Millisecond
	out := shortLimit(t, limit)
	b := busyFixture()
	task := b.Start(WorkUpdate)
	b.mu.Lock()
	time.Sleep(2 * limit) // the timer has fired, and waits for the lock
	task.until = time.Now().Add(limit)
	task.timer.Reset(limit) // what Still does under the lock
	b.mu.Unlock()
	time.Sleep(limit / 2)
	if !b.Running() {
		t.Fatalf("given up on with the work still reporting:\n%s", out)
	}
	deadline := time.Now().Add(20 * limit)
	for b.Running() && time.Now().Before(deadline) {
		time.Sleep(limit / 10)
	}
	if b.Running() {
		t.Error("work that then went quiet still holds the ring")
	}
}
