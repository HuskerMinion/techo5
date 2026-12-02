package voice

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	esphome "github.com/ygelfand/go-esphome-device"
)

// told collects what Replying says for the length of a test.
func told(t *testing.T) *[]Reply {
	t.Helper()
	var got []Reply
	t.Cleanup(Replying.Listen(func(r Reply) { got = append(got, r) }))
	return &got
}

// playingReply is a turn whose reply, fetched whole, has its first audio, the start told.
func playingReply(t *testing.T, got *[]Reply) *conversation {
	t.Helper()
	c := thinkingTurn(t)
	url, release := heldSpeech(t)
	close(release)
	c.handle(event{kind: evReplyText, text: "It's noon."})
	c.handle(event{kind: evReplyURL, url: url})
	if len(*got) != 0 {
		t.Fatalf("told %+v before the reply's audio came", *got)
	}
	c.handle(next(t, c, evPlaying))
	if len(*got) != 1 || (*got)[0].Began.IsZero() || !(*got)[0].Ended.IsZero() {
		t.Fatalf("told %+v as the audio started, want one reply begun and not ended", *got)
	}
	return c
}

// replyEnded checks that the second telling is the end of the reply the first began, ended why.
func replyEnded(t *testing.T, got []Reply, why string) {
	t.Helper()
	if len(got) != 2 {
		t.Fatalf("told %d times over a reply %s, want its start and its end: %+v", len(got), why, got)
	}
	end := got[1]
	if end.Why != why || end.Ended.IsZero() || !end.Began.Equal(got[0].Began) || end.Ended.Before(end.Began) {
		t.Errorf("the end told is %+v, want the reply begun at %v, %s", end, got[0].Began, why)
	}
}

// A reply is told once as its audio starts and once as its turn ends, with how it ended: said to its
// end here.
func TestAReplyIsToldAsItStartsAndAsItEnds(t *testing.T) {
	got := told(t)
	c := playingReply(t, got)

	// Its evPlaying handled twice is still one start.
	c.handle(event{kind: evPlaying, reply: c.reply.id})
	if len(*got) != 1 {
		t.Fatalf("told %+v for one reply's audio, want one start", *got)
	}

	c.handle(next(t, c, evPlayed))
	replyEnded(t, *got, "spoken")
}

// A reply that is canceled (the stop word, the action button) is told as ended, canceled.
func TestACanceledReplyIsToldAsEnded(t *testing.T) {
	got := told(t)
	c := playingReply(t, got)
	c.handle(event{kind: evCancel})
	replyEnded(t, *got, "canceled")
}

// A reply a wake word interrupts is told as ended, interrupted.
func TestAnInterruptedReplyIsToldAsEnded(t *testing.T) {
	got := told(t)
	c := playingReply(t, got)
	c.handle(event{kind: evStart, slot: 0, woke: true, at: time.Now()})
	replyEnded(t, *got, "interrupted")
}

// A reply an announcement takes the speaker from is told as ended, cut off.
func TestACutOffReplyIsToldAsEnded(t *testing.T) {
	got := told(t)
	c := playingReply(t, got)
	news, release := heldSpeech(t)
	close(release)
	c.announce(esphome.Announce{MediaID: news})
	end := time.Now().Add(5 * time.Second)
	for c.phase != phaseIdle && time.Now().Before(end) {
		settle(c, 10*time.Millisecond)
	}
	replyEnded(t, *got, "cut off")
}

// A reply stopped while its url is still being fetched had no audio, and is not told at all: there was
// nothing to talk over.
func TestAReplyStoppedBeforeItsAudioIsNotTold(t *testing.T) {
	got := told(t)
	c := thinkingTurn(t)
	url, _ := heldSpeech(t) // never released: Home Assistant still synthesizing it
	c.handle(event{kind: evReplyText, text: "It's noon."})
	c.handle(event{kind: evReplyURL, url: url})
	settle(c, 100*time.Millisecond)
	if c.phase != phaseReplying {
		t.Fatalf("the turn is %s, want replying with the reply's audio still to come", c.phase)
	}
	c.handle(event{kind: evCancel})
	settle(c, 100*time.Millisecond)
	if len(*got) != 0 {
		t.Errorf("told %+v for a reply stopped before its audio", *got)
	}
}

