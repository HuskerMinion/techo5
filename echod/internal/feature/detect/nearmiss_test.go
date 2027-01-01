package detect

import (
	"testing"
	"time"
)

// fakeTimer stands in for time.AfterFunc: the test fires it, so a four second duck costs no time.
type fakeTimer struct {
	fire   func()
	resets []time.Duration
}

func (t *fakeTimer) Reset(d time.Duration) bool {
	t.resets = append(t.resets, d)
	return true
}

type deck struct {
	d       *ducker
	timer   *fakeTimer
	clock   time.Time
	ducked  []bool
	playing bool
	on      bool
	ringing bool
	hushes  int

	replying bool
	quieted  []bool
	own      float64
	scored   int
}

func newDeck() *deck {
	k := &deck{clock: time.Unix(1_000_000, 0), playing: true, on: true}
	k.d = &ducker{
		enabled:   func() bool { return k.on },
		playing:   func() bool { return k.playing },
		duck:      func(on bool) { k.ducked = append(k.ducked, on) },
		ringing:   func() bool { return k.ringing },
		hush:      func() { k.hushes++ },
		replying:  func() bool { return k.replying },
		hushReply: func(on bool) { k.quieted = append(k.quieted, on) },
		ownStop:   func() float64 { k.scored++; return k.own },
		now:       func() time.Time { return k.clock },
		after: func(_ time.Duration, f func()) interface{ Reset(time.Duration) bool } {
			k.timer = &fakeTimer{fire: f}
			return k.timer
		},
	}
	return k
}

func (k *deck) tick(d time.Duration) { k.clock = k.clock.Add(d) }

func TestNearMissDucksWhileSomethingIsPlaying(t *testing.T) {
	k := newDeck()
	k.d.heard(0, 0.7)

	if len(k.ducked) != 1 || !k.ducked[0] {
		t.Fatalf("a near miss over playback should duck once, got %v", k.ducked)
	}

	// The duck ends on its own, and the level comes back.
	k.tick(nearMissDuck)
	k.timer.fire()
	if len(k.ducked) != 2 || k.ducked[1] {
		t.Fatalf("the duck should be undone when it expires, got %v", k.ducked)
	}
}

func TestNearMissDoesNothingWithNothingPlaying(t *testing.T) {
	k := newDeck()
	k.playing = false
	k.d.heard(0, 0.9)

	if len(k.ducked) != 0 {
		t.Fatalf("nothing is playing, so nothing should be ducked, got %v", k.ducked)
	}
}

// The command words only listen over music, so a near miss of one is mostly the music, and the music
// is not held down for it.
func TestNearMissOfACommandWordDoesNotDuck(t *testing.T) {
	for _, slot := range []int{CommandSlot, VolumeUpSlot, NextSongSlot} {
		k := newDeck()
		k.d.heard(slot, 0.8)
		if len(k.ducked) != 0 {
			t.Fatalf("a near miss of the command word in slot %d ducked the music: %v", slot, k.ducked)
		}
	}
}

func TestNearMissRespectsTheSetting(t *testing.T) {
	k := newDeck()
	k.on = false
	k.d.heard(0, 0.9)

	if len(k.ducked) != 0 {
		t.Fatalf("the setting is off, so nothing should be ducked, got %v", k.ducked)
	}
}

func TestSecondNearMissExtendsRatherThanDucksAgain(t *testing.T) {
	k := newDeck()
	k.d.heard(0, 0.7)
	k.tick(time.Second)
	k.d.heard(0, 0.6)

	if len(k.ducked) != 1 {
		t.Fatalf("a near miss inside a duck should not duck again, got %v", k.ducked)
	}
	if len(k.timer.resets) != 1 || k.timer.resets[0] != nearMissDuck {
		t.Fatalf("it should push the end out by a full duck, got %v", k.timer.resets)
	}
}

func TestADuckIsFollowedByAQuietPeriod(t *testing.T) {
	k := newDeck()
	k.d.heard(0, 0.7)
	k.tick(nearMissDuck)
	k.timer.fire()

	// Straight away: still inside the quiet period.
	k.d.heard(0, 0.7)
	if len(k.ducked) != 2 {
		t.Fatalf("a near miss inside the quiet period should not duck, got %v", k.ducked)
	}

	k.tick(nearMissQuiet)
	k.d.heard(0, 0.7)
	if len(k.ducked) != 3 || !k.ducked[2] {
		t.Fatalf("after the quiet period it should duck again, got %v", k.ducked)
	}
}

// A near miss that turns into a turn still lets go of its own duck when it runs out: the turn holds
// the music down under its own name, and a near-miss duck left held would keep it down after the turn.
func TestAnExpiredDuckLetsGoDuringATurn(t *testing.T) {
	k := newDeck()
	k.d.heard(0, 0.7)

	k.tick(nearMissDuck)
	k.timer.fire()

	if len(k.ducked) != 2 || k.ducked[1] {
		t.Fatalf("the near-miss duck must be let go of when it runs out, got %v", k.ducked)
	}
}

// A "stop" that nearly fired over the device's own reply turns the reply down, and it comes back up on
// its own (#901). A faint one does too, from the ring's floor, and nothing under it.
func TestNearMissOverAReplyTurnsItDown(t *testing.T) {
	k := newDeck()
	k.playing, k.replying = false, true
	k.d.heard(StopSlot, 0.55)
	if len(k.quieted) != 1 || !k.quieted[0] {
		t.Fatalf("a near miss over a reply should turn it down once, got %v", k.quieted)
	}
	k.tick(nearMissDuck)
	k.timer.fire()
	if len(k.quieted) != 2 || k.quieted[1] {
		t.Fatalf("the reply should come back up, got %v", k.quieted)
	}

	// Not again straight away, however the room goes.
	k.tick(time.Second)
	k.d.faint(StopSlot, 0.4)
	if len(k.quieted) != 2 {
		t.Fatalf("a near miss inside the quiet time should not turn it down, got %v", k.quieted)
	}
	k.tick(nearMissQuiet)
	k.d.faint(StopSlot, ringStopFloor-0.01)
	if len(k.quieted) != 2 {
		t.Fatalf("a peak under the floor should do nothing, got %v", k.quieted)
	}
	k.d.faint(StopSlot, ringStopFloor)
	if len(k.quieted) != 3 || !k.quieted[2] {
		t.Fatalf("a faint stop over a reply should turn it down, got %v", k.quieted)
	}
}

