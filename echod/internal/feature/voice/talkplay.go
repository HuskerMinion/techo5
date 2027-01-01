package voice

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

const (
	// talkAhead is how much of an add-on's voice waits to be played at most: Play holds the add-on back
	// beyond it, so a cut-in has little to drop and the add-on knows where it was cut. What is in the ring
	// counts as waiting, so a board with a ring longer than this would hold the add-on back for good (the
	// Iris: 683 ms).
	talkAhead = max(600*time.Millisecond, speaker.DefaultLatency+400*time.Millisecond)
	// talkCushion is how much of an answer is collected before any of it plays.
	talkCushion = 200 * time.Millisecond
	// talkPoll is how often a Play that waits looks for room.
	talkPoll = 10 * time.Millisecond
)

// errTalkCut is the speaker having been taken from an add-on's voice.
var errTalkCut = errors.New("another sound took the speaker")

// talkVoice plays an add-on's live voice (addonapi "talk1") as it comes, under a reply's claim on the speaker,
// and knows how much of each answer the room has heard. Play and Flush are not called at once.
type talkVoice struct {
	sound *speaker.Driver
	p     *speaker.Player

	// audible is told as an answer reaches the speaker, and over as its claim ends: cut when another sound
	// took the speaker. Neither for an answer flushed or stopped. They may not wait.
	audible func()
	over    func(cut bool)

	mu     sync.Mutex
	answer *talkAnswer // the latest, until it is dropped
	closed bool
}

type talkAnswer struct {
	pieces chan talkPiece
	claim  *speaker.Claim
	ended  bool        // all of it was given; Play's own
	unsaid atomic.Bool // flushed or stopped: its end is told to nobody
	sounds atomic.Bool // some of it has reached the speaker
	speech media.SpeechStream
	rater  *media.VoiceRater // the errand's
	p      *speaker.Player

	given  atomic.Int64 // how much Play has taken, in nanoseconds of speech
	pushed atomic.Int64 // how much of that has gone to the player, or was taken off its quiet start
}

type talkPiece struct {
	samples []int16
	rate    int
}

// PlayVoiceAt and Queued make an answer what its SpeechStream plays through, so what has left it is counted.
func (a *talkAnswer) PlayVoiceAt(mono []int16, rate int) {
	a.p.PlayVoiceAt(mono, rate)
	a.pushed.Add(int64(speechLasts(len(mono), rate)))
}

func (a *talkAnswer) Queued() int { return a.p.Queued() }

func speechLasts(samples, rate int) time.Duration {
	return time.Duration(samples) * time.Second / time.Duration(rate)
}

// count is how much of the answer the room has heard, and how much is still to come.
func (a *talkAnswer) count() (heard, left time.Duration) {
	given := time.Duration(a.given.Load())
	select {
	case <-a.claim.Done():
		if !a.claim.Stopped() {
			return given, 0
		}
	default:
	}
	pushed := time.Duration(a.pushed.Load())
	heard = pushed - speechLasts(a.p.Queued(), speaker.Rate) - a.p.Latency()
	heard = min(max(heard, 0), given)
	return heard, given - heard
}

// run is the claim's errand: it plays the pieces until there are no more.
func (a *talkAnswer) run(ctx context.Context, _ *speaker.Player) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case piece, ok := <-a.pieces:
			if !ok {
				a.finishRate()
				a.speech.Finish(a)
				return nil
			}
			if a.rater == nil {
				r, err := media.NewVoiceRater(piece.rate, 0)
				if err != nil {
					return err
				}
				a.rater = r
			}
			a.take(a.rater.Run(piece.samples))
		}
	}
}

func (a *talkAnswer) finishRate() {
	if a.rater != nil {
		a.take(a.rater.Finish())
	}
}

func (a *talkAnswer) take(pcm []int16) {
	if len(pcm) == 0 {
		return
	}
	b := make([]byte, 2*len(pcm))
	for i, s := range pcm {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(s))
	}
	a.speech.TakeAt(b, a.rater.Rate(), a)
}

