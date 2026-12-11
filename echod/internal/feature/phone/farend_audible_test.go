package phone

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The far end is audible here while the echo canceller runs, where its reference can be trusted to
// follow the speaker; anywhere else it always counts as audible, as before (#948).
func TestFarEndAudibleIn(t *testing.T) {
	for _, c := range []struct {
		name               string
		trusted, canceling bool
		want               bool
	}{
		{"trusted reference, canceller idle (volume 0)", true, false, false},
		{"trusted reference, canceller running", true, true, true},
		{"untrusted reference, canceller idle (Panel, Bluetooth, jack, canceller off)", false, false, true},
		{"untrusted reference, canceller running", false, true, true},
	} {
		if got := FarEndAudibleIn(c.trusted, c.canceling); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// The far end keeps a word out only while it talks, is audible here, and nobody near spoke over it.
func TestFarEndBlocks(t *testing.T) {
	for _, c := range []struct {
		name                   string
		talking, audible, near bool
		want                   bool
	}{
		{"far end quiet", false, true, false, false},
		{"far end talking and audible", true, true, false, true},
		{"far end talking, nothing of it in the room", true, false, false, false},
		{"far end talking and audible, near speech over it", true, true, true, false},
		{"far end quiet, not audible", false, false, false, false},
	} {
		if got := FarEndBlocks(c.talking, c.audible, c.near); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// A wake word during a call opens a turn while the far end talks on the network and nothing of it plays
// here: the echo canceller idle on a board whose reference follows the speaker (the Echo Dot 2 at
// volume 0 in #948). Where the reference cannot be trusted the far end keeps it out as before.
func TestWakeAllowedWithASilentSpeaker(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Home().CallWake(true); err != nil {
		t.Fatal(err)
	}
	p := Get()
	defer p.set(func(s *State) { s.Phase = Idle })
	defer farEndAt.Store(0)
	prevNear, prevAudible := nearOverEcho, farEndAudible
	defer func() { nearOverEcho, farEndAudible = prevNear, prevAudible }()
	nearOverEcho = func() bool { return false } // an idle canceller never says near (mic.Source.NearOverEcho)

	p.set(func(s *State) { s.Phase = Talking })
	farEndAt.Store(time.Now().UnixNano())
	for _, c := range []struct {
		name               string
		trusted, canceling bool
		want               bool
	}{
		{"trusted reference, canceller idle", true, false, true},
		{"trusted reference, far end in the speaker", true, true, false},
		{"untrusted reference (Panel, Bluetooth sink, canceller off), canceller idle", false, false, false},
	} {
		trusted, canceling := c.trusted, c.canceling
		farEndAudible = func() bool { return FarEndAudibleIn(trusted, canceling) }
		if got := p.WakeAllowed(); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
