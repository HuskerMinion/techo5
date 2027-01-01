package voice

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
)

// offerTest puts the offer back as it is on a fresh start, and counts the reconnects asked for.
func offerTest(t *testing.T) *int {
	t.Helper()
	var asked int
	old := askReconnect
	askReconnect = func() { asked++ }
	streamed.Store(false)
	urlUnreachable.Store(false)
	t.Cleanup(func() {
		askReconnect = old
		streamed.Store(false)
		urlUnreachable.Store(false)
	})
	return &asked
}

// setDelivery sets slot 1's Reply delivery, or skips where it could not be.
func setDelivery(t *testing.T, how config.Delivery) {
	t.Helper()
	if err := config.Set().Wake(0).Delivery(how); err != nil {
		t.Fatal(err)
	}
	if wakeword.Delivery(0) != how {
		t.Skip("could not set the delivery")
	}
}

// The speaker flag is all that changes between the two offers: announcements, starting a conversation
// and timers stay either way.
func TestFeaturesForDropsOnlyTheSpeaker(t *testing.T) {
	if FeaturesFor(true) != Features {
		t.Errorf("streamed offers %b, want %b", FeaturesFor(true), Features)
	}
	got := FeaturesFor(false)
	if got&esphome.FeatureSpeaker != 0 {
		t.Error("the usual offer still has the speaker, so Home Assistant makes replies at 16 kHz")
	}
	if got|esphome.FeatureSpeaker != Features {
		t.Errorf("the usual offer is %b, want %b without only the speaker", got, Features)
	}
	for _, f := range []esphome.VoiceFeature{esphome.FeatureAnnounce, esphome.FeatureStartConversation, esphome.FeatureTimers} {
		if got&f == 0 {
			t.Errorf("the usual offer lost %b", f)
		}
	}
}

// Replies come by url wherever they play, so the offer has no speaker with or without a player, and a
// connection told so streams nothing (#858).
func TestOfferHasNoSpeakerWhereverRepliesPlay(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	offerTest(t)
	if Offer() != FeaturesFor(false) || streamedReplies() {
		t.Fatal("with no player the offer has the speaker")
	}
	if err := config.Set().Brain().SetReplyPlayer("media_player.kitchen"); err != nil {
		t.Fatal(err)
	}
	if Offer() != FeaturesFor(false) || streamedReplies() {
		t.Fatal("with a player the offer has the speaker")
	}
}

// A device that could not fetch a reply asks for the stream from the next connection, which is for this
// speaker only: a player chosen for replies takes the url, so the offer goes back without it.
func TestWantedFollowsThePlayerOnlyAfterAFailedUrl(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	asked := offerTest(t)
	replyURLFailed(0)
	replyURLFailed(0)
	if *asked != 1 {
		t.Fatalf("%d reconnects asked for, want 1", *asked)
	}
	if streamedReplies() {
		t.Error("the connection already served was taken as streaming before it was told")
	}
	if Offer() != Features || !streamedReplies() {
		t.Fatal("after a failed url the offer has no speaker")
	}
	if err := config.Set().Brain().SetReplyPlayer("media_player.kitchen"); err != nil {
		t.Fatal(err)
	}
	if Wanted() != FeaturesFor(false) {
		t.Error("with a player the stream is still asked for")
	}
}

// With a player chosen, a failed url asks for no reconnect: the offer would not change.
func TestAFailedUrlWithAPlayerAsksNoReconnect(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	asked := offerTest(t)
	if err := config.Set().Brain().SetReplyPlayer("media_player.kitchen"); err != nil {
		t.Fatal(err)
	}
	replyURLFailed(0)
	if *asked != 0 {
		t.Fatalf("%d reconnects asked for, want none", *asked)
	}
}

// Every Reply delivery plays the url on this device when no player is chosen: Whole file through the
// fixed cushion, Streamed and Early as it arrives through the slot's Reply buffer.
func TestEveryDeliveryPlaysTheUrlHere(t *testing.T) {
	for _, tc := range []struct {
		how   config.Delivery
		early bool
	}{
		{config.DeliveryWhole, false},
		{config.DeliveryStream, true},
		{config.DeliveryEarly, true},
	} {
		t.Run(string(tc.how), func(t *testing.T) {
			got := fakePlayer(t, nil)
			c := thinkingTurn(t)
			asked := offerTest(t)
			setDelivery(t, tc.how)
			url, release := heldSpeech(t)
			close(release)

			c.handle(event{kind: evReplyText, text: "Hi."})
			c.handle(event{kind: evReplyURL, url: url})
			if c.phase != phaseReplying || c.reply.url != url {
				t.Fatalf("the url was ignored: phase %v, reply url %q", c.phase, c.reply.url)
			}
			if c.reply.early != tc.early || (c.reply.stream != nil) != tc.early {
				t.Errorf("early %v, through the slot's buffer %v; want %v", c.reply.early, c.reply.stream != nil, tc.early)
			}
			next(t, c, evPlayed)
			if len(*got) != 0 {
				t.Fatalf("a reply with no player chosen was sent to one: %v", *got)
			}
			if urlUnreachable.Load() || *asked != 0 {
				t.Error("a reply that played asked for the stream")
			}
		})
	}
}

