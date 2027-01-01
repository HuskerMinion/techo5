package voice

import (
	"context"
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
)

// Where the wake word's engine says the word ended is early if anything (wordEndMargin), and without a wake
// sound the request is sent from there. The rest of the word went with it, and "what's the forecast" came out
// as "Uh, what's the forecast" after a pause and "So what's the forecast" in one breath (#1462).
//
// So what follows that end is looked at first, for the gap between the word and the request, and the request
// is sent from the gap. What is skipped must not be the request's own start, which the engine's end can be
// right at: only a little is, and nothing with a hiss in it, as the "s" before the stop in "stop" is.
const (
	// tailPause is how long after the word's reported end a pause can begin and have only the rest of the
	// word before it: under the shortest request there is, "no" or "up". The end is 58 ms early as a rule; a
	// word it is further off for keeps the rest, which is heard as an "uh" and costs no request its words.
	tailPause = 120 * time.Millisecond

	// tailDip is the same for a dip with no pause to it, as between two words said in one breath: under what
	// a word takes to come to a stop of its own, as "it's", "what's" and "stop" do.
	tailDip = 60 * time.Millisecond

	// hiss is how large the steps of a sound are for its loudness (edges over level), from where it is no
	// vowel. The end of "Alexa" measured 0.2 to 0.35 on a Dot 5, the start of "so" 1.
	hiss = 0.6
)

// afterTail is where in audio the request after a wake word begins, whose engine put its end at the sample
// end: at the gap after it, or at end where there is none to be told. It returns audio with what it took of
// frames to know.
func afterTail(ctx context.Context, audio []int16, end int, frames <-chan []int16) ([]int16, int) {
	const block = mic.FrameSamples
	audio = slices.Clip(audio)
	late := time.NewTimer(framesLate)
	defer late.Stop()
	for {
		at, known := tailGap(audio, end)
		if known || len(audio) >= end+samplesIn(tailPause+pauseFor)+block {
			return audio, at
		}
		late.Reset(framesLate)
		select {
		case <-ctx.Done():
			return audio, end
		case <-late.C:
			return audio, end
		case frame, ok := <-frames:
			if !ok {
				return audio, end
			}
			audio = append(audio, frame...)
		}
	}
}

// tailGap is where the gap after end begins, end when there is none, and whether more audio would change that.
func tailGap(audio []int16, end int) (at int, known bool) {
	const block = mic.FrameSamples
	quiet, told := pauseLevel(audio)
	if !told || end < block || end > len(audio) {
		return end, true
	}
	var room []float64
	for i := end % block; i+block <= end; i += block {
		room = append(room, edges(audio[i:i+block]))
	}
	slices.Sort(room)
	dip := pauseOverRoom * room[len(room)/10]
	run := 0
	for i := end; i+block <= len(audio); i += block {
		b := audio[i : i+block]
		if edges(b) < dip && i-end <= samplesIn(tailDip) {
			return i, true
		}
		if level(b) < quiet {
			if run += block; i+block-run-end > samplesIn(tailPause) {
				return end, true
			}
			if run >= samplesIn(pauseFor) {
				return i + block - run, true
			}
			continue
		}
		run = 0
		if i+block-end > samplesIn(tailPause) || edges(b) > hiss*level(b) {
			return end, true
		}
	}
	return end, false
}
