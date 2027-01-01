package voice

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The echo canceller stops learning only while a turn listens, and learns through the reply: frozen
// for the whole turn, a device that had played no music went into every reply with nothing learned and
// removed no echo from it (#901).
func TestTheCancellerLearnsThroughTheReply(t *testing.T) {
	var last []bool
	was := setAdapting
	setAdapting = func(on bool) { last = append(last, on) }
	t.Cleanup(func() { setAdapting = was })

	w := newWatcher(t, config.OnHA{})
	w.handle(event{kind: evStart, at: w.at})
	if w.phase != phaseListening || len(last) == 0 || last[len(last)-1] {
		t.Fatalf("listening: phase %s, adapting %v; want it off", w.phase, last)
	}
	w.handle(event{kind: evHeard, text: "explain an engine"})
	w.handle(event{kind: evReplyText, text: "An engine burns fuel."})
	if len(last) == 0 || !last[len(last)-1] {
		t.Fatalf("past listening (phase %s): adapting %v; want it on", w.phase, last)
	}
	w.handle(event{kind: evCancel})
	if !last[len(last)-1] {
		t.Fatalf("idle: adapting %v; want it on", last)
	}
}

// A wake sound is what a canceller new to the room learns from, so it is told when the sound is heard; where
// there is no sound it is told nothing.
func TestTheCancellerIsToldOfTheWakeSound(t *testing.T) {
	recordChimes(t)
	was := learnChime
	var from, to time.Time
	told := 0
	learnChime = func(a, b time.Time) { from, to = a, b; told++ }
	t.Cleanup(func() { learnChime = was })

	w := newWatcher(t, config.OnHA{})
	set := func(tone config.Tone) {
		t.Helper()
		if err := config.Set().Wake(0).Tone(tone); err != nil {
			t.Fatal(err)
		}
	}
	set(config.ToneChirp)
	before := time.Now()
	w.handle(event{kind: evStart, at: w.at})
	if told != 1 || from.Before(before) || to.Sub(from) < 100*time.Millisecond || to.Sub(from) > time.Second {
		t.Errorf("told %d times, %v to %v", told, from.Sub(before), to.Sub(before))
	}
	w.handle(event{kind: evCancel})
	set(config.ToneNone)
	w.handle(event{kind: evStart, at: w.at})
	if told != 1 {
		t.Errorf("told of a sound with none set (%d times)", told)
	}
}
