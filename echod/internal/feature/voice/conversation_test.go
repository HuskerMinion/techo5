package voice

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// thinkingTurn is a conversation that has stopped listening and is waiting on its answer. The loop is
// not running: the test hands it events, and settle handles what the turn posts to itself (the reply's
// errand, an announcement) as the loop would.
func thinkingTurn(t *testing.T) *conversation {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	c := newConversation(&esphome.VoiceSatellite{})
	c.claim = c.leds.Claim(led.PriorityTurn)
	t.Cleanup(func() {
		c.handle(event{kind: evCancel})
		c.claim.Release()
	})
	c.think()
	return c
}

// settle handles what the turn posts to itself for a while.
func settle(c *conversation, d time.Duration) {
	end := time.After(d)
	for {
		select {
		case e := <-c.events:
			c.handle(e)
		case <-end:
			return
		}
	}
}

// heldSpeech serves a second of silence as a whole WAVE file, once release is closed: until then it is
// Home Assistant still synthesizing it.
func heldSpeech(t *testing.T) (url string, release chan struct{}) {
	t.Helper()
	return heldSpeechAt(t, speaker.VoiceRate)
}

// heldSpeechAt is heldSpeech, a second of mono WAV at rate.
func heldSpeechAt(t *testing.T, rate int) (url string, release chan struct{}) {
	t.Helper()
	release = make(chan struct{})
	pcm := make([]byte, rate*2)
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+len(pcm)))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, binary.LittleEndian, uint32(16))
	binary.Write(&b, binary.LittleEndian, uint16(1)) // PCM
	binary.Write(&b, binary.LittleEndian, uint16(1)) // mono
	binary.Write(&b, binary.LittleEndian, uint32(rate))
	binary.Write(&b, binary.LittleEndian, uint32(rate*2))
	binary.Write(&b, binary.LittleEndian, uint16(2))
	binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(len(pcm)))
	b.Write(pcm)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(b.Bytes())
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv.URL + "/reply.wav", release
}

// Canceling a reply that is still downloading is the turn being stopped, not the url failing. The
// fetch fails with the context canceled all the same, and that was taken as Home Assistant's url being
// out of reach: the wake word moved to streamed replies for good.
func TestACanceledReplyKeepsItsDelivery(t *testing.T) {
	c := thinkingTurn(t)
	url, _ := heldSpeech(t)

	c.handle(event{kind: evReplyText, text: "It's noon."})
	c.handle(event{kind: evReplyURL, url: url})
	settle(c, 100*time.Millisecond)
	c.handle(event{kind: evCancel})
	settle(c, 300*time.Millisecond)

	if got := wakeword.Delivery(0); got != config.DeliveryWhole {
		t.Fatalf("after a cancel the wake word's delivery is %q, want %q", got, config.DeliveryWhole)
	}
}

// next waits for the turn to post an event of kind and returns it unhandled, handling the rest.
func next(t *testing.T, c *conversation, kind eventKind) event {
	t.Helper()
	end := time.After(5 * time.Second)
	for {
		select {
		case e := <-c.events:
			if e.kind == kind {
				return e
			}
			c.handle(e)
		case <-end:
			t.Fatalf("no event of kind %d arrived", kind)
		}
	}
}

// An announcement made while a turn is thinking is not the turn's answer arriving. It used to say it
// was, and the turn lost its deadline: a pipeline that then never answered left it thinking for good.
func TestAnAnnouncementKeepsTheTurnsDeadline(t *testing.T) {
	c := thinkingTurn(t)
	url, release := heldSpeech(t)
	close(release)

	c.announce(esphome.Announce{MediaID: url})
	end := time.Now().Add(5 * time.Second)
	for !c.sound.Busy() && time.Now().Before(end) {
		settle(c, 10*time.Millisecond)
	}
	for c.sound.Busy() && time.Now().Before(end) {
		settle(c, 10*time.Millisecond)
	}
	settle(c, 100*time.Millisecond)

	if c.phase != phaseThinking {
		t.Fatalf("the turn is %s, want thinking", c.phase)
	}
	if c.deadline == nil {
		t.Fatal("the announcement took the thinking turn's deadline away")
	}
}

// A reply's audio arriving is what ends the wait for it, but only that reply's. One stopped after its
// audio was queued can still have its evPlaying waiting in the loop, and handled in the next turn it
// took that turn's deadline away before any of its own answer had arrived.
func TestALatePlayingFromAStoppedReplyKeepsTheNextDeadline(t *testing.T) {
	c := thinkingTurn(t)
	first, release := heldSpeech(t)
	close(release)
	c.handle(event{kind: evReplyText, text: "It's noon."})
	c.handle(event{kind: evReplyURL, url: first})
	late := next(t, c, evPlaying)

	c.handle(event{kind: evCancel})
	c.think() // the next turn, its answer still to come
	second, release := heldSpeech(t)
	c.handle(event{kind: evReplyText, text: "It's one."})
	c.handle(event{kind: evReplyURL, url: second})

	c.handle(late)
	if c.deadline == nil {
		t.Fatal("the stopped reply's audio took the next turn's deadline away")
	}

	close(release)
	c.handle(next(t, c, evPlaying))
	if c.deadline != nil {
		t.Fatal("the reply's own audio left its deadline running")
	}
}

