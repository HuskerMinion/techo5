package voice

import (
	"testing"
	"time"
)

// What another package is told about when the device last spoke (QuietSince, #970) is read from
// what is safe off the loop, and has to agree with what the loop itself goes by.
func TestQuietSinceOffTheLoopAgreesWithTheLoop(t *testing.T) {
	at := time.Unix(1000, 0)
	c := &conversation{now: func() time.Time { return at }}

	if got := c.quietSinceOffLoop(); !got.IsZero() {
		t.Fatalf("a device that never spoke was quiet since %v, want zero", got)
	}

	// A reply or a failure tone that ended on the loop.
	c.markQuiet()
	if got := c.quietSinceOffLoop(); !got.Equal(at) || !got.Equal(c.quietSince()) {
		t.Fatalf("quiet since %v off the loop and %v on it, want %v", got, c.quietSince(), at)
	}

	// An announcement that ended later, off the loop, is the later of the two.
	ended := at.Add(4 * time.Second)
	c.soundEnded.Store(ended.UnixNano())
	if got := c.quietSinceOffLoop(); !got.Equal(ended) || !got.Equal(c.quietSince()) {
		t.Fatalf("quiet since %v off the loop and %v on it, want %v", got, c.quietSince(), ended)
	}

	// While an announcement plays, it is now.
	at = at.Add(10 * time.Second)
	c.announcing.Add(1)
	if got := c.quietSinceOffLoop(); !got.Equal(at) {
		t.Fatalf("quiet since %v while announcing, want now (%v)", got, at)
	}
}
