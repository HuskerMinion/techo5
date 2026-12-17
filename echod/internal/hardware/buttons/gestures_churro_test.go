//go:build dot && cannoli && churro

package buttons

import (
	"testing"
	"time"
)

func TestVolumeUpAndDownHeldThreeSecondsOpenSetup(t *testing.T) {
	var g gestures
	t0 := time.Now()
	up, down := t0, t0.Add(500*time.Millisecond)
	if ev := g.step(t0.Add(3400*time.Millisecond), true, up, true, down); len(ev) != 0 {
		t.Fatalf("reported before 3 s from the second press: %v", ev)
	}
	ev := g.step(t0.Add(3600*time.Millisecond), true, up, true, down)
	if len(ev) != 1 || ev[0] != (Event{Name: SetupHold, Kind: Hold}) {
		t.Fatalf("events %v, want one setup hold", ev)
	}
	if ev := g.step(t0.Add(6*time.Second), true, up, true, down); len(ev) != 0 {
		t.Errorf("reported twice for one hold: %v", ev)
	}
	// Past 5 seconds with volume down let go and volume up still held is not Bluetooth's.
	if ev := g.step(t0.Add(9*time.Second), true, up, false, down); len(ev) != 0 {
		t.Errorf("a combination went on to pairing: %v", ev)
	}
	// Let go, the next hold is reported again.
	g.step(t0.Add(10*time.Second), false, up, false, down)
	up2 := t0.Add(11 * time.Second)
	if ev := g.step(up2.Add(setupHoldFor), true, up2, true, up2); len(ev) != 1 {
		t.Errorf("a second hold gave %v", ev)
	}
}

func TestVolumeUpHeldFiveSecondsPairs(t *testing.T) {
	var g gestures
	t0 := time.Now()
	earlier := t0.Add(-time.Hour) // volume down was last down long before
	if ev := g.step(t0.Add(4900*time.Millisecond), true, t0, false, earlier); len(ev) != 0 {
		t.Fatalf("reported early: %v", ev)
	}
	ev := g.step(t0.Add(5100*time.Millisecond), true, t0, false, earlier)
	if len(ev) != 1 || ev[0] != (Event{Name: PairHold, Kind: LongHold}) {
		t.Fatalf("events %v, want one pairing hold", ev)
	}
	if ev := g.step(t0.Add(8*time.Second), true, t0, false, earlier); len(ev) != 0 {
		t.Errorf("reported twice: %v", ev)
	}
}

// Volume down pressed and let go during volume up's hold makes it the setup page's.
func TestVolumeUpAfterAVolumeDownTapDoesNotPair(t *testing.T) {
	var g gestures
	t0 := time.Now()
	tapped := t0.Add(time.Second)
	g.step(t0.Add(1100*time.Millisecond), true, t0, true, tapped)
	if ev := g.step(t0.Add(6*time.Second), true, t0, false, tapped); len(ev) != 0 {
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
