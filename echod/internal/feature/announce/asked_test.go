package announce

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
)

// Whether the device is speaking, has just spoken, or has not, is what decides between a recording
// that follows a question and one that needs the tone (#970).
func TestWhetherTheDeviceJustSpoke(t *testing.T) {
	at := time.Unix(1000, 0)
	for _, c := range []struct {
		name             string
		quiet            time.Time
		speaking, lately bool
	}{
		{"never spoke", time.Time{}, false, false},
		{"still playing", at, true, true},
		{"still playing, asked a moment later", at.Add(time.Millisecond), true, true},
		{"ended, the room not yet clear of it", at.Add(200 * time.Millisecond), true, true},
		{"ended half a second ago", at.Add(-500 * time.Millisecond), false, true},
		{"ended three seconds ago", at.Add(-justSpoke), false, true},
		{"ended five seconds ago", at.Add(-5 * time.Second), false, false},
	} {
		speaking, lately := spoke(c.quiet, at)
		if speaking != c.speaking || lately != c.lately {
			t.Errorf("%s: speaking %v, lately %v; want %v, %v", c.name, speaking, lately, c.speaking, c.lately)
		}
	}
}

// The recording starts where the room was clear of the device's own speech: never before it, never
// further back than mostBefore, and never before what the microphone still holds.
func TestWhereARecordingAfterAQuestionStarts(t *testing.T) {
	now := time.Unix(1000, 0)
	const total = 60 * mic.Rate // a minute since the daemon started
	full := uint64(samplesIn(mic.Held))

	for _, c := range []struct {
		name  string
		ago   time.Duration // how long ago the room was clear of the speech
		total uint64
		held  uint64
		back  time.Duration // how far before now the recording starts
	}{
		{"the room has only just cleared", 0, total, full, 0},
		{"cleared half a second ago", 500 * time.Millisecond, total, full, 500 * time.Millisecond},
		{"cleared two seconds ago", 2 * time.Second, total, full, mostBefore},
		{"cleared three seconds ago", 3 * time.Second, total, full, mostBefore},
		{"not clear yet", -100 * time.Millisecond, total, full, 0},
		{"the history holds less than that", time.Second, total, uint64(samplesIn(300 * time.Millisecond)), 300 * time.Millisecond},
		{"the daemon has only just started", time.Second, uint64(samplesIn(200 * time.Millisecond)), uint64(samplesIn(200 * time.Millisecond)), 200 * time.Millisecond},
		{"nothing captured yet", time.Second, 0, 0, 0},
	} {
		got := startPoint(now.Add(-c.ago), now, c.total, c.held)
		if want := c.total - uint64(samplesIn(c.back)); got != want {
			t.Errorf("%s: starts at %d, want %d (%v back)", c.name, got, want, c.back)
		}
		if reach := time.Duration(c.total-got) * time.Second / mic.Rate; reach > max(c.ago, 0) {
			t.Errorf("%s: reaches %v back, into speech that ended %v ago", c.name, reach, c.ago)
		}
	}
}

// With no prompt there is nothing to keep out of the front of the clip: the first frame is kept, and
// the end of speech is looked for from the first loud frame. With the prompt, both wait for it.
func TestNoPromptKeepsTheFirstFrame(t *testing.T) {
	loudFrame := make([]int16, mic.FrameSamples)
	for i := range loudFrame {
		loudFrame[i] = 6000
	}

	asked := ending{asked: true}
	if asked.take(loudFrame) {
		t.Fatal("one frame ended the recording")
	}
	if len(asked.said) != len(loudFrame) {
		t.Errorf("kept %d samples of the first frame, want %d", len(asked.said), len(loudFrame))
	}
	if asked.ep == nil || asked.from != 0 {
		t.Errorf("the end of speech is not looked for from the first loud frame (from %d)", asked.from)
	}

	var prompted ending
	prompted.take(loudFrame)
	if len(prompted.said) != 0 || prompted.ep != nil {
		t.Errorf("the prompt's lead-in was kept: %d samples, end of speech looked for: %v",
			len(prompted.said), prompted.ep != nil)
	}
}

// heardBy is what a recording did with the speaker and the microphone, with fakes in place of both.
type heardBy struct {
	prompts, confirms atomic.Int32
	live, history     atomic.Int32
	from              atomic.Uint64
}

// total is where the fake microphone's history has got to.
const total = 30 * mic.Rate

