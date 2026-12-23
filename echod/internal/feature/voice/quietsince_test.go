package voice

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// echoCancel is a fresh configuration with echo cancellation on or off.
func echoCancel(t *testing.T, on bool) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Microphone().Cancel(on); err != nil {
		t.Fatal(err)
	}
}

// When the room is clear of the device's own speech follows the follow-up turn's rule (#960): the
// speaker's latency with echo cancellation on, no less than HardwareTail without it, the Bluetooth
// allowance on top with a sink, and in every case how far the history runs behind the room.
func TestWhenTheRoomIsClearOfTheDevicesSpeech(t *testing.T) {
	ended := time.Unix(1000, 0)
	const output = 70 * time.Millisecond // under HardwareTail, as a Show's or a Dot's is

	echoCancel(t, true)
	if got, want := roomClearAt(ended, output, false).Sub(ended), output+captureLag; got != want {
		t.Errorf("with echo cancellation: clear %v after the speech, want %v", got, want)
	}
	if got, want := roomClearAt(ended, output, true).Sub(ended), speaker.HardwareTail+followUpSinkLag+captureLag; got != want {
		t.Errorf("with echo cancellation, to a sink: clear %v after the speech, want %v", got, want)
	}

	echoCancel(t, false)
	if got, want := roomClearAt(ended, output, false).Sub(ended), speaker.HardwareTail+captureLag; got != want {
		t.Errorf("without echo cancellation: clear %v after the speech, want %v (HardwareTail's floor)", got, want)
	}
	// A latency over the floor is the latency.
	const slow = 400 * time.Millisecond
	if got, want := roomClearAt(ended, slow, false).Sub(ended), slow+captureLag; got != want {
		t.Errorf("without echo cancellation, a slow output: clear %v after the speech, want %v", got, want)
	}
	if got, want := roomClearAt(ended, output, true).Sub(ended), speaker.HardwareTail+followUpSinkLag+captureLag; got != want {
		t.Errorf("without echo cancellation, to a sink: clear %v after the speech, want %v", got, want)
	}
	// The sink's allowance is on top of whatever the same output needs without one.
	if got := roomClearAt(ended, output, true).Sub(roomClearAt(ended, output, false)); got != followUpSinkLag {
		t.Errorf("a sink adds %v, want %v", got, followUpSinkLag)
	}
}

// What another package is told about when the device last spoke (QuietSince, #970) counts a reply:
// now while it holds the speaker, and when the room was clear of it once the loop is done with it.
func TestSpokeSinceAfterAReply(t *testing.T) {
	echoCancel(t, true)
	at := time.Unix(1000, 0)
	c := &conversation{now: func() time.Time { return at }}
	clear := func(ended time.Time) time.Time { return roomClearAt(ended, speaker.DefaultLatency, false) }

	if got := c.spokeSince(); !got.IsZero() {
		t.Fatalf("a device that never spoke spoke since %v, want zero", got)
	}

	c.replyingID.Store(7) // the reply claims the speaker
	at = at.Add(2 * time.Second)
	if got := c.spokeSince(); !got.Equal(at) {
		t.Fatalf("spoke since %v while replying, want now (%v)", got, at)
	}

	// The loop is done with it: the room is clear a moment after, which is still ahead of the clock
	// at the end itself, so whoever asks then hears "still speaking".
	c.replyOver()
	if got := c.spokeSince(); !got.Equal(clear(at)) || !got.After(at) {
		t.Fatalf("spoke since %v after the reply, want %v, after its end at %v", got, clear(at), at)
	}
	// And it stays there, however much later it is asked, and whoever asked in between.
	ended := at
	at = at.Add(time.Hour)
	if got := c.spokeSince(); !got.Equal(clear(ended)) {
		t.Fatalf("spoke since %v an hour later, want %v still", got, clear(ended))
	}

	// A turn that ends with no reply on the speaker is not the end of one.
	c.replyOver()
	if got := c.spokeSince(); !got.Equal(clear(ended)) {
		t.Fatalf("spoke since %v after a turn with no reply, want %v still", got, clear(ended))
	}
}

// And it counts an announcement from Home Assistant: now while one plays or waits to be reported,
// and when the room was clear of it afterwards.
func TestSpokeSinceAfterAnAnnouncement(t *testing.T) {
	echoCancel(t, true)
	at := time.Unix(1000, 0)
	c := &conversation{now: func() time.Time { return at }}

	c.announcing.Add(1)
	if got := c.spokeSince(); !got.Equal(at) {
		t.Fatalf("spoke since %v while announcing, want now (%v)", got, at)
	}

	// As announce does it: the end is stored, and only then is the count taken down.
	ended := at.Add(3 * time.Second)
	at = ended
	c.soundEnded.Store(ended.UnixNano())
	c.announcing.Add(-1)
	if got, want := c.spokeSince(), roomClearAt(ended, speaker.DefaultLatency, false); !got.Equal(want) {
		t.Fatalf("spoke since %v after the announcement, want %v", got, want)
	}
}

// Nothing else that sounds is speech. A call ringing holds the speaker, and the failure tone and a
// sound stopped by a cancel move quietAt, which the wake word's history goes by (quietSince); none of
// them asked anybody anything, and an announcement recorded after one keeps its tone (#970).
func TestSpokeSinceIsNotMovedByOtherSounds(t *testing.T) {
	echoCancel(t, true)
	at := time.Unix(1000, 0)
	p := speaker.NewBuffered(0)
	t.Cleanup(func() { _ = p.Close() })
	c := &conversation{now: func() time.Time { return at }, speaker: p, sound: speaker.NewDriver(p)}

	// A ring: the speaker is held, by something that is not the conversation's.
	ring := c.sound.ClaimCall("ringing", func(ctx context.Context, _ *speaker.Player) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !c.sound.Busy() {
		t.Fatal("the ring does not hold the speaker")
	}
	if got := c.quietSince(); !got.Equal(at) {
		t.Fatalf("quietSince = %v while ringing, want now: the test is not ringing", got)
	}
	if got := c.spokeSince(); !got.IsZero() {
		t.Fatalf("spoke since %v while a call rings, want zero", got)
	}
	// The media player's announce takes the speaker under the same name as the voice assistant's.
	c.sound.Silence()
	<-ring.Done()
	chime := c.sound.ClaimSpeech("announce", func(ctx context.Context, _ *speaker.Player) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if got := c.spokeSince(); !got.IsZero() {
		t.Fatalf("spoke since %v while the media player announces, want zero", got)
	}
	c.sound.Silence()
	<-chime.Done()

	// The failure tone, and a sound a cancel stopped: both are quietAt, on the loop.
	c.quietAt = at
	if got := c.quietSince(); !got.Equal(at) {
		t.Fatalf("quietSince = %v after a failure tone, want %v", got, at)
	}
	at = at.Add(time.Second)
	if got := c.spokeSince(); !got.IsZero() {
		t.Fatalf("spoke since %v after a failure tone, want zero", got)
	}
}