// An announcement cuts off a reply that is playing: it takes the speaker, and the reply is stopped.
// The turn is not left saying it is replying with nothing to say, and nothing to end it: its deadline
// went when the reply's audio arrived, and only a reply that played out ended it.
func TestAReplyCutOffByAnAnnouncementEndsTheTurn(t *testing.T) {
	c := thinkingTurn(t)
	reply, release := heldSpeech(t)
	close(release)
	c.handle(event{kind: evReplyText, text: "It's noon."})
	c.handle(event{kind: evReplyURL, url: reply})
	c.handle(next(t, c, evPlaying))
	if c.phase != phaseReplying || c.deadline != nil {
		t.Fatalf("with its audio playing the turn is %s, deadline %v", c.phase, c.deadline != nil)
	}

	news, release := heldSpeech(t)
	close(release)
	c.announce(esphome.Announce{MediaID: news})
	end := time.Now().Add(5 * time.Second)
	for c.phase != phaseIdle && time.Now().Before(end) {
		settle(c, 10*time.Millisecond)
	}
	if c.phase != phaseIdle {
		t.Fatalf("after its reply was cut off the turn is still %s", c.phase)
	}
}

// idleTurn is a conversation with no turn running, its loop not running either (as thinkingTurn).
func idleTurn(t *testing.T) *conversation {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	c := newConversation(&esphome.VoiceSatellite{})
	c.claim = c.leds.Claim(led.PriorityTurn)
	t.Cleanup(c.claim.Release)
	return c
}

// shownStates records what the screen is told until the test ends.
func shownStates(t *testing.T) *[]State {
	t.Helper()
	var got []State
	t.Cleanup(Changed.Listen(func(s State) { got = append(got, s) }))
	return &got
}

// A question from Home Assistant (start_conversation) is on the screen while it is said, as a reply
// is; it used to be only heard.
func TestAnAnnouncementThatAsksIsOnTheScreen(t *testing.T) {
	c := idleTurn(t)
	got := shownStates(t)
	url, release := heldSpeech(t)
	close(release)

	c.announce(esphome.Announce{MediaID: url, Text: "Ich habe drei Rechnungen gefunden.", StartConversation: true})
	next(t, c, evStart) // the answer's turn opens after it; not handled here

	want := State{Phase: "replying", Reply: "Ich habe drei Rechnungen gefunden."}
	if len(*got) == 0 || (*got)[0] != want {
		t.Fatalf("the screen was told %v, want %v first", *got, want)
	}
}

// An announcement that asks for nothing stays off the screen, as before.
func TestAPlainAnnouncementIsNotOnTheScreen(t *testing.T) {
	c := idleTurn(t)
	got := shownStates(t)
	url, release := heldSpeech(t)
	close(release)

	c.announce(esphome.Announce{MediaID: url, Text: "Die Waschmaschine ist fertig."})
	end := time.Now().Add(5 * time.Second)
	for !c.sound.Busy() && time.Now().Before(end) {
		settle(c, 10*time.Millisecond)
	}
	for c.sound.Busy() && time.Now().Before(end) {
		settle(c, 10*time.Millisecond)
	}
	settle(c, 100*time.Millisecond)

	for _, s := range *got {
		if s.Reply != "" {
			t.Fatalf("the screen was told %v", s)
		}
	}
}

// A question whose answer's turn cannot open (here no pipeline at all) does not stay on the screen.
func TestAQuestionWithNoTurnToAnswerItLeavesTheScreen(t *testing.T) {
	c := idleTurn(t)
	got := shownStates(t)
	url, release := heldSpeech(t)
	close(release)

	c.announce(esphome.Announce{MediaID: url, Text: "Soll das Licht aus?", StartConversation: true})
	c.turnEvent(next(t, c, evStart))

	if c.phase != phaseIdle {
		t.Skipf("a turn opened (%s); this test needs one that cannot", c.phase)
	}
	if n := len(*got); n == 0 || (*got)[n-1].Phase != "idle" {
		t.Fatalf("the screen was told %v, want it back to idle last", *got)
	}
}

// A question whose turn is only put off, here behind a mistaken turn's run still closing, stays on the
// screen until that turn opens: no flash of the idle page in between.
func TestAQuestionWaitingForItsTurnStaysOnTheScreen(t *testing.T) {
	c := idleTurn(t)
	got := shownStates(t)
	c.draining = true

	c.turnEvent(event{kind: evAnnouncing, text: "Soll das Licht aus?"})
	c.turnEvent(event{kind: evStart, slot: 0, asked: true, at: time.Now()})

	if c.pending == nil {
		t.Fatal("the turn was not put off; this test needs one that is")
	}
	if n := len(*got); n == 0 || (*got)[n-1].Phase != "replying" {
		t.Fatalf("the screen was told %v, want the question still up", *got)
	}

	// The run closes and the turn still cannot open (here, as in the test before, there is no
	// pipeline): the question goes then.
	c.startPending()
	if c.phase != phaseIdle {
		t.Skipf("a turn opened (%s); this step needs one that cannot", c.phase)
	}
	if n := len(*got); (*got)[n-1].Phase != "idle" {
		t.Fatalf("after the put-off turn could not open the screen was told %v, want it back to idle last", *got)
	}
}
