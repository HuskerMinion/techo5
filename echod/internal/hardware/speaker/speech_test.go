package speaker

import (
	"bytes"
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// An answer and a track sound together: the track's lane is summed with the queue as it goes out, so
// what reaches the speaker is the same as the two added up.
func TestTheTrackLaneIsHeardUnderTheQueue(t *testing.T) {
	together := &Player{}
	together.volume.Store(math.Float32bits(1))
	together.pending = make([]int16, period*Channels)
	together.bed = make([]int16, period*Channels)
	for i := range together.pending {
		together.pending[i], together.bed[i] = 1000, 300
	}

	summed := &Player{}
	summed.volume.Store(math.Float32bits(1))
	summed.pending = make([]int16, period*Channels)
	for i := range summed.pending {
		summed.pending[i] = 1300
	}

	a, b := make([]byte, period*Channels*2), make([]byte, period*Channels*2)
	together.fill(a)
	summed.fill(b)
	if !bytes.Equal(a, b) {
		t.Fatal("the track and the answer did not go out summed")
	}
	if together.Queued() != 0 || together.Bed().Queued() != 0 {
		t.Error("a period of each lane was not taken")
	}
}

// Stopping an answer empties the answer's queue, not the track's: the track is left alone.
func TestSilencingAnAnswerLeavesTheTrackQueued(t *testing.T) {
	d := driver()
	d.p.pending = make([]int16, 100)
	d.p.bed = make([]int16, 100)
	d.Silence()
	if d.p.Bed().Queued() == 0 {
		t.Fatal("silencing the answer threw the track away")
	}
	if d.p.Queued() != 0 {
		t.Error("the answer was still queued after silencing it")
	}
}

// With music set to duck, an answer plays over the track, which stays ducked for as long as it
// lasts; any other sound still has the speaker to itself. With music set to pause, an answer is
// like any other sound.
func TestAnAnswerPlaysOverTheTrackUnlessMusicPauses(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))

	d := driver()
	a := d.Backgrounds()
	track := &producer{}
	a.Took(track)

	var duckedDuring int
	waitFor(t, d.ClaimSpeech("reply", func(context.Context, *Player) error {
		a.mu.Lock()
		duckedDuring = a.duck
		a.mu.Unlock()
		return nil
	}))
	if track.suspends != 0 {
		t.Fatal("an answer stood the track down with music set to duck")
	}
	if duckedDuring >= 0 {
		t.Error("the track was not ducked under the answer")
	}
	if a.duck < 0 {
		t.Error("the track stayed ducked after the answer")
	}

	waitFor(t, d.Claim("other", func(context.Context, *Player) error { return nil }))
	if track.suspends != 1 || track.resumes != 1 {
		t.Errorf("another sound did not stand the track down and back up: %d suspends, %d resumes",
			track.suspends, track.resumes)
	}

	if err := config.Set().Media().OnTurn(config.OnTurnPause); err != nil {
		t.Fatal(err)
	}
	waitFor(t, d.ClaimSpeech("reply", func(context.Context, *Player) error { return nil }))
	if track.suspends != 2 || track.resumes != 2 {
		t.Errorf("an answer with music set to pause did not stand the track down: %d suspends, %d resumes",
			track.suspends, track.resumes)
	}
}

// Where the tuning says so, words and rings play with the listener's control flat, and Clearer
// speech still cuts under words; elsewhere the control stays as set.
func TestWordsAndRingsPlayTheToneFlat(t *testing.T) {
	set := asp.Tone{Bass: 4, Treble: 3}
	for _, c := range []struct {
		name                          string
		flat, words, ringing, clearer bool
		want                          asp.Tone
	}{
		{"music", true, false, false, true, set},
		{"words", true, true, false, false, asp.Tone{}},
		{"words, clearer", true, true, false, true, asp.Tone{Speech: asp.SpeechCut}},
		{"a ring", true, false, true, true, asp.Tone{}},
		{"words where the tuning keeps the tone", false, true, false, true,
			asp.Tone{Bass: 4, Treble: 3, Speech: asp.SpeechCut}},
	} {
		if got := toneFor(set, c.flat, c.words, c.ringing, c.clearer); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// A speech claim's errand returns only after the last chunk is queued, so once the queue runs dry
// there are no more chunks to wait out: the claim ends after HardwareTail rather than waiting dry
// (400 ms) on top of it, which delayed follow-up turns by nearly half a second (#960). Non-speech
// claims still keep dry.
func TestClaimSpeechEndsRightAfterHardwareTail(t *testing.T) {
	p := heldPlayer()
	d := NewDriver(p)

	drained := make(chan time.Time, 1)
	speech := d.ClaimSpeech("reply", func(_ context.Context, pl *Player) error {
		pl.PlayVoiceAt(make([]int16, Rate/25), Rate) // 40 ms of speech
		go func() {
			buf := make([]byte, period*Channels*2)
			for pl.Queued() > 0 {
				time.Sleep(10 * time.Millisecond)
				pl.fill(buf)
			}
			drained <- time.Now()
		}()
		return nil
	})

	drainedAt := <-drained
	waitFor(t, speech)
	afterDrain := time.Since(drainedAt)
	if afterDrain < HardwareTail-10*time.Millisecond {
		t.Fatalf("ClaimSpeech finished %v after queue drained, before HardwareTail (%v)", afterDrain, HardwareTail)
	}
	if maxWant := HardwareTail + 150*time.Millisecond; afterDrain > maxWant {
		t.Fatalf("ClaimSpeech finished %v after queue drained, want under %v (still waiting dry=%v?)",
			afterDrain, maxWant, dry)
	}
	if q := speech.Quiet(); q.IsZero() || q.Sub(drainedAt) > 100*time.Millisecond {
		t.Errorf("ClaimSpeech Quiet = %v (drainedAt + %v), want near drain time", q, q.Sub(drainedAt))
	}

	// Non-speech claims keep the full dry + HardwareTail wait.
	start := time.Now()
	plain := d.Claim("other", func(context.Context, *Player) error { return nil })
	waitFor(t, plain)
	if took := time.Since(start); took < dry+HardwareTail-20*time.Millisecond {
		t.Errorf("plain Claim finished in %v, want at least dry+HardwareTail (%v)", took, dry+HardwareTail)
	}
}
