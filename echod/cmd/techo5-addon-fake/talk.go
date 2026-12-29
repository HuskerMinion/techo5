package main

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// fakeTalkAhead is how much voice the fake's speaker takes before it has the add-on wait.
const fakeTalkAhead = 2 * time.Second

// fakeTalk is a live voice turn (talk1) as the keyboard opens one: the add-on hears -mic's sound, or quiet,
// and its voice is "played" on a clock and said in the log.
type fakeTalk struct {
	d    *fake
	mic  *fakeMic
	stop chan struct{}
	once sync.Once

	mu     sync.Mutex
	turn   *serve.TalkTurn
	until  time.Time     // when the voice taken so far has been heard
	answer time.Duration // how long this answer is so far
	last   bool          // the answer is whole: the next voice starts another
}

// talkKeys is the keyboard's talk: "talk [SECONDS]" opens a turn, as the wake word would, and "talk stop"
// ends it, as the stop word would.
func (d *fake) talkKeys(rest string) {
	d.mu.Lock()
	open := d.talking
	d.mu.Unlock()
	if rest == "stop" {
		if open == nil {
			d.say("no live voice turn is open")
			return
		}
		open.end(addonapi.TalkEndStopped)
		return
	}
	seconds := 300
	if rest != "" {
		n, err := strconv.Atoi(rest)
		if err != nil || n < 1 || n > 300 {
			d.say("talk takes 1 to 300 seconds, or stop")
			return
		}
		seconds = n
	}
	t := &fakeTalk{d: d, mic: newFakeMic(d, d.micSamples), stop: make(chan struct{})}
	// Held until turn is set: the add-on's voice can come at once.
	t.mu.Lock()
	turn, err := d.srv.OpenTalk(d.id, addonapi.TalkStart{Language: "en-US", Seconds: seconds}, t)
	t.turn = turn
	t.mu.Unlock()
	if err != nil {
		_, why := d.srv.TalkReady(d.id)
		d.say("no live voice turn: %v (the add-on's reason: %q)", err, why)
		return
	}
	d.mu.Lock()
	d.talking = t
	d.mu.Unlock()
	d.say("a live voice turn is open, for %d seconds at most", seconds)
	go t.feed(time.Duration(seconds) * time.Second)
}

// feed is the room, until the turn is over.
func (t *fakeTalk) feed(most time.Duration) {
	frame := make([]int16, addonapi.MicFrameSamples)
	tick := time.NewTicker(micFrameEvery)
	defer tick.Stop()
	limit := time.NewTimer(most)
	defer limit.Stop()
	for {
		select {
		case <-t.stop:
			return
		case <-limit.C:
			t.end(addonapi.TalkEndTime)
		case <-tick.C:
			if t.mic.Muted() {
				t.end(addonapi.TalkEndMuted)
				continue
			}
			t.mic.nextFrame(frame)
			var flags uint16
			if _, left := t.Status(); left > 0 {
				flags = addonapi.MicFlagSpeakerPlaying
			}
			t.turnNow().Hear(frame, flags)
		}
	}
}

func (t *fakeTalk) turnNow() *serve.TalkTurn {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.turn
}

func (t *fakeTalk) end(why string) {
	t.once.Do(func() {
		close(t.stop)
		if turn := t.turnNow(); turn != nil {
			turn.End(why)
		}
		t.d.mu.Lock()
		if t.d.talking == t {
			t.d.talking = nil
		}
		t.d.mu.Unlock()
		t.d.say("the live voice turn is over: %s", why)
	})
}

func (t *fakeTalk) Play(ctx context.Context, samples []int16, rate int, last bool) error {
	t.mu.Lock()
	if t.last {
		t.answer, t.last = 0, false
	}
	started := t.answer == 0 && len(samples) > 0
	now := time.Now()
	if t.until.Before(now) {
		t.until = now
	}
	long := time.Duration(len(samples)) * time.Second / time.Duration(rate)
	t.until, t.answer, t.last = t.until.Add(long), t.answer+long, last
	ahead, answer := t.until.Sub(now), t.answer
	t.mu.Unlock()
	if started {
		t.d.say("the add-on speaks, at %d Hz", rate)
	}
	if last {
		t.d.say("the answer is %.1f seconds long", answer.Seconds())
	}
	if ahead > fakeTalkAhead {
		select {
		case <-time.After(ahead - fakeTalkAhead):
		case <-ctx.Done():
		}
	}
	return nil
}

func (t *fakeTalk) Flush() (played, dropped time.Duration) {
	t.mu.Lock()
	dropped = max(time.Until(t.until), 0)
	played = max(t.answer-dropped, 0)
	t.until, t.answer, t.last = time.Time{}, played, true
	t.mu.Unlock()
	t.d.say("the voice is dropped: %.1f seconds heard, %.1f not", played.Seconds(), dropped.Seconds())
	return played, dropped
}

func (t *fakeTalk) Status() (played, buffered time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	buffered = max(time.Until(t.until), 0)
	return max(t.answer-buffered, 0), buffered
}

func (t *fakeTalk) State(state string) { t.d.say("the add-on is %s", state) }

// Done has what was said heard to its end first, as a device does.
func (t *fakeTalk) Done(reason string) {
	go func() {
		if _, left := t.Status(); reason == addonapi.TalkEndDone && left > 0 {
			select {
			case <-time.After(left):
			case <-t.stop:
			}
		}
		t.end(reason)
	}()
}
