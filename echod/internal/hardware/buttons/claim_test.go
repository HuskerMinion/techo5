package buttons

import "testing"

// A claim takes the events it says it does, and only while it is registered.
func TestClaim(t *testing.T) {
	hold := Event{Name: Action, Kind: Hold}
	tap := Event{Name: Action, Kind: Tap}
	if Claimed(hold) {
		t.Fatal("claimed with nothing registered")
	}
	cancel := Claim(func(e Event) bool { return e == hold })
	if !Claimed(hold) || Claimed(tap) {
		t.Errorf("hold %v, tap %v", Claimed(hold), Claimed(tap))
	}
	cancel()
	if Claimed(hold) {
		t.Error("still claimed after the claim was taken back")
	}
}

// Every listener of one press gets the same answer, settled before the first of them ran, even when
// what the claim looks at changes on the way: the listener that ends a turn must not leave the one
// after it seeing the press as claimed (or the other way round).
func TestClaimSettledOncePerEvent(t *testing.T) {
	busy := true
	defer Claim(func(e Event) bool { return e.Name == Action && e.Kind == Tap && !busy })()

	c := &Controller{}
	var answers []bool
	for i := 0; i < 3; i++ {
		defer c.Events.Listen(func(e Event) {
			answers = append(answers, Claimed(e))
			busy = false // the first listener ends what made the claim stand back
		})()
	}
	c.emit(Action, Tap)
	if len(answers) != 3 {
		t.Fatalf("%d answers, want 3", len(answers))
	}
	for i, a := range answers {
		if a {
			t.Errorf("listener %d saw the press claimed, though it was not when it was sent", i)
		}
	}
	// Told afresh, the same press is now claimed.
	answers = nil
	c.mu.Lock()
	c.tapped = nil
	c.mu.Unlock()
	c.emit(Action, Tap)
	if len(answers) != 3 || !answers[0] || !answers[1] || !answers[2] {
		t.Errorf("answers %v, want the second tap claimed for every listener", answers)
	}
	// And after the controller is done telling it, nothing is left behind.
	decisions.mu.Lock()
	left := len(decisions.now)
	decisions.mu.Unlock()
	if left != 0 {
		t.Errorf("%d decisions left after the events were told", left)
	}
}
