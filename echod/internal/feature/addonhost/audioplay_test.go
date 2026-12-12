package addonhost

import (
	"bytes"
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
		runPanelAudio(context.Background(), "player", r, func() bool { return false }, 0)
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

// Quiet hours silence a panel's audio, but not an audio.play add-on's: that is music, which the night
// volume holds instead.
func TestAudioPlayIsNotSilencedInQuietHours(t *testing.T) {
	oldAttach, oldDetach, oldQuiet := attachPanelAudio, detachPanelAudio, panelQuiet
	t.Cleanup(func() { attachPanelAudio, detachPanelAudio, panelQuiet = oldAttach, oldDetach, oldQuiet })
	var got *panelAudio
	attachPanelAudio = func(pa *panelAudio) { got = pa }
	detachPanelAudio = func(*panelAudio) {}
	panelQuiet = func() bool { return true }

	h := newHost(t.TempDir(), func() string { return t.TempDir() }, func(uint32) bool { return true }, &device{})
	h.srv.Audio(context.Background(), "player", bytes.NewReader(make([]byte, 4*960)))
	if got == nil {
		t.Fatal("the audio did not take the speaker")
	}
	if got.quiet != nil && got.quiet() {
		t.Fatal("silenced in quiet hours")
	}
}

// waitFor fails the test when ok does not come true in time.
func waitFor(t *testing.T, ok func() bool, what string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

// Against the device's own speaker and its arbiter, as on a device: a call takes the speaker and
// gives it back, a ring ducks the stream, a newer source takes over, and a stream that sends
// nothing gives the speaker up until its next audio.
func TestAudioPlayOnTheRealArbiter(t *testing.T) {
	bg := speaker.Sound().Backgrounds()
	below := &other{}
	bg.Took(below)
	t.Cleanup(func() { bg.Gave(below) })

	r, w := io.Pipe()
	ended := make(chan struct{})
	go func() {
		runPanelAudio(context.Background(), "player", r, nil, 300*time.Millisecond)
		close(ended)
	}()

	// feed sends audio every 20 ms, as a player does, until the returned func is called.
	feed := func() func() {
		stop, stopped := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(stopped)
			for {
				select {
				case <-stop:
					return
				case <-time.After(20 * time.Millisecond):
					w.Write(make([]byte, 4*960))
				}
			}
		}()
		return func() { close(stop); <-stopped }
	}
	addon := func() *panelAudio { pa, _ := bg.Playing().(*panelAudio); return pa }
	state := func(pa *panelAudio) (held bool, gain float32) {
		pa.mu.Lock()
		defer pa.mu.Unlock()
		return pa.held, pa.gainVal
	}

	quiet := feed()
	waitFor(t, func() bool { return addon() != nil && below.held() }, "the first audio did not take the speaker")
	pa := addon()

	// A call claims the speaker.
	hang := make(chan struct{})
	call := speaker.Sound().ClaimCall("test call", func(ctx context.Context, _ *speaker.Player) error {
		select {
		case <-hang:
		case <-ctx.Done():
		}
		return nil
	})
	waitFor(t, func() bool { held, _ := state(pa); return held }, "a call did not stand the stream down")
	close(hang)
	<-call.Done()
	waitFor(t, func() bool { held, _ := state(pa); return !held }, "the stream did not resume after the call")

	// An alarm or timer ringing does not take the speaker: it ducks what plays under it.
	bg.Duck("ring", true)
	if held, gain := state(pa); held || gain >= 1 {
		t.Fatalf("a ring: held=%v gain=%v, want ducked and playing", held, gain)
	}
	bg.Duck("ring", false)
	if _, gain := state(pa); gain != 1 {
		t.Fatalf("gain %v after the ring", gain)
	}

	// A newer source takes over, and the stream comes back when it ends.
	newer := &other{}
	bg.Took(newer)
	if held, _ := state(pa); !held {
		t.Fatal("a newer source did not stand the stream down")
	}
	bg.Gave(newer)
	if held, _ := state(pa); held || addon() != pa {
		t.Fatal("the stream did not resume after the newer source")
	}

	// Paused with the socket open: what was below carries on, until there is audio again.
	quiet()
	waitFor(t, func() bool { return !below.held() }, "a silent stream kept the speaker")
	if bg.Playing() != speaker.Producer(below) {
		t.Fatal("what was below is not playing")
	}
	quiet = feed()
	waitFor(t, func() bool { return addon() == pa && below.held() }, "new audio did not take the speaker again")
	if held, _ := state(pa); held {
		t.Fatal("still held after taking the speaker again")
	}

	quiet()
	w.Close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived the disconnect")
	}
	if below.held() {
		t.Fatal("what was below did not carry on after the disconnect")
	}
}
