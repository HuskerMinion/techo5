//go:build dot

package addonhost

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// On a Dot a claimed press of the action button is the add-on's, as the button event names it; the
// device keeps it while it is busy, and no other button is ever an add-on's.
func TestClaimantOnADot(t *testing.T) {
	if !buttons.Has(buttons.Action) {
		t.Skip("this board has no action button (the Echo Pop)")
	}
	deviceIdle(t)
	saved := claimedByThis
	t.Cleanup(func() { claimedByThis = saved })
	var asked string
	claimedByThis = func(_ *Host, button, press string) string {
		asked = button + " " + press
		if press == addonapi.PressPress || press == addonapi.PressDouble {
			return "keys"
		}
		return ""
	}
	if id := (*Host)(nil).claimant(buttons.Event{Name: buttons.Action, Kind: buttons.DoubleTap}); id != "keys" || asked != "action double_press" {
		t.Errorf("double tap: %q (asked %q)", id, asked)
	}
	if id := (*Host)(nil).claimant(buttons.Event{Name: buttons.Action, Kind: buttons.Hold}); id != "" {
		t.Errorf("unclaimed hold went to %q", id)
	}
	if id := (*Host)(nil).claimant(buttons.Event{Name: buttons.VolumeUp, Kind: buttons.Tap}); id != "" {
		t.Errorf("a volume key went to %q", id)
	}
	turnRunning = func() bool { return true }
	if id := (*Host)(nil).claimant(buttons.Event{Name: buttons.Action, Kind: buttons.Tap}); id != "" {
		t.Errorf("a tap during a turn went to %q; it ends the turn", id)
	}
}
