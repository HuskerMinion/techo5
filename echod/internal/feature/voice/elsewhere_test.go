package voice

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

type sent struct{ entity, url string }

// fakePlayer stands in for Home Assistant's play_media and quick waits.
func fakePlayer(t *testing.T, err error) *[]sent {
	t.Helper()
	var mu sync.Mutex
	var got []sent
	oldCall, oldMargin, oldUp := callPlayer, elsewhereMargin, playerUp
	playerUp = func(string) bool { return true }
	callPlayer = func(e, u string) error {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, sent{e, u})
		return err
	}
	elsewhereMargin = 0
	failedElsewhere.Store(false)
	t.Cleanup(func() { callPlayer, elsewhereMargin, playerUp = oldCall, oldMargin, oldUp })
	return &got
}

// A reply url goes to the chosen player as an announcement target, and the turn waits for its length
// (a second here) before it counts as played, then listens again as it does for any reply.
func TestAReplyGoesToTheChosenPlayer(t *testing.T) {
	got := fakePlayer(t, nil)
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.kitchen_dot")
	url, release := heldSpeech(t)
	close(release)

	c.handle(event{kind: evReplyText, text: "It's noon."})
	c.handle(event{kind: evReplyURL, url: url})
	start := time.Now()
	next(t, c, evPlayed)
	if time.Since(start) < 900*time.Millisecond {
		t.Errorf("the turn counted the reply heard after %v, before its second was over", time.Since(start))
	}
	if len(*got) != 1 || (*got)[0] != (sent{"media_player.kitchen_dot", url}) {
		t.Fatalf("sent %v", *got)
	}
}

// With a player chosen, a slot set to streamed replies still takes the url; the streamed copy is dropped.
func TestAStreamedSlotStillUsesTheUrlForAPlayer(t *testing.T) {
	got := fakePlayer(t, nil)
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.dot")
	if err := config.Set().Wake(0).Delivery(config.DeliveryStream); err != nil {
		t.Fatal(err)
	}
	if wakeword.Delivery(0) != config.DeliveryStream {
		t.Skip("could not set the delivery")
	}
	url, release := heldSpeech(t)
	close(release)
	c.handle(event{kind: evReplyText, text: "Hi."})
	c.handle(event{kind: evReplyURL, url: url})
	c.handle(event{kind: evStreamStart})
	c.handle(event{kind: evStreamAudio, audio: make([]byte, 640)})
	next(t, c, evPlayed)
	if len(*got) != 1 {
		t.Fatalf("sent %v", *got)
	}
}

// A player that does not take the reply is logged once and the reply plays on this device instead.
func TestAFailedPlayerFallsBackOnce(t *testing.T) {
	got := fakePlayer(t, errors.New("unavailable"))
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.dot")
	url, release := heldSpeech(t)
	close(release)
	playing := 0
	for i := 0; i < 2; i++ {
		if c.playElsewhere(t.Context(), 1, url, func() { playing++ }, false) {
			t.Fatal("a failed call counted as played elsewhere")
		}
	}
	if len(*got) != 2 || playing != 0 {
		t.Fatalf("calls %d, playing %d", len(*got), playing)
	}
	if !failedElsewhere.Load() {
		t.Error("the failure was not remembered, so it would be logged every reply")
	}
}

// A player Home Assistant reports unavailable is not called, since the call would succeed and play
// nothing: the reply plays here.
func TestAnUnavailablePlayerIsNotCalled(t *testing.T) {
	got := fakePlayer(t, nil)
	playerUp = func(string) bool { return false }
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.dot")
	url, release := heldSpeech(t)
	close(release)
	if c.playElsewhere(t.Context(), 1, url, nil, false) {
		t.Fatal("an unavailable player counted as played elsewhere")
	}
	if len(*got) != 0 {
		t.Fatalf("an unavailable player was called: %v", *got)
	}
}

// Nothing chosen, or no url (the built-in assistant and realtime voice stream), stays on the device.
func TestRepliesStayHereWithoutAPlayerOrUrl(t *testing.T) {
	got := fakePlayer(t, nil)
	c := thinkingTurn(t)
	url, release := heldSpeech(t)
	close(release)
	if c.playElsewhere(t.Context(), 1, url, nil, false) {
		t.Error("sent with no player chosen")
	}
	config.Set().Brain().SetReplyPlayer("media_player.dot")
	if c.playElsewhere(t.Context(), 1, "", nil, false) {
		t.Error("sent a stream, which has no url")
	}
	if len(*got) != 0 {
		t.Fatalf("sent %v", *got)
	}
}