// A near miss while the reply is down holds it down rather than starting over, and one with no reply
// playing, or of a command word, leaves the voice alone.
func TestNearMissOverAReplyHoldsAndIgnoresTheRest(t *testing.T) {
	k := newDeck()
	k.playing, k.replying = false, true
	k.d.heard(StopSlot, 0.6)
	k.tick(2 * time.Second)
	k.d.heard(StopSlot, 0.6)
	if len(k.quieted) != 1 || len(k.timer.resets) != 1 || k.timer.resets[0] != nearMissDuck {
		t.Fatalf("a second near miss should hold the reply down, got %v resets %v", k.quieted, k.timer.resets)
	}

	k = newDeck()
	k.playing = false
	k.d.heard(StopSlot, 0.6)
	k.replying = true
	k.d.heard(CommandSlot, 0.8)
	if len(k.quieted) != 0 {
		t.Fatalf("no reply, or a command word, should leave the voice alone, got %v", k.quieted)
	}
}

// A hush's timer that fired while the next near miss held the lock gets to restoreReply after that near
// miss pushed the end out or started a new hush: it must not bring the reply back up under it. The same
// goes for the music's duck.
func TestAStaleTimerDoesNotUndoANewHush(t *testing.T) {
	k := newDeck()
	k.playing, k.replying = false, true
	k.d.heard(StopSlot, 0.6)
	stale := k.timer.fire

	// The timer has fired, but before its call takes the lock a near miss starts a new hush.
	k.tick(nearMissDuck)
	k.d.heard(StopSlot, 0.6)
	k.tick(10 * time.Millisecond)
	stale()
	if n := len(k.quieted); n == 0 || !k.quieted[n-1] {
		t.Fatalf("a stale timer brought the reply back up under a live hush: %v", k.quieted)
	}
	k.tick(nearMissDuck)
	k.timer.fire()
	if n := len(k.quieted); k.quieted[n-1] {
		t.Fatalf("the hush did not end when it ran out: %v", k.quieted)
	}
	// A second call for a hush already undone does nothing.
	n := len(k.quieted)
	k.timer.fire()
	if len(k.quieted) != n {
		t.Fatalf("a hush already undone was undone again: %v", k.quieted)
	}

	k = newDeck()
	k.d.heard(0, 0.7)
	stale = k.timer.fire
	k.tick(nearMissDuck - time.Millisecond)
	k.d.heard(0, 0.7) // pushes the end out (Reset)
	k.tick(time.Millisecond)
	stale()
	if len(k.ducked) != 1 {
		t.Fatalf("a stale timer let the music up under a duck pushed out: %v", k.ducked)
	}
	k.tick(nearMissDuck)
	k.timer.fire()
	if len(k.ducked) != 2 || k.ducked[1] {
		t.Fatalf("the duck did not end when it ran out: %v", k.ducked)
	}
}

// A wake word's near miss over the device's own reply leaves the reply alone on every board: what the
// canceller leaves of the reply scores as one with a voice close to the wake word (#1116). The stop word
// still turns it down.
func TestAWakeNearMissOverAReplyLeavesItAlone(t *testing.T) {
	k := newDeck()
	k.playing, k.replying = false, true
	for _, peak := range []float64{0.5, 0.8, 0.99} {
		k.d.heard(0, peak)
	}
	if len(k.quieted) != 0 {
		t.Fatalf("a wake near miss over a reply turned it down: %v", k.quieted)
	}
	k.d.heard(StopSlot, 0.6)
	if len(k.quieted) != 1 || !k.quieted[0] {
		t.Fatalf("the stop word over a reply should still turn it down, got %v", k.quieted)
	}
}

// A near miss the device's own words make leaves the reply as loud as it was (#1219), and costs no quiet
// time: a real try right after it turns the reply down. Nothing is scored where nothing would be done.
func TestNearMissOfTheReplysOwnWordsLeavesItAlone(t *testing.T) {
	k := newDeck()
	k.playing, k.replying = false, true
	k.own = 0.82
	k.d.faint(StopSlot, 0.35)
	k.d.heard(StopSlot, 0.55)
	if len(k.quieted) != 0 || k.scored != 2 {
		t.Fatalf("the reply's own words turned it down: %v, scored %d", k.quieted, k.scored)
	}

	k.own = 0.08
	k.d.faint(StopSlot, 0.35)
	if len(k.quieted) != 1 || !k.quieted[0] {
		t.Fatalf("a try after the reply's own words should turn it down, got %v", k.quieted)
	}

	k.tick(nearMissDuck)
	k.timer.fire()
	k.scored = 0
	k.tick(time.Second)
	k.d.faint(StopSlot, 0.35)
	if k.scored != 0 {
		t.Fatal("the reply was scored inside the quiet time")
	}

	// A ring is not the device's voice: its hush never asks.
	k = newDeck()
	k.ringing, k.own = true, 0.9
	k.d.faint(StopSlot, 0.35)
	if k.hushes != 1 || k.scored != 0 {
		t.Fatalf("hushes %d, scored %d", k.hushes, k.scored)
	}
}
