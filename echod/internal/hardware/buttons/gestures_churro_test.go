//go:build dot && cannoli && churro

package buttons

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)

func at(d time.Duration) time.Time { return t0.Add(d) }

func key(g *gestures, n Name, down bool, d time.Duration) {
	g.edge(Edge{Name: n, Down: down, At: at(d)})
}

func only(t *testing.T, got []Event, want Event) {
	t.Helper()
	if len(got) != 1 || got[0] != want {
		t.Fatalf("events %v, want just %v", got, want)
	}
}

func TestVolumeUpAndDownHeldThreeSecondsOpenSetup(t *testing.T) {
	var g gestures
	key(&g, VolumeUp, true, 0)
	key(&g, VolumeDown, true, 500*time.Millisecond)
	if ev := g.step(at(3400 * time.Millisecond)); len(ev) != 0 {
		t.Fatalf("reported before 3 s from the second press: %v", ev)
	}
	only(t, g.step(at(3600*time.Millisecond)), Event{Name: SetupHold, Kind: Hold})
	if ev := g.step(at(6 * time.Second)); len(ev) != 0 {
		t.Errorf("reported twice for one hold: %v", ev)
	}
	// Held on to the pairing time, with volume down let go: not Bluetooth's.
	key(&g, VolumeDown, false, 7*time.Second)
	if ev := g.step(at(9 * time.Second)); len(ev) != 0 {
		t.Errorf("a chord went on to pairing: %v", ev)
	}
}

// Volume down let go and pressed again during the same press of volume up is the same chord: no second
// report, however long the second press lasts.
func TestSetupHoldIsReportedOncePerChord(t *testing.T) {
	var g gestures
	key(&g, VolumeUp, true, 0)
	key(&g, VolumeDown, true, 0)
	only(t, g.step(at(3*time.Second)), Event{Name: SetupHold, Kind: Hold})
	key(&g, VolumeDown, false, 4*time.Second)
	key(&g, VolumeDown, true, 4100*time.Millisecond)
	if ev := g.step(at(9 * time.Second)); len(ev) != 0 {
		t.Errorf("a re-press of volume down reported again: %v", ev)
	}
	// A new press of volume up is a new chord.
	key(&g, VolumeUp, false, 10*time.Second)
	key(&g, VolumeUp, true, 11*time.Second)
	only(t, g.step(at(14*time.Second)), Event{Name: SetupHold, Kind: Hold})
}

func TestVolumeUpHeldAloneIsOnlyVolume(t *testing.T) {
	var g gestures
	key(&g, VolumeUp, true, 0)
	for _, d := range []time.Duration{3 * time.Second, 5100 * time.Millisecond, 30 * time.Second} {
		if ev := g.step(at(d)); len(ev) != 0 {
			t.Fatalf("volume up held alone reported %v at %v", ev, d)
		}
	}
}

// Volume down pressed and let go between two looks still makes the press a chord's: the looks never
// saw both down.
func TestAVolumeDownTapBetweenLooksIsNotPairing(t *testing.T) {
	var g gestures
	key(&g, VolumeUp, true, 0)
	g.step(at(1050 * time.Millisecond))
	key(&g, VolumeDown, true, 1100*time.Millisecond)
	key(&g, VolumeDown, false, 1150*time.Millisecond)
	if ev := g.step(at(6 * time.Second)); len(ev) != 0 {
		t.Errorf("paired after a volume down tap: %v", ev)
	}
}

// Volume down already down when volume up goes down is a chord from the start.
func TestVolumeDownFirstIsAChord(t *testing.T) {
	var g gestures
	key(&g, VolumeDown, true, 0)
	key(&g, VolumeUp, true, time.Second)
	if ev := g.step(at(3500 * time.Millisecond)); len(ev) != 0 {
		t.Errorf("reported 3 s from the first key, not the second: %v", ev)
	}
	only(t, g.step(at(4100*time.Millisecond)), Event{Name: SetupHold, Kind: Hold})
	key(&g, VolumeDown, false, 5*time.Second)
	if ev := g.step(at(9 * time.Second)); len(ev) != 0 {
		t.Errorf("paired: %v", ev)
	}
}

