package voice

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
)

// What was said before a wake word was heard (Microphone pre-roll length) is wanted from somebody who ran
// straight on from the word into the request, and in the way from somebody who paused after it: the end of
// the word and the quiet after it are enough for Home Assistant's voice activity detector to take the word
// for the whole request, and it ends the turn after 0.7 seconds of quiet, before they have begun. Which of
// the two it is shows a moment after the word, so that moment is waited for. After a pause nothing goes up
// until they speak, and then nothing from before the pause. Waiting costs nothing at the other end: what is
// held back goes up at once.
const (
	// pauseBy is how long after the word was heard a pause has to have begun to be the one after it. A later
	// one is the quiet after a request as short as "stop". On an Echo 2 it had begun 0 to 300 ms before the
	// turn opened, whichever engine heard the word (10 wakes, 2026-12-31).
	pauseBy = 100 * time.Millisecond

	// pauseFor is how long it has to stay quiet to be a pause, longer than the stop in a "t" or a "p".
	pauseFor = 120 * time.Millisecond

	// pauseMost is how long somebody is waited for. Then what was said before goes up after all: it was a
	// request too short to tell from the end of the word, or nobody was asking anything.
	pauseMost = 3 * time.Second

	// roomBefore is how much is heard from before what is sent, for the level of the room and of the word.
	roomBefore = 2 * time.Second

	// pauseOverRoom is how loud a pause can be, over the room's own level. It told 9 of those 10 from 21
	// requests with no pause. The end of the word is no measure of it: it was as little as 6 dB over the
	// room.
	pauseOverRoom = 1.9

	// pauseUnderWord is how loud a pause can be, as a fraction of the loudest 20 ms: in a room nearly as
	// loud as the speaker there is no telling, and all of it is sent.
	pauseUnderWord = 0.5

	// talkFor is how long somebody has to be louder than that to have begun, longer than a click.
	talkFor = 40 * time.Millisecond

	// pauseKept is how much of the pause is left before what follows it, for a soft first sound.
	pauseKept = 200 * time.Millisecond

	// framesLate is how long the next frame can take: microphones that stopped must not hold the turn.
	framesLate = 500 * time.Millisecond
)

// prerollSet is the Microphone pre-roll length for a wake word's turn, zero for none: none with a wake
// sound either, which is waited for, unless the turn sends what came before it anyway.
func prerollSet(slot int) time.Duration {
	if wakeword.Tones(slot, false) && !prerollWithSound() {
		return 0
	}
	return config.Get().Microphone.Preroll()
}

// settled is what a turn sends from before it opened: the last send samples of audio, and what is heard
// until it is known whether a pause followed the word, heard ago samples before the turn opened. After a
// pause it is only what follows that, and is waited for.
func settled(ctx context.Context, audio []int16, send, ago int, frames <-chan []int16) []int16 {
	const block = mic.FrameSamples
	audio = slices.Clip(audio)
	from := max(len(audio)-send, 0)
	by := len(audio) - ago + samplesIn(pauseBy)
	next := func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(framesLate):
			return false
		case frame, ok := <-frames:
			audio = append(audio, frame...)
			return ok
		}
	}
	for len(audio) < by+samplesIn(pauseFor) {
		if !next() {
			return audio[from:]
		}
	}

	quiet := pauseLevel(audio)
	paused, end := pauseAfterWord(audio, from, by, quiet)
	if end == 0 {
		slog.Info("turn: no pause after the wake word", "quiet", math.Round(quiet))
		return audio[from:]
	}
	slog.Info("turn: a pause after the wake word, waiting for the request", "quiet", math.Round(quiet),
		"after_word_ms", durationOf(paused-by+samplesIn(pauseBy)).Milliseconds())
	talking := 0
	for at, most := end, len(audio)+samplesIn(pauseMost); at < most; at += block {
		for at+block > len(audio) {
			if !next() {
				return audio[from:]
			}
		}
		if level(audio[at:at+block]) < quiet {
			talking = 0
			continue
		}
		if talking += block; talking >= samplesIn(talkFor) {
			began := at + block - talking
			return audio[max(began-samplesIn(pauseKept), paused):]
		}
	}
	return audio[from:]
}

// pauseLevel is how loud a pause in audio can be: a little over the room's own level, taken from its quiet
// tenth, but well under the speaker's.
func pauseLevel(audio []int16) float64 {
	var levels []float64
	for at := len(audio) % mic.FrameSamples; at < len(audio); at += mic.FrameSamples {
		levels = append(levels, level(audio[at:at+mic.FrameSamples]))
	}
	if len(levels) == 0 {
		return 0
	}
	slices.Sort(levels)
	return min(pauseOverRoom*levels[len(levels)/10], pauseUnderWord*levels[len(levels)-1])
}

// pauseAfterWord is where the last pause that began by the sample by, and no earlier than from, begins and
// ends in audio, zeros when there is none.
func pauseAfterWord(audio []int16, from, by int, quiet float64) (began, ended int) {
	const block = mic.FrameSamples
	run := 0
	for at := from + (len(audio)-from)%block; at < len(audio); at += block {
		if level(audio[at:at+block]) >= quiet {
			run = 0
			continue
		}
		run += block
		if start := at + block - run; run >= samplesIn(pauseFor) && start <= by {
			began, ended = start, at+block
		}
	}
	return began, ended
}

// level is the loudness of a stretch of audio, as an RMS.
func level(audio []int16) float64 {
	var sum float64
	for _, s := range audio {
		sum += float64(s) * float64(s)
	}
	return math.Sqrt(sum / float64(len(audio)))
}
