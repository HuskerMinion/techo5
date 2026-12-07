//go:build panel

package video

import (
	"testing"
	"time"
)

// The app is showing a video echod knows nothing about (echod restarted): adopting it must not
// let the next play hand out the same id, or the old video's lines would land on the new one.
func TestAdoptedVideoDoesNotStealTheNextID(t *testing.T) {
	f := build()
	f.appState(7, Playing)
	if f.cur == nil || f.cur.ID != 7 {
		t.Fatalf("the video was not adopted: %+v", f.cur)
	}
	f.mu.Lock()
	seq := f.seq
	f.mu.Unlock()
	if seq < 7 {
		t.Errorf("seq stayed at %d behind an adopted id of 7", seq)
	}
}

// An error about a video that is no longer up is the app being slow, not the video up failing:
// it must not fill the error sensor, which Video Assistant reads as the current video's death.
func TestErrorAboutAVideoGoneIsIgnored(t *testing.T) {
	f := build()
	f.appState(3, Playing)
	f.appState(3, Idle)
	f.appError(3, "too late")
	if st := f.State(); st.Err != "" {
		t.Errorf("a stale error filled the sensor: %q", st.Err)
	}
}

// The sensor loop reads a video as playing and then clears the error: an error that came in between is
// that video's, and is not blanked by a clear read before it.
func TestAnErrorAfterTheStateWasReadStays(t *testing.T) {
	f := build()
	f.appState(4, Playing)
	st := f.State()
	f.appError(4, "the stream died")
	f.clearErr(st.ID)
	if got := f.lastErr.Get(); got != "the stream died" {
		t.Errorf("error sensor %q, want the video's failure", got)
	}
	f.appState(5, Playing)
	f.clearErr(5)
	if got := f.lastErr.Get(); got != "" {
		t.Errorf("error sensor %q once the next video plays, want empty", got)
	}
}

// appError and stalled release f.mu before calling setErr: if a newer video starts playing and
// clearErr runs in that gap, the older video's late setErr must not overwrite the sensor.
func TestStaleSetErrDoesNotOverwriteANewerVideo(t *testing.T) {
	f := build()
	f.appState(4, Playing)
	f.appError(4, "old failure")
	f.appState(5, Playing)
	f.clearErr(5)
	// Video 4's setErr lands after video 5 is already playing and cleared the sensor.
	f.setErr(4, "old failure")
	if got := f.lastErr.Get(); got != "" {
		t.Errorf("stale setErr overwrote a playing video's sensor with %q", got)
	}
	// If video 5 then fails on its own, a late setErr from video 4 must not replace video 5's error.
	f.appError(5, "new failure")
	f.setErr(4, "old failure")
	if got := f.lastErr.Get(); got != "new failure" {
		t.Errorf("stale setErr replaced newer failure with %q, want %q", got, "new failure")
	}
}

// ParseFloat takes "NaN", "Inf" and "-3" for numbers; a player is not owed the courtesy, and a
// negative duration would make every seek unseekable in a strange way.
func TestPosThatIsNotANumberIsIgnored(t *testing.T) {
	f := build()
	f.appState(5, Playing)
	f.appPos(5, "NaN", "Inf")
	f.appPos(5, "-3", "-1")
	if st := f.State(); st.Pos != 0 || st.Dur != 0 {
		t.Errorf("a nonsense pos moved the video: pos=%v dur=%v", st.Pos, st.Dur)
	}
	f.appPos(5, "12", "300")
	if st := f.State(); st.Pos != 12*time.Second || st.Dur != 300*time.Second {
		t.Errorf("a good pos was ignored: pos=%v dur=%v", st.Pos, st.Dur)
	}
}

// A controller stopping its own video does not stop the next one somebody else started.
func TestStopIDLeavesANewerVideoAlone(t *testing.T) {
	f := build()
	f.appState(9, Playing)
	f.StopID(8)
	if f.cur == nil || f.cur.ID != 9 {
		t.Error("stopping somebody else's video stopped this one")
	}
	f.StopID(9)
	if f.cur != nil {
		t.Error("its own video was not stopped")
	}
}

// The control line reconnecting with a video up, and no word from the app about it: the app came
// back with an empty screen — the video died with the app that was showing it, and the state has
// to say so rather than keep saying playing.
func TestReconnectWithNothingToResyncDropsTheState(t *testing.T) {
	old := reconnectGrace
	reconnectGrace = 100 * time.Millisecond
	defer func() { reconnectGrace = old }()
	f := build()
	f.appState(4, Playing)
	f.reconnected()
	if st := f.State(); !st.Active() {
		t.Fatal("the state dropped before the grace had run")
	}
	if !waitUntil(func() bool { return !f.State().Active() }) {
		t.Error("the state outlived the app that was showing it")
	}
}

// A live app resyncs the moment the line is back: its word calls the drop off, and the video up
// stays up through a reconnect that meant nothing.
func TestReconnectResyncCallsOffTheDrop(t *testing.T) {
	old := reconnectGrace
	reconnectGrace = 50 * time.Millisecond
	defer func() { reconnectGrace = old }()
	f := build()
	f.appState(4, Playing)
	f.reconnected()
	f.appSays([]string{"state", "4", "playing"})    // the resync, as the app sends it
	deadline := time.Now().Add(10 * reconnectGrace) // well past the grace, which must not fire
	for time.Now().Before(deadline) {
		if st := f.State(); !st.Active() {
			t.Fatal("a live app's video was dropped after its own resync")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitUntil gives a condition its time without guessing how long it takes: two seconds is a
// polite ceiling for a timer the test just armed at a fraction of that.
func waitUntil(ok func() bool) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// A late word from the app about a video this daemon has already stopped does not bring it back.
func TestALateStateAfterStopIsNotAdopted(t *testing.T) {
	f := build()
	f.mu.Lock()
	f.seq = 5
	f.cur = &State{ID: 5, Phase: Playing}
	f.mu.Unlock()
	f.StopID(5)
	f.appState(5, Playing)
	if st := f.State(); st.Active() {
		t.Fatalf("video 5 came back after it was stopped: %+v", st)
	}
	// One this daemon never handed out (it restarted, the app kept showing) is still adopted.
	f.appState(9, Playing)
	if st := f.State(); !st.Active() || st.ID != 9 {
		t.Fatalf("the app's video 9 was not adopted: %+v", st)
	}
}