// With Reply delivery set to Early, a chosen player is handed the reply's url as soon as Home Assistant
// offers it, while the agent is still writing (#707): before, the device waited for the whole reply to
// be written and downloaded, and a long answer started many seconds late. The url Home Assistant sends
// again once the reply is written is the same reply and is not sent a second time, and the turn still
// waits for the reply's length, counted from when the player was handed it, before it counts as heard.
func TestAnEarlyReplyGoesToThePlayerWhileItIsWritten(t *testing.T) {
	got := fakePlayer(t, nil)
	handed := make(chan struct{}, 4)
	fake := callPlayer
	callPlayer = func(e, u string) error {
		err := fake(e, u)
		handed <- struct{}{}
		return err
	}
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.living_room")
	if err := config.Set().Wake(0).Delivery(config.DeliveryEarly); err != nil {
		t.Fatal(err)
	}
	if wakeword.Delivery(0) != config.DeliveryEarly {
		t.Skip("could not set the delivery")
	}
	url, release := heldSpeech(t)
	c.runURL = url

	c.handle(event{kind: evEarlyReply})
	select {
	case <-handed:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the player was not handed the reply while it was still being written")
	}
	sentAt := time.Now()

	// The agent finishes: the text, the url again and the streamed copy arrive.
	c.handle(event{kind: evReplyText, text: "Here are three short poems."})
	c.handle(event{kind: evReplyURL, url: url})
	c.handle(event{kind: evStreamStart})
	c.handle(event{kind: evStreamAudio, audio: make([]byte, 640)})
	close(release)

	next(t, c, evPlayed)
	if since := time.Since(sentAt); since < 900*time.Millisecond {
		t.Errorf("the turn counted the reply heard after %v, before its second was over", since)
	}
	if len(*got) != 1 || (*got)[0] != (sent{"media_player.living_room", url}) {
		t.Fatalf("sent %v, want the reply once", *got)
	}
}

// With Early chosen but no offer from Home Assistant (an agent that does not stream its answer), a
// chosen player gets the reply once it is written, fetched whole first, as before.
func TestAnEarlySlotWithoutTheOfferSendsThePlayerTheWholeReply(t *testing.T) {
	got := fakePlayer(t, nil)
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.dot")
	if err := config.Set().Wake(0).Delivery(config.DeliveryEarly); err != nil {
		t.Fatal(err)
	}
	url, release := heldSpeech(t)
	close(release)
	c.handle(event{kind: evReplyText, text: "Hi."})
	c.handle(event{kind: evReplyURL, url: url})
	if c.reply.early {
		t.Error("a reply with no early offer was taken as early")
	}
	next(t, c, evPlayed)
	if len(*got) != 1 {
		t.Fatalf("sent %v", *got)
	}
}

// An early reply the player does not take plays on this device, as it is written, rather than not at
// all.
func TestAnEarlyReplyThePlayerRefusesPlaysHere(t *testing.T) {
	got := fakePlayer(t, errors.New("unavailable"))
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.dot")
	if err := config.Set().Wake(0).Delivery(config.DeliveryEarly); err != nil {
		t.Fatal(err)
	}
	url, release := heldSpeech(t)
	close(release)
	c.runURL = url
	c.handle(event{kind: evEarlyReply})
	if !c.reply.early {
		t.Fatal("the early offer was not taken")
	}
	next(t, c, evPlayed)
	if len(*got) != 1 {
		t.Fatalf("calls %v", *got)
	}
	if !failedElsewhere.Load() {
		t.Error("the refusal was not remembered")
	}
}

