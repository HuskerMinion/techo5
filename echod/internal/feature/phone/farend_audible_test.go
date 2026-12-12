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

// The far end's own word, playing loudly with nothing of the room over the echo, is kept out even once
// FarEndTalking has let go (#948: ref -40 dBFS, talking false, near false, and the Dot woke); a word said
// in the room while the far end is quiet (ref -74 to -120 dBFS in the same calls) still wakes.
func TestWakeKeptOutWhileTheFarEndPlaysLoud(t *testing.T) {
	for _, c := range []struct {
		ref, tail float64
		want      bool
	}{
		{-40.1, -40.1, true},  // the far end's wake word on the Dot in #948
		{-42.1, -41, true},    // the same on another call
		{-88.5, -88.5, false}, // a word in the room on the Show, the far end quiet
		{-74.5, -71.9, false}, // the same, the far end's line noise
		{-120, -120, false},   // no reference at all
		{-120, -50, true},     // the tail still ringing with the far end
	} {
		if got := FarEndRefLoud(c.ref, c.tail); got != c.want {
			t.Errorf("FarEndRefLoud(%v, %v) = %v, want %v", c.ref, c.tail, got, c.want)
		}
	}

	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Home().CallWake(true); err != nil {
		t.Fatal(err)
	}
	p := Get()
	defer p.set(func(s *State) { s.Phase = Idle })
	farEndAt.Store(0) // the far end not talking by its own audio
	prevNear, prevAudible, prevLoud := nearOverEcho, farEndAudible, refLoud
	defer func() { nearOverEcho, farEndAudible, refLoud = prevNear, prevAudible, prevLoud }()
	farEndAudible = func() bool { return true }
	p.set(func(s *State) { s.Phase = Talking })
	for _, c := range []struct {
		name       string
		loud, near bool
		want       bool
	}{
		{"far end loud, nothing of the room", true, false, false},
		{"far end loud, a voice over it", true, true, true},
		{"far end quiet", false, false, true},
	} {
		loud, near := c.loud, c.near
		refLoud = func() bool { return loud }
		nearOverEcho = func() bool { return near }
		if got := p.WakeAllowed(); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
