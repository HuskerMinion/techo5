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

func TestVolumeUpHeldFiveSecondsPairs(t *testing.T) {
	var g gestures
	key(&g, VolumeUp, true, 0)
	if ev := g.step(at(4900 * time.Millisecond)); len(ev) != 0 {
		t.Fatalf("reported early: %v", ev)
	}
	only(t, g.step(at(5100*time.Millisecond)), Event{Name: PairHold, Kind: LongHold})
	if ev := g.step(at(8 * time.Second)); len(ev) != 0 {
		t.Errorf("reported twice: %v", ev)
	}
	// Volume down pressed after the pairing hold fired does not make it a setup hold as well.
	key(&g, VolumeDown, true, 9*time.Second)
	if ev := g.step(at(13 * time.Second)); len(ev) != 0 {
		t.Errorf("a pairing hold went on to the setup page: %v", ev)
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

// Mute down at any moment of a press of volume up, or already down when it began, makes it neither
// gesture's.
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
	only(t, g.step(at(27*time.Second)), Event{Name: PairHold, Kind: LongHold})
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
	only(t, g.step(at(13*time.Second)), Event{Name: PairHold, Kind: LongHold})

	var h gestures
	key(&h, VolumeUp, true, 0)
	h.seed(Edge{Name: VolumeUp, Down: true, At: at(time.Second)}) // late: the edge came first
	only(t, h.step(at(5*time.Second)), Event{Name: PairHold, Kind: LongHold})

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