// A turn stopped while its early reply plays on another player stops it there too: the player was
// handed it as the agent began writing, and would otherwise read a long answer to the end.
func TestAStoppedEarlyReplyStopsThePlayer(t *testing.T) {
	_ = fakePlayer(t, nil)
	handed := make(chan struct{}, 4)
	fake := callPlayer
	callPlayer = func(e, u string) error {
		err := fake(e, u)
		handed <- struct{}{}
		return err
	}
	stopped := make(chan string, 4)
	oldStop := stopPlayer
	stopPlayer = func(e string) error { stopped <- e; return nil }
	t.Cleanup(func() { stopPlayer = oldStop })

	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.living_room")
	if err := config.Set().Wake(0).Delivery(config.DeliveryEarly); err != nil {
		t.Fatal(err)
	}
	if wakeword.Delivery(0) != config.DeliveryEarly {
		t.Skip("could not set the delivery")
	}
	url, release := heldSpeech(t)
	defer close(release)
	c.runURL = url

	c.handle(event{kind: evEarlyReply})
	select {
	case <-handed:
	case <-time.After(5 * time.Second):
		t.Fatal("the player was not handed the reply")
	}
	c.handle(event{kind: evCancel})
	select {
	case e := <-stopped:
		if e != "media_player.living_room" {
			t.Errorf("stopped %q", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the player was not stopped with the turn")
	}
}

// A reply made at the card's rate, as Home Assistant makes one for another player (#715, #858), is
// timed by its own rate: a second of it is a second, not three.
func TestAReplyAtTheCardsRateIsTimedByItsRate(t *testing.T) {
	for _, early := range []bool{false, true} {
		got := fakePlayer(t, nil)
		c := thinkingTurn(t)
		config.Set().Brain().SetReplyPlayer("media_player.kitchen_dot")
		if early {
			if err := config.Set().Wake(0).Delivery(config.DeliveryEarly); err != nil {
				t.Fatal(err)
			}
			if wakeword.Delivery(0) != config.DeliveryEarly {
				t.Skip("could not set the delivery")
			}
		}
		url, release := heldSpeechAt(t, speaker.Rate)
		close(release)

		start := time.Now()
		if early {
			c.runURL = url
			c.handle(event{kind: evEarlyReply})
		} else {
			c.handle(event{kind: evReplyText, text: "It's noon."})
			c.handle(event{kind: evReplyURL, url: url})
		}
		next(t, c, evPlayed)
		since := time.Since(start)
		if since < 900*time.Millisecond || since > 2*time.Second {
			t.Errorf("early %v: the turn counted the one-second reply heard after %v", early, since)
		}
		if len(*got) != 1 {
			t.Fatalf("early %v: sent %v", early, *got)
		}
	}
}

// A player that holds Home Assistant's answer until it has played the reply, as a Music Assistant
// announcement does, has taken it: the turn goes on after takenAfter and the reply is not played here
// as well (D968). A refusal that comes back at once still plays it here.
func TestAPlayerThatAnswersOnlyOncePlayedHasTakenTheReply(t *testing.T) {
	fakePlayer(t, nil)
	old := takenAfter
	takenAfter = 100 * time.Millisecond
	t.Cleanup(func() { takenAfter = old })
	callPlayer = func(string, string) error { time.Sleep(1200 * time.Millisecond); return nil } // once played
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.denon")
	url, release := heldSpeech(t)
	close(release)
	start := time.Now()
	if !c.playElsewhere(t.Context(), 1, url, nil, false) {
		t.Fatal("a player still answering after takenAfter was taken as refusing the reply")
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("the hand-over waited %v", time.Since(start))
	}

	callPlayer = func(string, string) error { return errors.New("refused") }
	failedElsewhere.Store(false)
	if c.playElsewhere(t.Context(), 2, url, nil, false) {
		t.Error("a refusal that came back at once did not play the reply here")
	}
}

// An early reply stopped while Home Assistant still holds the hand-over (a Music Assistant player answers
// only once it has played) is stopped on the player too.
func TestAnEarlyReplyStoppedDuringTheHandOverStopsThePlayer(t *testing.T) {
	fakePlayer(t, nil)
	answer := make(chan error)
	t.Cleanup(func() { close(answer) })
	callPlayer = func(string, string) error { return <-answer }
	stopped := make(chan string, 1)
	oldStop := stopPlayer
	stopPlayer = func(e string) error { stopped <- e; return nil }
	t.Cleanup(func() { stopPlayer = oldStop })
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.denon")
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if !c.playElsewhere(ctx, 1, "http://198.51.100.7/reply.flac", nil, true) {
		t.Fatal("a stopped turn played the reply here")
	}
	select {
	case e := <-stopped:
		if e != "media_player.denon" {
			t.Errorf("stopped %q", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the player was not stopped")
	}
}

// A player that refuses after the hand-over counted it as taken (an asleep one Home Assistant could not
// wake in time) still has the reply played here, while the turn waits for it.
func TestAReplyRefusedAfterTheHandOverPlaysHere(t *testing.T) {
	fakePlayer(t, nil)
	old := takenAfter
	takenAfter = 50 * time.Millisecond
	t.Cleanup(func() { takenAfter = old })
	callPlayer = func(string, string) error {
		time.Sleep(200 * time.Millisecond)
		return errors.New("media_player.cast: device not reachable")
	}
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.cast")
	url, release := heldSpeech(t)
	close(release)
	if c.playElsewhere(t.Context(), 1, url, nil, false) {
		t.Fatal("a reply the player refused late was counted as heard there")
	}
	if !failedElsewhere.Load() {
		t.Error("the late refusal was not remembered")
	}
}

// A call that runs out of time after the hand-over (a long Music Assistant announcement outlasting the
// call's 15 seconds) is not a refusal: the reply stays with the player and is not played here (D968).
func TestAReplyWhoseCallTimesOutLateStaysWithThePlayer(t *testing.T) {
	fakePlayer(t, nil)
	old := takenAfter
	takenAfter = 50 * time.Millisecond
	t.Cleanup(func() { takenAfter = old })
	callPlayer = func(string, string) error {
		time.Sleep(150 * time.Millisecond)
		return &url.Error{Op: "Post", URL: "http://198.51.100.2:8123/api/services/media_player/play_media", Err: timeoutErr{}}
	}
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.denon")
	u, release := heldSpeech(t)
	close(release)
	if !c.playElsewhere(t.Context(), 1, u, nil, false) {
		t.Fatal("a call that only timed out was taken as a refusal and the reply played here")
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "Client.Timeout exceeded while awaiting headers" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// A short reply whose player refuses only after the reply's own length is over is not counted heard
// there: the answer is waited for, and the refusal plays it here.
func TestAShortReplyRefusedAfterItsLengthPlaysHere(t *testing.T) {
	fakePlayer(t, nil)
	old := takenAfter
	takenAfter = 50 * time.Millisecond
	t.Cleanup(func() { takenAfter = old })
	callPlayer = func(string, string) error {
		time.Sleep(1500 * time.Millisecond) // past the second the reply lasts
		return errors.New("media_player.cast: device not reachable")
	}
	c := thinkingTurn(t)
	config.Set().Brain().SetReplyPlayer("media_player.cast")
	u, release := heldSpeech(t)
	close(release)
	if c.playElsewhere(t.Context(), 1, u, nil, false) {
		t.Fatal("a short reply refused after its length was counted as heard there")
	}
}

// A reply goes to another TECHO5 speaker at its own address, and to any other player through Home Assistant's
// converter. Home Assistant is asked what a player is until it has answered, and then not again.
func TestOnlyATecho5SpeakerIsSentTheReplysOwnAddress(t *testing.T) {
	old := render
	t.Cleanup(func() { render = old; knownTecho5.Clear() })
	knownTecho5.Clear()
	asked, answer, fails := 0, "yes", error(nil)
	render = func(tpl string) (string, error) {
		asked++
		if !strings.Contains(tpl, `"media_player.show"`) {
			t.Errorf("asked %s", tpl)
		}
		return answer, fails
	}
	const player, url = "media_player.show", "http://192.0.2.5:8123/api/tts_proxy/a.wav"

	fails = errors.New("no answer")
	if isTecho5(player) {
		t.Error("taken as a TECHO5 speaker with no answer")
	}
	answer, fails = "no", nil
	for range 2 {
		if isTecho5(player) {
			t.Error("taken as a TECHO5 speaker against the answer")
		}
	}
	knownTecho5.Clear()
	answer = "yes"
	for range 2 {
		if !isTecho5(player) {
			t.Error("not taken as a TECHO5 speaker")
		}
	}
	if asked != 3 {
		t.Errorf("asked %d times, want 3", asked)
	}

	if _, ok := playerCall(player, url, false)["extra"]; ok {
		t.Error("another player was sent the reply's own address")
	}
	data := playerCall(player, url, true)
	if extra, _ := data["extra"].(map[string]any); extra["bypass_proxy"] != true || data["media_content_id"] != url || data["announce"] != true {
		t.Errorf("a TECHO5 speaker was sent %v", data)
	}
}
