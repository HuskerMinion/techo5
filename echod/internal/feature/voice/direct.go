package voice

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/endpoint"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wyoming"
)

// The direct pipeline: a turn answered without Home Assistant. What was said goes to a Wyoming
// speech-to-text server, the words to a chat model (Think, which the assistant feature provides), and
// the answer to a Wyoming text-to-speech server; the audio plays as it arrives, the way Home
// Assistant's streamed replies do. See config.Brain.
//
// The utterance is collected whole and sent when the speaker has finished: faster-whisper only
// transcribes once the audio has stopped anyway, and whole it can be brought up to speaking loudness
// first, which is what Home Assistant's auto gain did for the same quiet microphone.

// Think answers what was heard, doing whatever it asks for on the way. Set by the assistant feature;
// nil until it is.
var Think func(ctx context.Context, heard string) (string, error)

// SetThink installs the answerer.
func SetThink(fn func(ctx context.Context, heard string) (string, error)) { Think = fn }

// maxUtterance bounds what one turn keeps: the longest a slot may listen for.
const maxUtterance = 60 * mic.Rate * 2

// directChunk is how much audio goes to the recognizer in one event.
const directChunk = 3200

type direct struct {
	answering sync.WaitGroup // the answers under way, for the tests to wait out

	post func(event)

	mu     sync.Mutex
	pcm    []byte
	cancel context.CancelFunc
	ctx    context.Context
	// unasked is a turn of longer listening: no wake word says that somebody speaks (doubtNoise).
	unasked bool
}

func newDirect(post func(event)) *direct { return &direct{post: post} }

func (d *direct) Name() string { return "direct" }

func (d *direct) Ready() bool { return config.Get().Brain.Direct() }

func (d *direct) Start(string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cancel != nil {
		d.cancel()
	}
	d.ctx, d.cancel = context.WithCancel(context.Background())
	d.pcm = d.pcm[:0]
	d.unasked = false
	return nil
}

// doubtNoise has the open turn take a word that speech-to-text also writes for noise ("yeah") for
// nothing, unless there is a voice in what was heard.
func (d *direct) doubtNoise() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.unasked = true
}

func (d *direct) Audio(frame []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx == nil || len(d.pcm)+len(frame) > maxUtterance {
		return nil
	}
	d.pcm = append(d.pcm, frame...)
	return nil
}

// End hands the utterance over to be answered. Not here: this runs on the send queue, and a model
// thinking for two seconds would hold the next turn's start behind it.
func (d *direct) End() error {
	d.mu.Lock()
	ctx := d.ctx
	pcm, unasked := append([]byte(nil), d.pcm...), d.unasked
	d.pcm = d.pcm[:0]
	d.mu.Unlock()
	if ctx == nil {
		return nil
	}
	d.answering.Add(1)
	safe.Go("direct turn", func() {
		defer d.answering.Done()
		d.answer(ctx, pcm, unasked)
	})
	return nil
}

func (d *direct) Stop() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cancel != nil {
		d.cancel()
	}
	d.ctx, d.cancel = nil, nil
	d.pcm = d.pcm[:0]
	return nil
}

// answer runs the three steps and reports each the way Home Assistant's pipeline events are
// reported, so the conversation cannot tell the two apart.
func (d *direct) answer(ctx context.Context, pcm []byte, unasked bool) {
	b := config.Get().Brain
	fail := func(code string, err error) {
		if ctx.Err() == nil {
			d.post(event{kind: evError, code: code, msg: err.Error()})
		}
	}

	start := time.Now()
	heard, err := transcribe(ctx, b, pcm)
	if err != nil {
		fail("stt-failed", err)
		return
	}
	heard = strings.TrimSpace(heard)
	if unasked && onlyNoise(heard) && !endpoint.Voiced(samples(pcm)) {
		slog.Info("heard a word in what is no voice, taken for noise", "text", activity.Said(heard))
		heard = ""
	}
	heardAt := time.Since(start)
	d.post(event{kind: evHeard, text: heard})
	if heard == "" {
		d.post(event{kind: evRunEnd})
		return
	}

	if Think == nil {
		fail("intent-failed", errors.New("nothing to answer with"))
		return
	}
	reply, err := Think(withLonger(ctx, func(l Longer) {
		if ctx.Err() == nil {
			d.post(event{kind: evLonger, longer: &l})
		}
	}), heard)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		fail("intent-failed", err)
		return
	}
	thoughtAt := time.Since(start)
	reply = strings.TrimSpace(reply)
	if reply == "" {
		d.post(event{kind: evRunEnd})
		return
	}
	d.post(event{kind: evReplyText, text: reply})
	// An answer that asks something wants one, and gets it without the wake word again: what Home
	// Assistant's pipeline reports as continue_conversation for a chat model's reply that ends in a
	// question.
	if strings.HasSuffix(reply, "?") {
		d.post(event{kind: evContinue})
	}

	spokeAt, err := d.say(ctx, b, reply)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		if spokeAt.IsZero() {
			fail("tts-failed", err)
			return
		}
		// Part of the answer has been heard, and it ends there, as a reply whose url fails part way does.
		slog.Warn("the direct reply ended early", "err", err)
	}
	slog.Info("direct turn answered", "heard_ms", heardAt.Milliseconds(), "thought_ms", thoughtAt.Milliseconds(),
		"speaking_ms", spokeAt.Sub(start).Milliseconds(), "spoken_ms", time.Since(start).Milliseconds())
	d.post(event{kind: evStreamEnd})
	d.post(event{kind: evRunEnd})
}