func TestTheResetIsMuteAndVolumeDown(t *testing.T) {
	if ResetKey() != Mute {
		t.Errorf("reset key %q, want mute", ResetKey())
	}
	if !Has(Mute) || !Has(VolumeDown) || Has(Action) || !Missing(Action) {
		t.Error("the Echo Pop's buttons are not mute and the two volume keys alone")
	}
}

// The gestures are not boardPoll, which would let the buttons start with no input device (Start): the
// Pop still fails to start, and is restarted, when it has none.
func TestTheGesturesDoNotLetTheButtonsStartWithNoDevices(t *testing.T) {
	if boardPoll != nil {
		t.Error("boardPoll is set: the buttons would start with no input devices")
	}
	if boardGestures == nil {
		t.Error("the gestures are not set")
	}
}

// Edges are reported once per change of a button, not per finger.
func TestEdgesAreOnePerChange(t *testing.T) {
	c := &Controller{}
	var got []Edge
	c.Edges.Listen(func(e Edge) { got = append(got, e) })
	c.mark(VolumeUp, true)
	c.mark(VolumeUp, true)
	c.mark(VolumeUp, false)
	c.mark(VolumeUp, false)
	if len(got) != 2 || !got[0].Down || got[1].Down || got[0].Name != VolumeUp {
		t.Errorf("edges %v", got)
	}
}

// Mute down at any moment of a press of volume up, or already down when it began, disqualifies the setup
// hold, and volume up alone still reports nothing.
func TestMuteDisqualifiesBothGestures(t *testing.T) {
	var g gestures
	key(&g, VolumeUp, true, 0)
	key(&g, Mute, true, time.Second)
	key(&g, Mute, false, 1100*time.Millisecond)
	if ev := g.step(at(6 * time.Second)); len(ev) != 0 {
		t.Errorf("paired with mute pressed during it: %v", ev)
	}
	key(&g, VolumeUp, false, 7*time.Second)

	key(&g, VolumeUp, true, 8*time.Second)
	key(&g, VolumeDown, true, 8*time.Second)
	key(&g, Mute, true, 9*time.Second)
	if ev := g.step(at(12 * time.Second)); len(ev) != 0 {
		t.Errorf("set up with mute pressed during it: %v", ev)
	}
	key(&g, VolumeUp, false, 13*time.Second)
	key(&g, VolumeDown, false, 13*time.Second)

	// Mute held from before the press.
	key(&g, VolumeUp, true, 14*time.Second)
	if ev := g.step(at(20 * time.Second)); len(ev) != 0 {
		t.Errorf("paired with mute held: %v", ev)
	}
	key(&g, VolumeUp, false, 21*time.Second)
	key(&g, Mute, false, 21*time.Second)
	key(&g, VolumeUp, true, 22*time.Second)
	key(&g, VolumeDown, true, 22*time.Second)
	only(t, g.step(at(25100*time.Millisecond)), Event{Name: SetupHold, Kind: Hold})
}

// Keys found down when the gestures start (a restart under a hold) never report that press, and a key an
// edge has already told of is not seeded over.
func TestARestartUnderAHoldReportsNothing(t *testing.T) {
	var g gestures
	g.seed(Edge{Name: VolumeUp, Down: true, At: at(0)})
	if ev := g.step(at(6 * time.Second)); len(ev) != 0 {
		t.Errorf("paired a press seen only from its middle: %v", ev)
	}
	key(&g, VolumeUp, false, 7*time.Second)
	key(&g, VolumeUp, true, 8*time.Second)
	key(&g, VolumeDown, true, 8*time.Second)
	only(t, g.step(at(11100*time.Millisecond)), Event{Name: SetupHold, Kind: Hold})

	var h gestures
	key(&h, VolumeUp, true, 0)
	key(&h, VolumeDown, true, 0)
	h.seed(Edge{Name: VolumeUp, Down: true, At: at(time.Second)}) // late: the edge came first
	only(t, h.step(at(3100*time.Millisecond)), Event{Name: SetupHold, Kind: Hold})

	var d gestures
	d.seed(Edge{Name: VolumeUp, Down: true, At: at(0)})
	d.seed(Edge{Name: VolumeDown, Down: true, At: at(0)})
	if ev := d.step(at(4 * time.Second)); len(ev) != 0 {
		t.Errorf("set up from a chord seen only from its middle: %v", ev)
	}
}

