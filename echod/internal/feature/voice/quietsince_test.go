package voice

import (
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

// What another package is told about when the device last spoke (QuietSince, #970) is read from
// what is safe off the loop: the ends the loop goes by, each moved on to when the room was clear.
func TestQuietSinceOffTheLoop(t *testing.T) {
	echoCancel(t, true)
	at := time.Unix(1000, 0)
	c := &conversation{now: func() time.Time { return at }}
	clear := func(ended time.Time) time.Time { return roomClearAt(ended, speaker.DefaultLatency, false) }

	if got := c.quietSinceOffLoop(); !got.IsZero() {
		t.Fatalf("a device that never spoke was quiet since %v, want zero", got)
	}

	// A reply or a failure tone that ended on the loop: the room is clear a moment after it, which is
	// still ahead of the clock at the end itself, so whoever asks then hears "still speaking".
	c.markQuiet()
	if got := c.quietSinceOffLoop(); !got.Equal(clear(c.quietSince())) || !got.After(at) {
		t.Fatalf("quiet since %v, want %v, after the end at %v", got, clear(c.quietSince()), at)
	}

	// An announcement that ended later, off the loop, is the later of the two.
	ended := at.Add(4 * time.Second)
	c.soundEnded.Store(ended.UnixNano())
	if got := c.quietSinceOffLoop(); !got.Equal(clear(ended)) || !ended.Equal(c.quietSince()) {
		t.Fatalf("quiet since %v, want %v", got, clear(ended))
	}

	// While an announcement plays, it is now.
	at = at.Add(10 * time.Second)
	c.announcing.Add(1)
	if got := c.quietSinceOffLoop(); !got.Equal(at) {
		t.Fatalf("quiet since %v while announcing, want now (%v)", got, at)
	}

	// It stops, and a look comes before anything has noted the end: this look is the end, not the
	// older one, and stays the end at the looks after it.
	c.announcing.Add(-1)
	at = at.Add(20 * time.Millisecond)
	seen := at
	if got := c.quietSinceOffLoop(); !got.Equal(clear(seen)) {
		t.Fatalf("quiet since %v at the first look after the sound, want %v", got, clear(seen))
	}
	at = at.Add(time.Second)
	if got := c.quietSinceOffLoop(); !got.Equal(clear(seen)) {
		t.Fatalf("quiet since %v a second later, want %v still", got, clear(seen))
	}

	// The loop's own note of the end, which is later, replaces it.
	c.markQuiet()
	if got := c.quietSinceOffLoop(); !got.Equal(clear(at)) {
		t.Fatalf("quiet since %v after the loop noted the end, want %v", got, clear(at))
	}
}
