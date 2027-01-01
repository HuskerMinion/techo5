package voice

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// A wake Home Assistant's engine hears while the device streams to it (Wake word on Home Assistant) goes on
// to speech-to-text in the same run, which gets only what comes after the engine heard the word. That is a
// moment after the word ended, so the first word of a request said in one breath with it was lost: "the light
// on" for "turn the light on" (#1472).
//
// So what follows the word is listened to for a moment first, and the request gets a run of its own. Somebody
// who ran straight on has it sent from where they began. Somebody who paused has it sent from the pause: the
// engine can hear the word before it is over, and the run there is was then sent the end of it and quiet,
// which Home Assistant's voice activity detector takes for the whole request. It ended the turn before they
// had begun, 4 times of 6. Home Assistant goes on hearing the microphones until it is known which it was.
// When there is no telling, the run there is is kept.
//
// Only without a wake sound: with one, people wait for it. The levels and times are HeimdallMidgard's (#1472),
// from 31 recordings on an Echo 2nd gen.
const (
	// ranOnReach is the most that is sent from before the word was heard, and how far back a pause is
	// looked for.
	ranOnReach = 300 * time.Millisecond

	// pauseBy is how long after the word was heard a pause has to have begun to be the one after it. A later
	// one is the quiet after a request as short as "stop".
	pauseBy = 100 * time.Millisecond

	// pauseFor is how long it has to stay quiet to be a pause, longer than the stop in a "t" or a "p".
	pauseFor = 120 * time.Millisecond

	// roomBefore is how much is heard from before, for the level of the room and of the word.
	roomBefore = 2 * time.Second

	// pauseOverRoom is how loud a pause can be, over the room's own level. The end of the word is no measure
	// of it: it was as little as 6 dB over the room. The same goes for the dip between the word and a request
	// run straight on from it, measured without the room's rumble (edges).
	pauseOverRoom = 1.9

	// pauseUnderWord is how loud a pause can be, as a fraction of the loudest 20 ms. In a room nearly as loud
	// as the speaker there is no telling a pause.
	pauseUnderWord = 0.5

	// resumedFor is how long somebody has to have talked again to have gone on with the request.
	resumedFor = 2 * mic.FrameSamples

	// framesLate is how long the next frame can take: microphones that stopped must not hold the turn.
	framesLate = 500 * time.Millisecond
)

// listenAfterWord holds the turn for a wake Home Assistant heard in w's run until it is known whether the
// speaker ran straight on. It is a decision like the devices' own (deciding), so whatever ends one of those
// ends this too. w's audio goes on until then.
func (c *conversation) listenAfterWord(w *watching) {
	c.decided++
	gen := c.decided
	ctx, cancel := context.WithCancel(context.Background())
	sending := w.stop
	w.stop = func() { cancel(); sending() }
	c.deciding = &deciding{w: w, at: c.now(), gen: gen, continued: true, afterWord: true}
	// Shown as listening from the word on, as it is.
	c.showWaiting(w.slot)
	// Music goes down from the word on too, or the start of the request is heard over it.
	c.hold(true)
	frames, pre, unlisten := c.listenHistory("after the wake word", roomBefore)
	safe.Go("after the wake word", func() {
		defer unlisten()
		next, at := afterTheWord(ctx, pre, frames)
		if ctx.Err() != nil {
			return
		}
		e := event{kind: evAfterWord, gen: gen, answer: next != untold}
		switch next {
		case ranOn:
			e.reach = requestReach(pre)
		case paused:
			// Under zero for a pause that began after the word was heard.
			e.reach = time.Duration(len(pre)-at) * time.Second / mic.Rate
		}
		c.post(e)
	})
}

// afterWord opens the turn listenAfterWord held: on the run there is, or, own, on one of its own once that
// has closed, sent reach from before the word was heard.
func (c *conversation) afterWord(own bool, reach time.Duration) {
	d := c.deciding
	waiting := c.waitingLook
	c.waitingLook = false // the turn opening goes on from it, and from the music held down
	c.deciding = nil
	d.w.stop()
	defer func() {
		switch {
		case c.pending != nil:
			c.waitingLook = waiting // held back until the run has closed
		case c.phase == phaseIdle:
			c.hold(false)
			if waiting {
				c.claim.Clear()
			}
		}
	}()
	if c.micBusy() {
		slog.Info("home assistant heard the wake word with the microphones cut or busy, ignored")
		c.closeRun()
		return
	}
	if !own {
		c.answerHeard(d.w, true)
		return
	}
	if ring.IsSounding() && ring.Silence() {
		slog.Info("wake word over a ring, silencing it")
	}
	slog.Info("the request after the wake word gets a run of its own", "slot", d.w.slot+1,
		"from_ms", reach.Milliseconds())
	c.closeRun()
	c.start(nextTurn{slot: d.w.slot, woke: true, at: d.at, afterWatch: true, overTurn: d.w.overTurn, ranOn: true, reach: reach})
}

// undecide drops the decision being waited on, and with it the audio a run was still sent meanwhile.
func (c *conversation) undecide() {
	d := c.deciding
	c.deciding = nil
	if d == nil || !d.afterWord {
		return
	}
	d.w.stop()
	if c.phase == phaseIdle && c.pending == nil {
		c.hold(false)
	}
	if c.waitingLook && c.pending == nil {
		c.waitingLook = false
		if c.phase == phaseIdle {
			c.claim.Clear()
		}
	}
}

