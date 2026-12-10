package addonhost

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// other is what was playing before the add-on's audio: it counts how often it was stood down and
// let go on again.
type other struct{ suspends, resumes atomic.Int32 }

func (o *other) Suspend()   { o.suspends.Add(1) }
func (o *other) Resume()    { o.resumes.Add(1) }
func (o *other) Duck(int)   {}
func (o *other) Requeue()   {}
func (o *other) held() bool { return o.suspends.Load() > o.resumes.Load() }

// An audio.play add-on takes the speaker when its first audio arrives, whatever was playing waits,
// and when it disconnects what was playing carries on.
func TestAudioPlayTakesAndGivesTheSpeaker(t *testing.T) {
	arb := &speaker.Arbiter{}
	oldAttach, oldDetach := attachPanelAudio, detachPanelAudio
	t.Cleanup(func() { attachPanelAudio, detachPanelAudio = oldAttach, oldDetach })
	attachPanelAudio = func(pa *panelAudio) { arb.Took(pa) }
	detachPanelAudio = func(pa *panelAudio) { arb.Gave(pa) }

	below := &other{}
	arb.Took(below)
	r, w := io.Pipe()
	ended := make(chan struct{})
	go func() {
		runPanelAudio(context.Background(), "player", r, func() bool { return false })
		close(ended)
	}()

	// Connected and quiet: nothing is taken.
	time.Sleep(100 * time.Millisecond)
	if arb.Playing() != speaker.Producer(below) || below.held() {
		t.Fatal("the speaker was taken before any audio")
	}

	w.Write(make([]byte, 4*960))
	deadline := time.Now().Add(5 * time.Second)
	for !below.held() {
		if time.Now().After(deadline) {
			t.Fatal("the first audio did not take the speaker")
		}
		time.Sleep(10 * time.Millisecond)
	}

	w.Close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived the disconnect")
	}
	if below.held() || arb.Playing() != speaker.Producer(below) {
		t.Fatal("what was playing did not carry on after the disconnect")
	}
}