// streamedReply is a turn whose streamed reply has its first audio, the start told.
func streamedReply(t *testing.T, got *[]Reply) *conversation {
	t.Helper()
	c := thinkingTurn(t)
	c.handle(event{kind: evReplyText, text: "It's noon."})
	c.handle(event{kind: evStreamAudio, audio: make([]byte, 1024)})
	if c.phase != phaseReplying {
		t.Fatalf("the streamed audio left the turn %s, want replying", c.phase)
	}
	c.handle(next(t, c, evPlaying))
	if len(*got) != 1 {
		t.Fatalf("told %+v as the streamed audio started, want one start", *got)
	}
	return c
}

// A turn that speaks twice, its streamed reply taken over by the url that came after it, is one reply:
// told one start, as the streamed audio came, and one end.
func TestATurnThatSpeaksTwiceIsToldOneStartAndOneEnd(t *testing.T) {
	got := told(t)
	c := streamedReply(t, got)

	url, release := heldSpeech(t)
	close(release)
	c.handle(event{kind: evReplyURL, url: url})
	c.handle(next(t, c, evPlaying))
	if len(*got) != 1 {
		t.Fatalf("told %+v as the url's audio started, want only the streamed audio's start", *got)
	}

	c.handle(next(t, c, evPlayed))
	replyEnded(t, *got, "spoken")
}

// A streamed reply taken over by its url had audio, so a turn stopped before the url's audio came is
// still told as ended.
func TestAReplyTakenOverAndStoppedBeforeTheUrlsAudioIsToldAsEnded(t *testing.T) {
	got := told(t)
	c := streamedReply(t, got)

	url, _ := heldSpeech(t) // never released: Home Assistant still synthesizing it
	c.handle(event{kind: evReplyURL, url: url})
	settle(c, 100*time.Millisecond)
	if c.phase != phaseReplying {
		t.Fatalf("the turn is %s, want replying with the url's audio still to come", c.phase)
	}
	c.handle(event{kind: evCancel})
	replyEnded(t, *got, "canceled")
}

// A streamed reply interrupted by the wake word goes on arriving for a moment, and its run's RUN_END can
// come after the next turn has opened. Until that turn's own run starts, none of it is the new turn's:
// on the Echo Dot 5th gen a chunk of the old reply had the new turn replying before anything was said,
// and it closed, the ring dark, within 30 ms of opening.
func TestTheInterruptedRunsLastEventsAreNotTheNextTurns(t *testing.T) {
	got := told(t)
	c := streamedReply(t, got)
	c.ha.ready = func() bool { return true }
	c.ha.start = func(string) error { return nil }

	c.handle(event{kind: evStart, slot: 0, woke: true, at: time.Now()})
	if c.phase != phaseIdle || c.pending == nil {
		t.Fatalf("the interrupt left the turn %s with pending %v, want idle with the next turn held back", c.phase, c.pending)
	}
	// The stopped run closing is what the held-back turn waits for.
	c.handle(event{kind: evRunEnd})
	if c.phase != phaseListening {
		t.Fatalf("the next turn is %s after the old run closed, want listening", c.phase)
	}
	if !c.lateRun {
		t.Fatal("the next turn does not wait for its own run's start")
	}

	// What the old run still sends: the rest of its reply, its end, and its RUN_END again.
	c.handle(event{kind: evStreamAudio, audio: make([]byte, 1024)})
	c.handle(event{kind: evStreamEnd})
	c.handle(event{kind: evRunEnd})
	settle(c, 50*time.Millisecond)
	if c.phase != phaseListening {
		t.Fatalf("the old run's last events left the new turn %s, want it still listening", c.phase)
	}

	// Its own run starting, what follows is the new turn's again.
	c.handle(event{kind: evRunStart})
	if c.lateRun {
		t.Fatal("still dropping events after the turn's own run started")
	}
	c.handle(event{kind: evReplyText, text: "It's one."})
	c.handle(event{kind: evStreamAudio, audio: make([]byte, 1024)})
	if c.phase != phaseReplying {
		t.Fatalf("the new run's reply left the turn %s, want replying", c.phase)
	}
}

