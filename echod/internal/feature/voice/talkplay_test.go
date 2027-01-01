package voice

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

type talkVoiceRig struct {
	*talkVoice
	audibles chan struct{}
	overs    chan bool
}

// newTalkVoiceRig is a voice on a speaker that plays in real time.
func newTalkVoiceRig(t *testing.T) *talkVoiceRig {
	r := &talkVoiceRig{audibles: make(chan struct{}, 8), overs: make(chan bool, 8)}
	p := speaker.NewBuffered(0)
	t.Cleanup(func() { _ = p.Close() })
	r.talkVoice = &talkVoice{
		sound: speaker.NewDriver(p), p: p,
		audible: func() { r.audibles <- struct{}{} },
		over:    func(cut bool) { r.overs <- cut },
	}
	return r
}

func (r *talkVoiceRig) say(t *testing.T, d time.Duration, last bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.Play(ctx, make([]int16, int(d*24000/time.Second)), 24000, last); err != nil {
		t.Fatal(err)
	}
}

func TestTalkVoiceHoldsBackAndFlushes(t *testing.T) {
	r := newTalkVoiceRig(t)
	defer r.stop()
	began := time.Now()
	for range 12 {
		r.say(t, 100*time.Millisecond, false)
	}
	const given = 1200 * time.Millisecond
	if took := time.Since(began); took < given-talkAhead-150*time.Millisecond {
		t.Errorf("%v of voice was taken in %v", given, took)
	}
	if heard, left := r.Status(); heard <= 0 || heard+left != given {
		t.Errorf("status %v heard, %v left, of %v", heard, left, given)
	}
	most := time.Since(began)
	heard, dropped := r.Flush()
	if heard <= 0 || heard > most || heard+dropped != given || dropped > talkAhead+100*time.Millisecond {
		t.Errorf("flushed %v heard, %v dropped, of %v in %v", heard, dropped, given, most)
	}
	if n := r.p.Queued(); n != 0 {
		t.Errorf("%d frames still queued after a flush", n)
	}

	// The next answer is counted from its own start.
	r.say(t, 100*time.Millisecond, false)
	if heard, left := r.Status(); heard != 0 || left != 100*time.Millisecond {
		t.Errorf("the next answer: %v heard, %v left", heard, left)
	}
	if heard, dropped := r.Flush(); heard != 0 || dropped != 100*time.Millisecond {
		t.Errorf("the next answer flushed: %v heard, %v dropped", heard, dropped)
	}
	select {
	case cut := <-r.overs:
		t.Errorf("a flushed answer was told as over, cut %v", cut)
	case <-time.After(50 * time.Millisecond):
	}

	// A Play that waits comes back when its piece is not wanted any more.
	for range 6 {
		r.say(t, 100*time.Millisecond, false)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := r.Play(ctx, make([]int16, 24000), 24000, false); err == nil {
		err = r.Play(ctx, make([]int16, 24000), 24000, false)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a piece past the limit: %v", err)
		}
	}
}

// The quiet taken off an answer's start is given and never played: it is not counted as still to come, which
// would hold the add-on back that much early for the rest of the answer.
func TestTalkVoiceCountsTheQuietStartItDrops(t *testing.T) {
	r := newTalkVoiceRig(t)
	defer r.stop()
	voice := make([]int16, 24000/2) // half a second, the first 220 ms of it quiet
	for i := 24000 * 220 / 1000; i < len(voice); i++ {
		voice[i] = int16(3000 + i%7)
	}
	if err := r.Play(context.Background(), voice, 24000, false); err != nil {
		t.Fatal(err)
	}
	const given = 500 * time.Millisecond
	var heard, left time.Duration
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if heard, left = r.Status(); heard+left != given {
			t.Fatalf("status %v heard, %v left, of %v", heard, left, given)
		}
		if left < r.p.Latency()+50*time.Millisecond { // the latency is counted as to come to the end
			return
		}
	}
	t.Errorf("all of it was played, and %v is counted as still to come", left)
}

func TestTalkVoiceAnswersFollowOneAnother(t *testing.T) {
	r := newTalkVoiceRig(t)
	defer r.stop()
	r.say(t, 40*time.Millisecond, true)  // shorter than the cushion, and still said
	r.say(t, 40*time.Millisecond, false) // waits for the first to be heard rather than cutting it off
	select {
	case cut := <-r.overs:
		if cut {
			t.Error("the second answer cut the first off")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the first answer was not told as over")
	}
}

func TestTalkVoiceLosesTheSpeaker(t *testing.T) {
	r := newTalkVoiceRig(t)
	r.say(t, 100*time.Millisecond, false)
	other := r.sound.Claim("alarm", func(ctx context.Context, _ *speaker.Player) error { <-ctx.Done(); return nil })
	defer r.sound.End(other)
	select {
	case cut := <-r.overs:
		if !cut {
			t.Error("a sound that was cut off was told as heard")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("not told that the speaker was taken")
	}
	if err := r.Play(context.Background(), make([]int16, 240), 24000, false); !errors.Is(err, errTalkCut) {
		t.Errorf("played on after another sound: %v", err)
	}
	r.stop()
	if r.sound.Holder() != "alarm" {
		t.Errorf("the speaker is %q's, want the alarm's", r.sound.Holder())
	}
	if err := r.Play(context.Background(), make([]int16, 240), 24000, false); !errors.Is(err, errTalkCut) {
		t.Errorf("played after the stop: %v", err)
	}
}
