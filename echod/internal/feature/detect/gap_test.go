package detect

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// Frames lost to the loop leave a hole in the models' history: a word that crosses its threshold in the
// audio just after it is held back until gapSettle of unbroken audio has passed, and one with no frames
// lost fires as ever (techo5-dot#72). The stop word is never held.
func TestSettleAfterLostFrames(t *testing.T) {
	made := fakes(t)
	e := New(StopSlot+1, nil)
	fired := make(chan int, 4)
	e.OnDetect = func(slot int) { fired <- slot }
	saved := framesLost
	t.Cleanup(func() { framesLost = saved })
	var lost uint64
	framesLost = func(*mic.Source) uint64 { return lost }

	if err := e.Use(0, model("hey_jarvis", wake.KindMicroWakeWord)); err != nil {
		t.Fatal(err)
	}
	if err := e.Use(StopSlot, model("stop", wake.KindMicroWakeWord)); err != nil {
		t.Fatal(err)
	}
	f := made[wake.KindMicroWakeWord]
	want := func(what string, slots ...int) {
		t.Helper()
		got := map[int]bool{}
		deadline := time.After(300 * time.Millisecond)
		for done := false; !done; {
			select {
			case s := <-fired:
				got[s] = true
			case <-deadline:
				done = true
			}
		}
		for _, s := range slots {
			if !got[s] {
				t.Errorf("%s: slot %d did not fire", what, s+1)
			}
			delete(got, s)
		}
		for s := range got {
			t.Errorf("%s: slot %d fired", what, s+1)
		}
	}
	quiet := func() {
		f.loaded["hey_jarvis"], f.loaded["stop"] = 0.01, 0.01
		e.score([]int16{0}, nil)
	}

	// Lost frames, then the word at 0.99: held back. The stop word is not.
	quiet()
	lost = 12
	f.loaded["hey_jarvis"], f.loaded["stop"] = 0.99, 0.99
	e.score([]int16{0}, nil)
	want("just after a gap", StopSlot)

	// Past gapSettle with no more frames lost, the word fires again.
	quiet()
	e.mu.Lock()
	e.slots[0].quiet = time.Now().Add(-time.Millisecond)
	e.mu.Unlock()
	f.loaded["hey_jarvis"] = 0.99
	e.score([]int16{0}, nil)
	want("after the settle", 0)
}