// fakes stands in for the speaker, the microphone and the device's own speech. The microphone hears
// nothing and closes at once, so every recording ends with nothing said and nothing sent.
func fakes(t *testing.T, quiet func() time.Time) *heardBy {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Home().HouseWord("bluebird"); err != nil {
		t.Fatal(err)
	}

	oldPrompt, oldConfirm, oldListen, oldFrom, oldTotal, oldQuiet :=
		chimePrompt, chimeConfirm, micListen, micListenFrom, micTotal, quietSince
	t.Cleanup(func() {
		chimePrompt, chimeConfirm, micListen, micListenFrom, micTotal, quietSince =
			oldPrompt, oldConfirm, oldListen, oldFrom, oldTotal, oldQuiet
	})

	h := &heardBy{}
	closed := make(chan []int16)
	close(closed)
	chimePrompt = func() { h.prompts.Add(1) }
	chimeConfirm = func() { h.confirms.Add(1) }
	micListen = func() (<-chan []int16, func()) {
		h.live.Add(1)
		return closed, func() {}
	}
	micListenFrom = func(from uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
		h.history.Add(1)
		h.from.Store(from)
		return closed, nil, from, total, func() {}
	}
	micTotal = func() uint64 { return total }
	SetQuietSince(quiet)
	return h
}

// The button on the screen plays the prompt whatever the device has just said: nobody asked a
// question there, and the tone is the only thing that says when to start.
func TestTheScreenButtonPlaysThePrompt(t *testing.T) {
	ended := time.Now().Add(-500 * time.Millisecond)
	h := fakes(t, func() time.Time { return ended })

	(&Feature{}).Speak(context.Background(), FromScreen)

	if h.prompts.Load() != 1 || h.live.Load() != 1 || h.history.Load() != 0 {
		t.Errorf("prompts %d, live %d, from history %d; want the prompt and a live microphone",
			h.prompts.Load(), h.live.Load(), h.history.Load())
	}
	if h.confirms.Load() != 1 {
		t.Errorf("confirm notes = %d, want 1", h.confirms.Load())
	}
}

// The action called with nothing said before it, by an automation or a dashboard button, plays the
// prompt too: on a device that never spoke, and on one that spoke too long ago for it to be a question.
func TestTheActionCalledColdPlaysThePrompt(t *testing.T) {
	long := time.Now().Add(-5 * time.Second)
	for name, quiet := range map[string]func() time.Time{
		"never spoke":       func() time.Time { return time.Time{} },
		"spoke a while ago": func() time.Time { return long },
	} {
		h := fakes(t, quiet)
		(&Feature{}).Speak(context.Background(), FromAction)
		if h.prompts.Load() != 1 || h.live.Load() != 1 || h.history.Load() != 0 {
			t.Errorf("%s: prompts %d, live %d, from history %d; want the prompt and a live microphone",
				name, h.prompts.Load(), h.live.Load(), h.history.Load())
		}
	}
}

// The action called just after the device asked its question plays no prompt, and starts from what
// the microphone heard since the question ended (#970).
func TestTheActionAfterAQuestionPlaysNoPrompt(t *testing.T) {
	// In a bubble, whose clock moves only when everything in it waits: a busy machine changes no times here.
	synctest.Test(t, func(t *testing.T) {
		ended := time.Now().Add(-500 * time.Millisecond)
		h := fakes(t, func() time.Time { return ended })

		f := &Feature{}
		var changes atomic.Int32
		f.Changed.Listen(func(struct{}) { changes.Add(1) })
		f.Speak(context.Background(), FromAction)

		if h.prompts.Load() != 0 || h.live.Load() != 0 || h.history.Load() != 1 {
			t.Fatalf("prompts %d, live %d, from history %d; want no prompt and the microphone's history",
				h.prompts.Load(), h.live.Load(), h.history.Load())
		}
		// Half a second back, and however long the test took to get here.
		back := time.Duration(total-h.from.Load()) * time.Second / mic.Rate
		if most := time.Since(ended); back < 500*time.Millisecond || back > most {
			t.Errorf("started %v back, want 500 ms to %v", back, most)
		}
		if h.confirms.Load() != 1 {
			t.Errorf("confirm notes = %d, want 1", h.confirms.Load())
		}
		if changes.Load() != 2 {
			t.Errorf("Changed fired %d times, want 2 (recording, then not)", changes.Load())
		}
		if f.Recording() {
			t.Error("still recording after it ended")
		}
	})
}

