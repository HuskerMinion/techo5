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
