package detect

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// After a wake fires, Refractory alone runs out a beat before a reply's own acoustic tail has, and the
// word judged at the quiet room's threshold then can mistake that tail for a second utterance
// (techo5-dot, wake clips ~1.0-1.1s apart on every wake word in use, score always weaker the second
// time). echoGuard holds a wake slot settled for as long as the speaker is still going, however long a
// reply turns out to be, rather than guessing one extra fixed delay — and lets go the moment the
// canceller reports the speaker has stopped, so a real second utterance right then still wakes.
func TestEchoGuardHoldsPastRefractoryWhileTheSpeakerPlays(t *testing.T) {
	fakes(t)
	source := mic.New()
	e := New(2, source)
	e.Threshold = func(int) float64 { return 0.9 }
	if err := e.Use(0, model("hey_jarvis", wake.KindMicroWakeWord)); err != nil {
		t.Fatalf("Use(0): %v", err)
	}
	s := &e.slots[0]

	detected := make(chan struct{}, 4)
	e.OnDetect = func(int) { detected <- struct{}{} }

	at := time.Now()

	// The word is said and fires.
	e.judge(0, s, 0.95, at, source)
	select {
	case <-detected:
	case <-time.After(time.Second):
		t.Fatal("the first wake never fired")
	}

	// The reply starts somewhere in the hold, as a real one does, and is still going once the hold ends.
	source.SetCancelingForTest(true)
	e.judge(0, s, 0.2, at.Add(Hold+time.Millisecond), source)

	// Refractory alone would have cleared by here (it is 800 ms, set when the hold ended above), and a
	// loud score now is what the reply's own acoustic tail, not the electrical loopback the canceller
	// already accounts for, looks like at the quiet room's threshold. The speaker is still going, so this
	// must not wake.
	tail := at.Add(Hold + time.Millisecond).Add(Refractory + 50*time.Millisecond)
	e.judge(0, s, 0.97, tail, source)
	select {
	case <-detected:
		t.Fatal("a loud score while the speaker was still going fired a second wake")
	case <-time.After(50 * time.Millisecond):
	}

	// The canceller reports the speaker has actually stopped. The same loud score now is a real second
	// utterance, said the moment the reply ended, and must still wake.
	source.SetCancelingForTest(false)
	after := tail.Add(10 * time.Millisecond)
	e.judge(0, s, 0.97, after, source)
	select {
	case <-detected:
	case <-time.After(time.Second):
		t.Fatal("a genuine second utterance right as the speaker stopped did not wake")
	}
}

// With nothing played back — no reply, no tone, the turn routed silently — echoGuard has nothing to
// hold on to: Canceling is false throughout, so a second utterance wakes exactly as it always has, the
// moment Refractory clears.
func TestEchoGuardDoesNothingWithoutPlayback(t *testing.T) {
	fakes(t)
	source := mic.New()
	e := New(2, source)
	e.Threshold = func(int) float64 { return 0.9 }
	if err := e.Use(0, model("hey_jarvis", wake.KindMicroWakeWord)); err != nil {
		t.Fatalf("Use(0): %v", err)
	}
	s := &e.slots[0]

	detected := make(chan struct{}, 4)
	e.OnDetect = func(int) { detected <- struct{}{} }

	at := time.Now()
	e.judge(0, s, 0.95, at, source)
	select {
	case <-detected:
	case <-time.After(time.Second):
		t.Fatal("the first wake never fired")
	}

	e.judge(0, s, 0.2, at.Add(Hold+time.Millisecond), source)

	just := at.Add(Hold + time.Millisecond).Add(Refractory + 10*time.Millisecond)
	e.judge(0, s, 0.95, just, source)
	select {
	case <-detected:
	case <-time.After(time.Second):
		t.Fatal("a second utterance right after Refractory cleared should wake with no playback in the way")
	}
}