// Once a press is spent, the key's repeats and hold are not reported, and a new press is whole again.
func TestASpentPressReportsNoMoreRepeats(t *testing.T) {
	c := &Controller{}
	var got []Event
	c.Events.Listen(func(e Event) { got = append(got, e) })
	c.mark(VolumeUp, true)
	c.emit(VolumeUp, Repeat)
	c.Spend(VolumeUp)
	c.emit(VolumeUp, Repeat)
	c.emit(VolumeUp, Hold)
	c.emit(VolumeUp, LongHold)
	if len(got) != 1 {
		t.Fatalf("events %v, want only the repeat before the press was spent", got)
	}
	c.mark(VolumeUp, false)
	c.mark(VolumeUp, true)
	c.emit(VolumeUp, Repeat)
	if len(got) != 2 {
		t.Errorf("the next press stayed spent: %v", got)
	}
	c.Spend(VolumeDown) // not down: nothing to spend
	c.emit(VolumeDown, Repeat)
	if len(got) != 3 {
		t.Errorf("a key not down was spent: %v", got)
	}
}

func TestPopPhoneChord(t *testing.T) {
	for _, first := range []Name{VolumeUp, Mute} {
		var g gestures
		second := Mute
		if first == Mute {
			second = VolumeUp
		}
		key(&g, first, true, 0)
		key(&g, second, true, 300*time.Millisecond)
		if len(g.step(at(3299*time.Millisecond))) != 0 {
			t.Fatal("early")
		}
		only(t, g.step(at(3300*time.Millisecond)), Event{Name: PhoneHold, Kind: Hold})
		if len(g.step(at(6*time.Second))) != 0 {
			t.Fatal("repeated")
		}
	}
}
func TestPhoneChordExclusions(t *testing.T) {
	for _, third := range []bool{false, true} {
		var g gestures
		key(&g, Mute, true, 0)
		if third {
			key(&g, VolumeUp, true, 0)
			key(&g, VolumeDown, true, time.Second)
			key(&g, VolumeDown, false, 2*time.Second)
		} else {
			key(&g, VolumeUp, true, 2*time.Second)
		}
		if len(g.step(at(6*time.Second))) != 0 {
			t.Fatal("ambiguous chord")
		}
	}
}

func TestPhoneChordSuppressesVolumeRamp(t *testing.T) {
	c := &Controller{}
	var got []Event
	c.Events.Listen(func(e Event) { got = append(got, e) })
	c.mark(Mute, true)
	c.mark(VolumeUp, true)
	c.emit(VolumeUp, Tap)
	c.emit(VolumeUp, Repeat)
	if len(got) != 0 {
		t.Fatalf("volume changed during the chord: %v", got)
	}
	c.mark(VolumeUp, false)
	c.mark(Mute, false)
	c.mark(VolumeUp, true)
	c.emit(VolumeUp, Tap)
	only(t, got, Event{Name: VolumeUp, Kind: Tap})
}

func TestNoPhonePairingOnRestartOrEarlyRelease(t *testing.T) {
	var g gestures
	g.seed(Edge{Name: Mute, Down: true, At: at(0)})
	key(&g, VolumeUp, true, 100*time.Millisecond)
	if ev := g.step(at(4 * time.Second)); len(ev) != 0 {
		t.Fatalf("paired from a held key: %v", ev)
	}
	key(&g, VolumeUp, false, 5*time.Second)
	key(&g, Mute, false, 5*time.Second)
	key(&g, Mute, true, 6*time.Second)
	key(&g, VolumeUp, true, 6*time.Second)
	key(&g, Mute, false, 8999*time.Millisecond)
	if ev := g.step(at(9 * time.Second)); len(ev) != 0 {
		t.Fatalf("paired after release: %v", ev)
	}
}