// The action often comes while the question is still playing. The recording waits for it to end, and
// then starts from that end, not from when it was asked for.
func TestTheActionWaitsForTheQuestionToFinish(t *testing.T) {
	var stops time.Time
	h := fakes(t, func() time.Time {
		if now := time.Now(); now.Before(stops) {
			return now
		}
		return stops
	})

	f := &Feature{}
	stops = time.Now().Add(150 * time.Millisecond) // from here: on a busy machine the setup takes its time
	f.Speak(context.Background(), FromAction)
	opened := time.Now()

	if opened.Before(stops) {
		t.Errorf("recorded %v before the question had finished", stops.Sub(opened))
	}
	if h.prompts.Load() != 0 || h.history.Load() != 1 {
		t.Fatalf("prompts %d, from history %d; want no prompt and the microphone's history",
			h.prompts.Load(), h.history.Load())
	}
	// It starts no earlier than the question's end, give or take a sample's rounding.
	if back := time.Duration(total-h.from.Load()) * time.Second / mic.Rate; back > opened.Sub(stops)+time.Millisecond {
		t.Errorf("started %v back, %v after the question ended: into the question", back, opened.Sub(stops))
	}
}

// A device that never stops speaking is not asking a question: the recording gives up, as it does
// when one is already being made, and the microphone is never opened. And giving up leaves nothing
// behind: the action called cold much later, with nothing spoken since, plays the prompt.
func TestTheActionGivesUpOnADeviceThatKeepsSpeaking(t *testing.T) {
	var over atomic.Bool
	var ended time.Time
	h := fakes(t, func() time.Time {
		if over.Load() {
			return ended
		}
		return time.Now()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	f := &Feature{}
	var changes atomic.Int32
	f.Changed.Listen(func(struct{}) { changes.Add(1) })
	f.Speak(ctx, FromAction)

	if h.prompts.Load() != 0 || h.live.Load() != 0 || h.history.Load() != 0 || h.confirms.Load() != 0 {
		t.Errorf("prompts %d, live %d, from history %d, confirms %d; want nothing at all",
			h.prompts.Load(), h.live.Load(), h.history.Load(), h.confirms.Load())
	}
	if changes.Load() != 0 {
		t.Errorf("Changed fired %d times for a recording that never started", changes.Load())
	}

	// Hours later, by the device's own account of when it last spoke: a cold call, with the prompt,
	// and not turned away as already recording.
	ended = time.Now().Add(-3 * time.Hour)
	over.Store(true)
	f.Speak(context.Background(), FromAction)
	if h.prompts.Load() != 1 || h.live.Load() != 1 || h.history.Load() != 0 {
		t.Errorf("after giving up: prompts %d, live %d, from history %d; want the prompt and a live microphone",
			h.prompts.Load(), h.live.Load(), h.history.Load())
	}
}

// Speech that stops and starts again before the room has cleared (a chime ahead of the question, a
// reply and then an announcement) is still speech: the recording keeps waiting, and starts after
// the second end, not the first.
func TestTheActionWaitsThroughSpeechThatStartsAgain(t *testing.T) {
	const lag = 100 * time.Millisecond // the room's, after each end
	var first, again, second time.Time
	h := fakes(t, func() time.Time {
		switch now := time.Now(); {
		case now.Before(first):
			return now // speaking
		case now.Before(again):
			return first.Add(lag) // over, the room not clear yet
		case now.Before(second):
			return now // speaking again
		default:
			return second.Add(lag)
		}
	})

	f := &Feature{}
	t0 := time.Now()
	first, again, second = t0.Add(80*time.Millisecond), t0.Add(140*time.Millisecond), t0.Add(260*time.Millisecond)
	f.Speak(context.Background(), FromAction)
	opened := time.Now()

	if h.prompts.Load() != 0 || h.history.Load() != 1 {
		t.Fatalf("prompts %d, from history %d; want no prompt and the microphone's history",
			h.prompts.Load(), h.history.Load())
	}
	clear := second.Add(lag)
	if opened.Before(clear) {
		t.Errorf("recorded %v before the room was clear of the second speech", clear.Sub(opened))
	}
	// It starts no earlier than that, give or take a sample's rounding.
	back := time.Duration(total-h.from.Load()) * time.Second / mic.Rate
	if back > opened.Sub(clear)+time.Millisecond {
		t.Errorf("started %v back, %v after the second speech cleared: into the speech", back, opened.Sub(clear))
	}
}
