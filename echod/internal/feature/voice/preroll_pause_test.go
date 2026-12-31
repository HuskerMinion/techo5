package voice

import (
	"context"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
)

// stretch is stretches of audio one after another, each so many milliseconds at a level.
func stretch(parts ...[2]int) []int16 {
	var out []int16
	for _, s := range parts {
		out = append(out, filledSamples(samplesIn(time.Duration(s[0])*time.Millisecond), int16(s[1]))...)
	}
	return out
}

// heardLive is audio as the microphones hand it on, in frames, and nothing after it.
func heardLive(audio []int16) <-chan []int16 {
	ch := make(chan []int16, len(audio)/mic.FrameSamples+1)
	for ; len(audio) >= mic.FrameSamples; audio = audio[mic.FrameSamples:] {
		ch <- audio[:mic.FrameSamples]
	}
	return ch
}

// What was said before a pause after the wake word is left out, however long the pause, and only that: a
// request run straight on from the word keeps its start, with the short stops and the soft sounds speech
// has in it.
func TestOnlyWhatFollowsAPauseIsSent(t *testing.T) {
	const send = 300 // milliseconds sent from before the turn
	decided := int((pauseBy + pauseFor).Milliseconds())
	paused := int((pauseKept + talkFor).Milliseconds())
	for _, l := range []struct {
		name  string
		room  int
		word  []int16 // up to when the turn opened
		after []int16
		want  int // milliseconds sent, up to when it was known
	}{
		{"run straight on", 80, stretch([2]int{500, 1500}), stretch([2]int{400, 1200}), send + decided},
		{"a pause", 80, stretch([2]int{500, 1500}), stretch([2]int{1500, 80}, [2]int{200, 1000}), paused},
		{"a short pause", 80, stretch([2]int{400, 1500}, [2]int{100, 80}), stretch([2]int{40, 80}, [2]int{300, 1000}), 140 + decided - 40},
		{"heard before the word was over", 80, stretch([2]int{500, 1500}), stretch([2]int{100, 1500}, [2]int{900, 80}, [2]int{200, 1000}), paused},
		{"the word's end little louder than the room", 300, stretch([2]int{300, 3000}, [2]int{160, 700}, [2]int{100, 300}),
			stretch([2]int{900, 300}, [2]int{200, 1500}), paused},
		{"a room as loud as the speaker", 1000, stretch([2]int{500, 1500}), stretch([2]int{400, 1000}), send + decided},
		{"the stop in a t", 80, stretch([2]int{500, 1500}), stretch([2]int{60, 1200}, [2]int{80, 80}, [2]int{300, 1200}), send + decided},
		{"a soft sh", 80, stretch([2]int{500, 1500}), stretch([2]int{160, 400}, [2]int{300, 1200}), send + decided},
		{"a click in the pause", 80, stretch([2]int{500, 1500}), stretch([2]int{500, 80}, [2]int{20, 1500}, [2]int{500, 80}, [2]int{200, 1000}), paused},
		{"stop", 80, stretch([2]int{500, 1500}), stretch([2]int{200, 1200}, [2]int{4000, 80}), send + decided},
		{"nothing said", 80, stretch([2]int{500, 1500}), stretch([2]int{4000, 80}), send + decided + int(pauseMost.Milliseconds())},
	} {
		audio := append(stretch([2]int{1800, l.room}), l.word...)
		got := settled(context.Background(), audio, samplesIn(send*time.Millisecond), 0, heardLive(l.after))
		if want := samplesIn(time.Duration(l.want) * time.Millisecond); len(got) != want {
			t.Errorf("%s: sent %d ms, want %d", l.name, len(got)*1000/mic.Rate, l.want)
		}
	}
}

// A turn that opened later than the word was heard has less to wait for, or nothing.
func TestThePauseIsLookedForWhereTheWordWas(t *testing.T) {
	ago := samplesIn(pauseBy + pauseFor)
	audio := append(stretch([2]int{1800, 80}, [2]int{500, 1500}), filledSamples(ago, 1200)...)
	send := samplesIn(300*time.Millisecond) + ago
	if got := settled(context.Background(), audio, send, ago, make(chan []int16)); len(got) != send {
		t.Errorf("sent %d ms, want all %d", len(got)*1000/mic.Rate, send*1000/mic.Rate)
	}
}

// Microphones that stopped, or a turn that is over, don't hold it up, and lose nothing.
func TestAPauseIsNotWaitedForWithoutMicrophones(t *testing.T) {
	word := stretch([2]int{300, 1500})
	if got := settled(context.Background(), word, len(word), 0, make(chan []int16)); len(got) != len(word) {
		t.Errorf("no frames: %d ms sent, want all of it", len(got)*1000/mic.Rate)
	}
	closed := make(chan []int16)
	close(closed)
	if got := settled(context.Background(), word, len(word), 0, closed); len(got) != len(word) {
		t.Errorf("microphones stopped: %d ms sent, want all of it", len(got)*1000/mic.Rate)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := settled(ctx, word, len(word), 0, make(chan []int16)); len(got) != len(word) {
		t.Errorf("turn over: %d ms sent, want all of it", len(got)*1000/mic.Rate)
	}
	if got := settled(context.Background(), nil, 0, 0, closed); len(got) != 0 {
		t.Errorf("nothing heard: %d ms sent", len(got)*1000/mic.Rate)
	}
}