// A turn that waits for its own run's start and never gets one, refused by Home Assistant as another
// device's (#776), leaves nothing waiting: the next turn, on a backend with no RUN_START to come, hears
// what it is sent rather than dropping it all as the run before's and hanging.
func TestATurnRefusedBeforeItsRunStartsLeavesTheNextTurnHearing(t *testing.T) {
	got := told(t)
	c := streamedReply(t, got)
	c.ha.ready = func() bool { return true }
	c.ha.start = func(string) error { return nil }

	c.handle(event{kind: evStart, slot: 0, woke: true, at: time.Now()})
	c.handle(event{kind: evRunEnd})
	if c.phase != phaseListening || !c.lateRun {
		t.Fatalf("the next turn is %s, lateRun %v: want listening and waiting for its own run", c.phase, c.lateRun)
	}
	c.handle(event{kind: evError, code: errDuplicate, msg: "duplicate"})
	if c.phase != phaseIdle {
		t.Fatalf("the refused turn is %s, want idle", c.phase)
	}

	if err := config.Set().Brain().Set(config.Brain{Mode: config.BrainDirect, STT: "x:1", TTS: "x:1", LLM: "http://x"}); err != nil {
		t.Fatal(err)
	}
	c.handle(event{kind: evStart, slot: 0, at: time.Now()})
	if c.phase != phaseListening {
		t.Fatalf("the direct turn is %s, want listening", c.phase)
	}
	if _, ok := c.be.(*direct); !ok {
		t.Fatalf("the turn runs on %T, want the direct pipeline", c.be)
	}
	c.handle(event{kind: evHeard, text: "what time is it"})
	c.handle(event{kind: evReplyText, text: "It's one."})
	if c.shown.Reply != "It's one." || c.phase != phaseThinking {
		t.Fatalf("the direct turn's reply text was dropped (phase %s, lateRun %v)", c.phase, c.lateRun)
	}
}

// Home Assistant's chat_session follow-up waits on VoiceAssistantAnnounceFinished once a reply finishes
// playing (#830): leaving phaseReplying sends true when spoken out, false when cut short, never on a turn
// that did not speak, and never when a Home Assistant announcement preempted the reply and sends its own.
func TestLeavingPhaseReplyingSendsAnnounceFinished(t *testing.T) {
	drainOut := func(c *conversation) {
		for {
			select {
			case fn := <-c.out:
				_ = fn()
			default:
				return
			}
		}
	}

	t.Run("spoken", func(t *testing.T) {
		got := told(t)
		c := playingReply(t, got)
		var finished []bool
		c.ha.finished = func(ok bool) error { finished = append(finished, ok); return nil }
		c.be = c.ha
		c.handle(next(t, c, evPlayed))
		drainOut(c)
		if len(finished) != 1 || !finished[0] {
			t.Fatalf("spoken reply sent ReplyFinished %v, want [true]", finished)
		}
	})

	t.Run("canceled", func(t *testing.T) {
		got := told(t)
		c := playingReply(t, got)
		var finished []bool
		c.ha.finished = func(ok bool) error { finished = append(finished, ok); return nil }
		c.be = c.ha
		c.handle(event{kind: evCancel})
		drainOut(c)
		if len(finished) != 1 || finished[0] {
			t.Fatalf("canceled reply sent ReplyFinished %v, want [false]", finished)
		}
	})

	t.Run("thinking", func(t *testing.T) {
		c := thinkingTurn(t)
		var finished []bool
		c.ha.finished = func(ok bool) error { finished = append(finished, ok); return nil }
		c.be = c.ha
		c.handle(event{kind: evCancel})
		drainOut(c)
		if len(finished) != 0 {
			t.Fatalf("thinking turn sent ReplyFinished %v, want none", finished)
		}
	})

	t.Run("preempted_by_ha_announce", func(t *testing.T) {
		got := told(t)
		c := playingReply(t, got)
		doneAnnounce := make(chan bool, 4)
		c.ha.finished = func(ok bool) error {
			doneAnnounce <- ok
			return nil
		}
		c.be = c.ha
		news, release := heldSpeech(t)
		c.announce(esphome.Announce{MediaID: news})
		end := time.Now().Add(5 * time.Second)
		for c.phase != phaseIdle && time.Now().Before(end) {
			settle(c, 10*time.Millisecond)
			drainOut(c)
		}
		select {
		case ok := <-doneAnnounce:
			t.Fatalf("preempted reply sent ReplyFinished(%v) while announcement was still playing", ok)
		default:
		}
		close(release)
		select {
		case ok := <-doneAnnounce:
			if !ok {
				t.Fatalf("announcement sent AnnounceFinished(false), want true")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("announcement never sent AnnounceFinished")
		}
		drainOut(c)
		select {
		case extra := <-doneAnnounce:
			t.Fatalf("extra AnnounceFinished(%v) sent after announcement", extra)
		default:
		}
	})
}