// waitsForWord is whether a turn on slot is held for listenAfterWord.
func waitsForWord(slot int) bool { return !wakeword.Tones(slot, false) }

// after is what somebody did after a wake word.
type after int

const (
	untold after = iota // there is no telling
	ranOn               // went on talking
	paused              // was quiet first
)

// afterTheWord is what somebody did after a wake word, which was heard at the end of audio; frames is what
// follows it. at is where in all of that a pause began. A pause that was over by the time the word was heard
// counts as going on: the request has begun.
func afterTheWord(ctx context.Context, audio []int16, frames <-chan []int16) (next after, at int) {
	audio = slices.Clip(audio)
	from := max(len(audio)-samplesIn(ranOnReach), 0)
	by := len(audio) + samplesIn(pauseBy)
	if quiet, told := pauseLevel(audio); told && resumed(audio, from, quiet) {
		return ranOn, 0
	}
	late := time.NewTimer(framesLate)
	defer late.Stop()
	for {
		quiet, told := pauseLevel(audio)
		at, found, open := pauseAfterWord(audio, from, by, quiet)
		switch {
		case found && told:
			return paused, at
		case found:
			return untold, 0
		case len(audio) > by && !open:
			// Talking, and too late for a pause to begin.
			slog.Debug("after the wake word: no pause", "quiet", math.Round(quiet), "told", told)
			if told {
				return ranOn, 0
			}
			return untold, 0
		}
		late.Reset(framesLate)
		select {
		case <-ctx.Done():
			return untold, 0
		case <-late.C:
			return untold, 0
		case frame, ok := <-frames:
			if !ok {
				return untold, 0
			}
			audio = append(audio, frame...)
		}
	}
}

// pauseLevel is how loud a pause in audio can be: a little over the room's own level, taken from its quiet
// tenth. told is whether that is well under the speaker, without which a pause cannot be told from talking;
// nothing at all is microphones that have only just started, not a room.
func pauseLevel(audio []int16) (quiet float64, told bool) {
	var levels []float64
	for at := len(audio) % mic.FrameSamples; at < len(audio); at += mic.FrameSamples {
		levels = append(levels, level(audio[at:at+mic.FrameSamples]))
	}
	if len(levels) == 0 {
		return 0, false
	}
	slices.Sort(levels)
	room, most := pauseOverRoom*levels[len(levels)/10], pauseUnderWord*levels[len(levels)-1]
	return min(room, most), room > 0 && room <= most
}

// pauseAfterWord is whether audio has a pause that began no earlier than from and by the sample by, and where,
// or, open, ends in a quiet that began by then and may yet be one.
func pauseAfterWord(audio []int16, from, by int, quiet float64) (start int, found, open bool) {
	const block = mic.FrameSamples
	run := 0
	for at := from + (len(audio)-from)%block; at < len(audio); at += block {
		if level(audio[at:at+block]) >= quiet {
			run = 0
			continue
		}
		run += block
		if at+block-run <= by && run >= samplesIn(pauseFor) {
			return at + block - run, true, false
		}
	}
	return 0, false, run > 0 && len(audio)-run <= by
}

// resumed is whether audio has a pause that began no earlier than from and somebody talking after it.
func resumed(audio []int16, from int, quiet float64) bool {
	const block = mic.FrameSamples
	run, talked, paused := 0, 0, false
	for at := from + (len(audio)-from)%block; at < len(audio); at += block {
		if level(audio[at:at+block]) < quiet {
			run, talked = run+block, 0
			paused = paused || run >= samplesIn(pauseFor)
			continue
		}
		run, talked = 0, talked+block
		if paused && talked >= resumedFor {
			return true
		}
	}
	return false
}

// requestReach is how long before the end of audio, where a wake word was heard, the request after it
// began: at the dip between the two, so that the end of the word is not taken for one of the request's ("So
// what time is it", after "Alexa"). With no dip it is all of ranOnReach.
func requestReach(audio []int16) time.Duration {
	const block = mic.FrameSamples
	var levels []float64
	for at := len(audio) % block; at < len(audio); at += block {
		levels = append(levels, edges(audio[at:at+block]))
	}
	back := min(samplesIn(ranOnReach)/block, len(levels))
	if back == 0 {
		return ranOnReach
	}
	sorted := slices.Sorted(slices.Values(levels))
	dip := pauseOverRoom * sorted[len(sorted)/10]
	for left := back; left > 0; left-- {
		if levels[len(levels)-left] < dip {
			return time.Duration(left*block) * time.Second / mic.Rate
		}
	}
	return ranOnReach
}

// edges is the loudness of a stretch of audio without the low rumble of a room, in which the short dip
// between two words is lost: that of its steps from sample to sample.
func edges(audio []int16) float64 {
	var sum float64
	for i := 1; i < len(audio); i++ {
		d := float64(audio[i]) - float64(audio[i-1])
		sum += d * d
	}
	return math.Sqrt(sum / float64(len(audio)))
}

// level is the loudness of a stretch of audio, as an RMS.
func level(audio []int16) float64 {
	var sum float64
	for _, s := range audio {
		sum += float64(s) * float64(s)
	}
	return math.Sqrt(sum / float64(len(audio)))
}
