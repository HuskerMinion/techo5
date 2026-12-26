package voice

import (
	"sync/atomic"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Home Assistant streams a reply over the API as well as serving its url, and stops the copy only when
// the next run starts. An early reply is heard out first: what is left of the copy belongs to no turn,
// and the follow-up after it neither plays it nor ends on its TTS_STREAM_END.
func TestTheStreamedCopyOfAnEarlyReplyStaysOutOfTheFollowUp(t *testing.T) {
	c := thinkingTurn(t)
	if err := config.Set().Wake(0).Delivery(config.DeliveryEarly); err != nil {
		t.Fatal(err)
	}
	url, release := heldSpeech(t)
	close(release)

	c.handle(event{kind: evReplyText, text: "Next question."})
	c.handle(event{kind: evReplyURL, url: url})
	c.handle(event{kind: evStreamStart})
	c.handle(next(t, c, evPlayed))

	// The follow-up, listening.
	c.enter(phaseListening)
	c.handle(event{kind: evStreamAudio, audio: make([]byte, 1024)})
	if c.phase != phaseListening {
		t.Fatalf("the last reply's streamed copy opened a reply in the follow-up: phase %s", c.phase)
	}
	c.handle(event{kind: evStreamEnd})

	// The follow-up's own streamed reply is taken again.
	c.handle(event{kind: evStreamStart})
	c.handle(event{kind: evStreamAudio, audio: make([]byte, 1024)})
	if c.phase != phaseReplying {
		t.Fatalf("the follow-up's own stream was dropped: phase %s", c.phase)
	}
}

// A piece that will never reach the reply's errand is counted as taken wherever it is dropped, or direct
// voice would hold room for it until the answer's end (#1096).
func TestADroppedPieceIsCountedAsTaken(t *testing.T) {
	var taken atomic.Int64
	piece := event{kind: evStreamAudio, audio: make([]byte, 1024), taken: &taken}
	counted := func(where string, want int64) {
		t.Helper()
		if n := taken.Swap(0); n != want {
			t.Errorf("%s: %d counted as taken, want %d", where, n, want)
		}
	}

	c := thinkingTurn(t)
	c.lateRun = true
	c.handle(piece)
	counted("the run before's", 1)
	c.lateRun = false

	c.staleStream = true
	c.handle(piece)
	counted("an early reply's copy", 1)
	c.staleStream = false

	for len(c.events) < cap(c.events) {
		c.events <- event{kind: evWatch}
	}
	c.post(piece)
	counted("no room in the conversation", 1)

	s := newStream(0, 0, 0)
	for range chunkQueue {
		if !s.send(piece.audio, 0, &taken) {
			t.Fatal("a chunk refused with room for it")
		}
	}
	counted("waiting for the errand", 0)
	if s.send(piece.audio, 0, &taken) {
		t.Error("a chunk accepted by a full queue")
	}
	s.done()
	if s.send(piece.audio, 0, &taken) {
		t.Error("a chunk accepted after the end")
	}

	idle := &conversation{}
	idle.turnEvent(piece)
	counted("no turn", 1)

	c.phase = phaseReplying
	c.reply.stream = s // ended
	c.turnEvent(piece)
	counted("after the reply's end", 1)
	c.phase = phaseThinking
	c.reply.stream = nil
}