// speechEvery is how often the speech that has arrived is handed to the conversation. A fast server
// sends a long answer in a burst of small chunks, and one event for each would overrun the queue they
// wait in while another sound finishes (chunkQueue). A variable so the tests need not wait for it.
var speechEvery = 100 * time.Millisecond

// speechAhead is how many pieces may be handed over and not yet taken by the reply's errand. Past it, what
// arrives is held and goes over as one larger piece once the errand catches up: the errand's queue drops
// what it has no room for, and a server much faster than speech, or a reply waiting for another sound to
// finish, would otherwise fill it. Half the queue leaves room for the last piece, which goes regardless.
const speechAhead = chunkQueue / 2

// directStall is how long the speech may stop arriving, once it has begun, before the answer ends with
// what came: the turn's own limit is done with at the first of it. A server that speaks sentence by
// sentence pauses between them, but not for this long. A variable so the tests need not wait for it.
var directStall = 20 * time.Second

var errSpeechStalled = errors.New("the speech stopped arriving")

// say has the answer spoken and posts the speech as it arrives. It returns when the first of it was
// posted, zero if none was.
func (d *direct) say(turn context.Context, b config.Brain, reply string) (spokeAt time.Time, err error) {
	ctx, cancel := context.WithCancelCause(turn)
	defer cancel(nil)

	type piece struct {
		pcm  []int16
		rate int
	}
	pieces := make(chan piece)
	var failed error // written before pieces is closed, read after
	safe.Go("direct speech", func() {
		defer close(pieces)
		failed = speech(ctx, b, reply, func(pcm []int16, rate int) error {
			select {
			case pieces <- piece{pcm, rate}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	})

	var held []byte
	var rate int // of all of it: speech has one rate for the whole answer
	var posted time.Time
	var due <-chan time.Time // set while something is held for its turn
	var sent int64           // pieces handed over, of which taken have reached the errand
	var taken atomic.Int64
	flush := func(last bool) {
		due = nil
		if turn.Err() != nil {
			return
		}
		if !last && sent-taken.Load() >= speechAhead {
			due = time.After(speechEvery) // look again; what arrives meanwhile joins what is held
			return
		}
		d.post(event{kind: evStreamAudio, audio: held, rate: rate, taken: &taken})
		sent++
		held, posted = nil, time.Now()
		if spokeAt.IsZero() {
			spokeAt = posted
		}
	}
	stall := time.NewTimer(directStall)
	stall.Stop()
	defer stall.Stop()
	for {
		select {
		case p, ok := <-pieces:
			if !ok {
				if cause := context.Cause(ctx); cause != nil {
					failed = cause
				}
				// A server with nothing to say is an answer too, and a silent one ends as any other does.
				if len(held) > 0 || (failed == nil && spokeAt.IsZero()) {
					flush(true)
				}
				return spokeAt, failed
			}
			stall.Reset(directStall)
			rate = p.rate
			for _, s := range p.pcm {
				held = append(held, byte(s), byte(s>>8))
			}
			if due != nil {
				continue // it goes when due
			}
			if wait := speechEvery - time.Since(posted); wait <= 0 {
				flush(false)
			} else {
				due = time.After(wait)
			}
		case <-due:
			flush(false)
		case <-stall.C:
			cancel(errSpeechStalled)
		}
	}
}

// speech hands each the answer as the text-to-speech server speaks it, at the rate it plays at: speech
// made above the voice rate keeps its band, as a reply Home Assistant serves does (media.SpeechRate). A
// server that changes rate part way gets a new rater from there, the old one's tail handed on first: one
// rater runs on at the rate it began with, and the rest would play at the wrong speed. What each is
// handed stays at the rate the answer began to play at.
func speech(ctx context.Context, b config.Brain, reply string, each func(pcm []int16, rate int) error) error {
	var rater *media.VoiceRater
	var rate, to int
	give := func(pcm []int16) error {
		if len(pcm) == 0 {
			return nil
		}
		return each(pcm, to)
	}
	err := wyoming.Synthesize(ctx, b.TTS, reply, b.Voice, func(pcm []int16, f wyoming.Format) error {
		if rater == nil || f.Rate != rate {
			if rater != nil {
				if err := give(rater.Finish()); err != nil {
					return err
				}
			}
			r, err := media.NewVoiceRater(f.Rate, to)
			if err != nil {
				return err
			}
			rater, rate, to = r, f.Rate, r.Rate()
		}
		return give(rater.Run(pcm))
	})
	if rater == nil {
		return err
	}
	// What the filter still holds was spoken, whether or not the rest came.
	return errors.Join(err, give(rater.Finish()))
}

// transcribe sends the utterance, brought up to speaking loudness, and returns the words.
func transcribe(ctx context.Context, b config.Brain, pcm []byte) (string, error) {
	samples := make([]int16, len(pcm)/2)
	for i := range samples {
		samples[i] = int16(uint16(pcm[2*i]) | uint16(pcm[2*i+1])<<8)
	}
	samples = media.Normalize(samples)
	lang := b.Language
	if lang == "" {
		lang = "en"
	}
	t, err := wyoming.Transcribe(ctx, b.STT, lang)
	if err != nil {
		return "", err
	}
	buf := make([]byte, 0, directChunk)
	for i, s := range samples {
		buf = append(buf, byte(s), byte(s>>8))
		if len(buf) == directChunk || i == len(samples)-1 {
			if err := t.Audio(buf); err != nil {
				t.Close()
				return "", err
			}
			buf = buf[:0]
		}
	}
	return t.Finish()
}