// Streamed with a player chosen sends the url to it, as it always has.
func TestAStreamedSlotSendsTheUrlToAPlayer(t *testing.T) {
	got := fakePlayer(t, nil)
	c := thinkingTurn(t)
	offerTest(t)
	config.Set().Brain().SetReplyPlayer("media_player.dot")
	setDelivery(t, config.DeliveryStream)
	url, release := heldSpeech(t)
	close(release)
	c.handle(event{kind: evReplyText, text: "Hi."})
	c.handle(event{kind: evReplyURL, url: url})
	if c.reply.early {
		t.Error("a reply for a player was fetched as it arrives rather than sent once written")
	}
	next(t, c, evPlayed)
	if len(*got) != 1 || (*got)[0] != (sent{"media_player.dot", url}) {
		t.Fatalf("sent %v", *got)
	}
}

// On a connection still offered the speaker (one served before an update, until it reconnects), a
// streamed slot with no player leaves the url alone and waits for the stream, as it always has.
func TestAStreamedSlotStillWaitsForTheStreamWhenOffered(t *testing.T) {
	c := thinkingTurn(t)
	offerTest(t)
	streamed.Store(true)
	setDelivery(t, config.DeliveryStream)
	url, release := heldSpeech(t)
	close(release)
	c.handle(event{kind: evReplyText, text: "Hi."})
	c.handle(event{kind: evReplyURL, url: url})
	if c.reply.url != "" {
		t.Fatalf("a streamed slot took the url %q", c.reply.url)
	}
	c.handle(event{kind: evStreamStart})
	if c.phase != phaseReplying || c.reply.stream == nil {
		t.Fatal("the stream did not claim the turn")
	}
}

// Once a url could not be fetched and the stream was offered, every slot takes the stream, whatever its
// setting: the url would fail again. Early is not fetched from the offer either.
func TestAfterAFailedUrlEverySlotTakesTheStream(t *testing.T) {
	for _, how := range []config.Delivery{config.DeliveryWhole, config.DeliveryEarly} {
		t.Run(string(how), func(t *testing.T) {
			c := thinkingTurn(t)
			offerTest(t)
			urlUnreachable.Store(true)
			streamed.Store(true)
			setDelivery(t, how)
			c.runURL = "http://198.51.100.1/early"
			c.handle(event{kind: evEarlyReply})
			c.handle(event{kind: evReplyText, text: "Hi."})
			c.handle(event{kind: evReplyURL, url: "http://198.51.100.1/reply"})
			if c.phase == phaseReplying {
				t.Fatalf("the url was taken: %q", c.reply.url)
			}
			c.handle(event{kind: evStreamStart})
			if c.phase != phaseReplying || c.reply.stream == nil || c.reply.url != "" {
				t.Fatal("the stream did not claim the turn")
			}
		})
	}
}

// A reply whose url fails before any audio asks for the stream, for Whole file and for Streamed, which
// fetch it once written. Early's fetch from the offer starts before anything is written and does not.
func TestAFailedReplyUrlAsksForTheStream(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	for _, tc := range []struct {
		how     config.Delivery
		offered bool
		want    bool
	}{
		{config.DeliveryWhole, false, true},
		{config.DeliveryStream, false, true},
		{config.DeliveryEarly, true, false},
	} {
		t.Run(string(tc.how), func(t *testing.T) {
			c := thinkingTurn(t)
			asked := offerTest(t)
			setDelivery(t, tc.how)
			if tc.offered {
				c.runURL = srv.URL + "/early"
				c.handle(event{kind: evEarlyReply})
			} else {
				c.handle(event{kind: evReplyText, text: "Hi."})
				c.handle(event{kind: evReplyURL, url: srv.URL + "/reply"})
			}
			if c.phase != phaseReplying {
				t.Fatal("the url was not fetched")
			}
			next(t, c, evPlayed)
			if urlUnreachable.Load() != tc.want || (*asked == 1) != tc.want {
				t.Errorf("asked for the stream %v (%d reconnects), want %v", urlUnreachable.Load(), *asked, tc.want)
			}
		})
	}
}
