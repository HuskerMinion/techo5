package voice

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
)

// A wake Home Assistant's engine heard while streaming opens a turn on a run of its own, which gets as much
// of what was said before as Microphone pre-roll length says and then what follows, with nothing between.
// Until it is set the turn goes on in the run that heard the word, and sends nothing again.
func TestAStreamedWakeSendsThePrerollItIsSetTo(t *testing.T) {
	for _, ms := range []int{0, 600} {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		if err := config.Set().OnHA().Stream(true); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().PrerollLength(ms); err != nil {
			t.Fatal(err)
		}
		again := samplesIn(time.Duration(ms) * time.Millisecond)
		r.ring = append(filledSamples(3*mic.Rate, 100), filledSamples(again, 250)...)
		r.live = taggedFrames(2, 400)

		r.handle(event{kind: evWatch})
		r.handle(event{kind: evWakeStart})
		r.handle(event{kind: evWakeEnd})
		var starts []string
		if ms > 0 {
			if len(r.plainStarts) != 0 {
				t.Error("the turn did not wait for the run to close")
			}
			// However the stopped run ends, the turn waiting on it opens.
			r.handle(event{kind: evError, code: errNoText})
			r.handle(event{kind: evRunEnd})
			starts = []string{""} // Home Assistant would refuse the phrase its engine just heard
		}
		r.drain()

		if len(r.watches) != 1 || !slices.Equal(r.plainStarts, starts) || len(r.wakeStarts) != 0 {
			t.Fatalf("%d ms: watches=%d plainStarts=%q wakeStarts=%d, want %q",
				ms, len(r.watches), r.plainStarts, len(r.wakeStarts), starts)
		}
		want := append(pcm(filledSamples(again, 250)), pcm(filledSamples(2*mic.FrameSamples, 400))...)
		if !bytes.Equal(r.data2, want) {
			t.Errorf("%d ms: sent %d bytes, want %d", ms, len(r.data2), len(want))
		}
	}
}

// A wake the device heard itself sends the length that is set in place of the fixed 250 ms, more or less of
// it, from when it heard the word, but not where the word's end is known, nor with a wake sound while its
// switch is off, nor further into this device's own reply. A press has no word to reach back over.
func TestTheDevicesOwnWakeSendsThePrerollItIsSetTo(t *testing.T) {
	const ago = 150 * time.Millisecond
	for _, l := range []struct {
		name    string
		ms      int
		tone    config.Tone
		preroll bool
		ended   bool
		woke    bool
		late    time.Duration // how long ago the word was heard
		reply   bool          // a reply ended just now, with no echo canceller to take it out
		want    time.Duration
	}{
		{"not set", 0, config.ToneNone, false, false, true, 0, false, mic.History},
		{"longer", 400, config.ToneNone, false, false, true, 0, false, 400*time.Millisecond + roomBefore},
		{"shorter", 100, config.ToneNone, false, false, true, 0, false, 100*time.Millisecond + roomBefore},
		{"opened late", 400, config.ToneNone, false, false, true, 200 * time.Millisecond, false, 600*time.Millisecond + roomBefore},
		{"after a reply", 400, config.ToneNone, false, false, true, 0, true, mic.History + roomBefore},
		{"end known", 400, config.ToneNone, false, true, true, 0, false, ago + wordEndMargin},
		{"sound", 400, config.ToneHA, false, false, true, 0, false, 0},
		{"sound with the switch on", 400, config.ToneHA, true, false, true, 0, false, 400*time.Millisecond + roomBefore},
		{"a press", 400, config.ToneNone, false, false, false, 0, false, mic.History},
	} {
		t.Run(l.name, func(t *testing.T) {
			r := newWakeRig(t, "Home Assistant 2026.5.3")
			_ = config.Set().Wake(0).Tone(l.tone)
			_ = config.Set().Microphone().PrerollWithSound(l.preroll)
			_ = config.Set().Microphone().Cancel(!l.reply)
			if l.reply {
				r.quietAt = r.at
			}
			_ = config.Set().Microphone().PrerollLength(l.ms)
			var took []time.Duration
			listen := r.listen
			r.listen = func(name string, d time.Duration) (<-chan []int16, []int16, func()) {
				took = append(took, d)
				return listen(name, d)
			}
			if l.woke {
				var ended time.Time
				if l.ended {
					ended = r.at.Add(-ago)
				}
				r.wakeCrossed(0, 1, 0.97, r.at.Add(-l.late), ended)
			}
			r.handle(event{kind: evStart, slot: 0, woke: l.woke, at: r.at.Add(-l.late)})
			r.drain()
			if len(took) != 1 || took[0] != l.want {
				t.Errorf("history taken %v, want one of %v", took, l.want)
			}
		})
	}
}

// Somebody who pauses between the word and the request is not cut off: the word and the pause in what is
// sent again don't count toward the end of speech.
func TestAPauseInWhatIsSentAgainDoesNotEndTheTurn(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
		t.Fatal(err)
	}
	c := &conversation{source: mic.New(), out: make(chan func() error, 1024), events: make(chan event, 64)}
	ch := make(chan []int16)
	close(ch)
	pre := append(voiceAt(2, 1500), voiceAt(8, 20)...)
	c.pump(context.Background(), &sink{}, 0, false, false, false, "turn", -1, time.Millisecond, pre, ch)
	for len(c.events) > 0 {
		if (<-c.events).kind == evSpokeEnd {
			t.Fatal("the pause after the wake word ended the turn")
		}
	}
}