// open is the answer the next piece belongs to: the one being said, or a new one once the last was heard.
func (v *talkVoice) open(ctx context.Context) (*talkAnswer, error) {
	v.mu.Lock()
	a, closed := v.answer, v.closed
	v.mu.Unlock()
	if closed {
		return nil, errTalkCut
	}
	if a != nil && !a.ended {
		return a, nil
	}
	if a != nil {
		select {
		case <-a.claim.Done():
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if a.claim.Stopped() {
			return nil, errTalkCut
		}
	}
	a = &talkAnswer{pieces: make(chan talkPiece), p: v.p}
	a.speech = media.SpeechStream{Buffer: talkCushion, Gain: true, Louder: true, Started: func() {
		a.pushed.Add(int64(a.speech.Trimmed())) // given, and never to be played
		a.sounds.Store(true)
		v.audible()
	}, Say: func(out []int16) {
		if phone.RepliesIntoCall() {
			phone.Get().Say(out)
		}
	}}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed { // stopped meanwhile: the speaker is not taken again
		return nil, errTalkCut
	}
	a.claim = v.sound.ClaimSpeech("reply", a.run)
	v.answer = a
	safe.Go("live voice answer", func() { v.watch(a) })
	return a, nil
}

// watch tells of an answer's claim ending by itself or by another sound.
func (v *talkVoice) watch(a *talkAnswer) {
	<-a.claim.Done()
	if cut := a.claim.Stopped(); !a.unsaid.Load() && (!cut || a.claim.Preempted()) {
		v.over(cut)
	}
}

// Play takes a piece of the voice, waiting while enough of it is still to be heard.
func (v *talkVoice) Play(ctx context.Context, samples []int16, rate int, last bool) error {
	a, err := v.open(ctx)
	if err != nil {
		return err
	}
	poll := time.NewTicker(talkPoll)
	defer poll.Stop()
	for {
		if _, left := a.count(); left < talkAhead {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-a.claim.Done():
			return errTalkCut
		case <-poll.C:
		}
	}
	if len(samples) > 0 {
		a.given.Add(int64(speechLasts(len(samples), rate)))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-a.claim.Done():
			return errTalkCut
		case a.pieces <- talkPiece{samples, rate}:
		}
	}
	if last {
		a.ended = true
		close(a.pieces)
	}
	return nil
}

// finish is no more voice coming, whether or not the last of it was marked so. Never at once with Play.
func (v *talkVoice) finish() {
	v.mu.Lock()
	a := v.answer
	v.mu.Unlock()
	if a != nil && !a.ended {
		a.ended = true
		close(a.pieces)
	}
}

// saying is whether an answer is being heard now, and waits whether one is still to be heard to its end.
func (v *talkVoice) saying() (saying, waits bool) {
	v.mu.Lock()
	a := v.answer
	v.mu.Unlock()
	if a == nil {
		return false, false
	}
	select {
	case <-a.claim.Done():
		return false, false
	default:
		return a.sounds.Load(), true
	}
}

// taken is whether another sound took the speaker from the answer, rather than it being silenced.
func (v *talkVoice) taken() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.answer != nil && v.answer.claim.Preempted()
}

// Flush drops what was not heard yet, and says how much of the answer was, and how much was not.
func (v *talkVoice) Flush() (heard, dropped time.Duration) {
	v.mu.Lock()
	a := v.answer
	v.answer = nil
	v.mu.Unlock()
	if a == nil {
		return 0, 0
	}
	a.unsaid.Store(true)
	heard, dropped = a.count()
	v.sound.End(a.claim)
	return heard, dropped
}

// Status is how much of the answer was heard, and how much is still to come.
func (v *talkVoice) Status() (heard, left time.Duration) {
	v.mu.Lock()
	a := v.answer
	v.mu.Unlock()
	if a == nil {
		return 0, 0
	}
	return a.count()
}

// stop cuts the voice off, and nothing plays after it.
func (v *talkVoice) stop() {
	v.mu.Lock()
	v.closed = true
	v.mu.Unlock()
	v.Flush()
}
