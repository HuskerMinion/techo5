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

// One press has one owner: what takes it through ClaimLast is asked, and named, only when nothing on the
// device takes it. Run many times over, since the claims are asked in no set order.
func TestClaimLastStandsBackForAClaim(t *testing.T) {
	defer ClaimLast(func(e Event) string {
		if e.Name == Action && e.Kind == Tap {
			return "keys"
		}
		return ""
	})()
	tap := Event{Name: Action, Kind: Tap}
	if !Claimed(tap) || ClaimedBy(tap) != "keys" {
		t.Fatalf("alone: claimed %v by %q, want by keys", Claimed(tap), ClaimedBy(tap))
	}
	if hold := (Event{Name: Action, Kind: Hold}); Claimed(hold) || ClaimedBy(hold) != "" {
		t.Errorf("a hold nobody took: claimed %v by %q", Claimed(hold), ClaimedBy(hold))
	}

	signIn := true
	defer Claim(func(e Event) bool { return signIn && e == tap })()
	for range 50 {
		signIn = true
		c := &Controller{}
		cancel := c.Events.Listen(func(e Event) {
			signIn = false // the sign-in is done with the press; it stays the sign-in's for the others
			if !Claimed(e) || ClaimedBy(e) != "" {
				t.Fatalf("with the sign-in: claimed %v by %q, want claimed by nobody outside the device", Claimed(e), ClaimedBy(e))
			}
		})
		c.emit(Action, Tap)
		cancel()
	}
}

// Await takes nothing for itself, and is over once it is taken back.
func TestAwait(t *testing.T) {
	tap := Event{Name: Action, Kind: Tap}
	cancel := Await(func(e Event) bool { return e == tap })
	if !Awaited(tap) || Awaited(Event{Name: Action, Kind: Hold}) || Claimed(tap) {
		t.Errorf("tap awaited %v and claimed %v, want awaited only", Awaited(tap), Claimed(tap))
	}
	cancel()
	if Awaited(tap) {
		t.Error("still awaited after it was taken back")
	}
}

// A long hold goes where the hold of the same press went, whichever way the claim changed in between:
// one press is never split between the device and what is outside it.
func TestLongHoldGoesWithItsHold(t *testing.T) {
	for _, tc := range []struct{ name, hold, later string }{
		{"the device kept the hold, then the claim starts", "", "keys"},
		{"the add-on had the hold, then the claim ends", "keys", ""},
		{"the add-on had the hold, then another claims", "keys", "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner := tc.hold
			defer ClaimLast(func(e Event) string {
				if e.Name == Action {
					return owner
				}
				return ""
			})()
			c := &Controller{}
			got := map[Kind]string{}
			defer c.Events.Listen(func(e Event) {
				if Claimed(e) != (ClaimedBy(e) != "") {
					t.Errorf("%v: claimed %v by %q", e, Claimed(e), ClaimedBy(e))
				}
				got[e.Kind] = ClaimedBy(e)
			})()

			c.mark(Action, true)
			c.emit(Action, Hold)
			owner = tc.later
			c.emit(Action, LongHold)
			c.mark(Action, false)
			if got[Hold] != tc.hold || got[LongHold] != tc.hold {
				t.Errorf("hold went to %q and long hold to %q, want both %q", got[Hold], got[LongHold], tc.hold)
			}

			// The next press is decided anew.
			c.mark(Action, true)
			c.emit(Action, Hold)
			c.emit(Action, LongHold)
			c.mark(Action, false)
			if got[Hold] != tc.later || got[LongHold] != tc.later {
				t.Errorf("next press: hold went to %q and long hold to %q, want both %q", got[Hold], got[LongHold], tc.later)
			}
		})
	}
}

// A hold something on the device claimed says nothing about its long hold there: the sign-in on a Dot
// takes the hold and leaves holding on to Bluetooth pairing. Nothing outside the device gets it, though.
func TestLongHoldAfterAHoldTheDeviceClaimed(t *testing.T) {
	defer Claim(func(e Event) bool { return e == Event{Name: Action, Kind: Hold} })()
	defer ClaimLast(func(Event) string { return "keys" })()
	c := &Controller{}
	defer c.Events.Listen(func(e Event) {
		if by := ClaimedBy(e); by != "" || Claimed(e) != (e.Kind == Hold) {
			t.Errorf("%v: claimed %v by %q", e, Claimed(e), by)
		}
	})()
	c.mark(Action, true)
	c.emit(Action, Hold)
	c.emit(Action, LongHold)
	c.mark(Action, false)
}
