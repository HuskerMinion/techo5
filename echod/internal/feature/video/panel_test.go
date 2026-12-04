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
	reconnectGrace = 50 * time.Millisecond
	defer func() { reconnectGrace = old }()
	f := build()
	f.appState(4, Playing)
	f.reconnected()
	if f.cur == nil {
		t.Fatal("the state dropped before the grace had run")
	}
	time.Sleep(300 * time.Millisecond)
	if f.cur != nil {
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
	f.appSays([]string{"state", "4", "playing"}) // the resync, as the app sends it
	time.Sleep(300 * time.Millisecond)
	if f.cur == nil {
		t.Error("a live app's video was dropped after its own resync")
	}
}
