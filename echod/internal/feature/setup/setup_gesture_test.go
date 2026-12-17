package setup

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
)

// A device with no action button (the Echo Pop) has one gesture for it, both volume keys held: it opens
// the page while it is closed, and once the page is open it is the press that lets a waiting browser in.
func TestTheSetupHoldOpensThePageAndThenLetsABrowserIn(t *testing.T) {
	f := build()
	hold := buttons.Event{Name: buttons.SetupHold, Kind: buttons.Hold}
	f.button(hold)
	if !f.On() {
		t.Fatal("the setup hold did not open the page")
	}
	c := ask(t, f)
	if got := state(f, c); got != `{"in":false,"waiting":true}` {
		t.Fatalf("while the device waits, the poll says %s", got)
	}
	f.button(hold) // the page is open now: the same gesture is the press
	if got := state(f, c); got != `{"in":true,"waiting":false}` {
		t.Errorf("after the setup hold, the poll says %s", got)
	}
	if !f.On() {
		t.Error("the second hold closed the page")
	}
}
