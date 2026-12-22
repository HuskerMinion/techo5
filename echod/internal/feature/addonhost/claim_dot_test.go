//go:build dot

package addonhost

import (
	"context"
	"slices"
	"testing"
	"time"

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

// A press the sign-in on a Dot took is told to the add-on that claimed it as an ordinary one: only a press
// left to the add-on is "claimed".
func TestASignInsPressIsNotToldAsClaimed(t *testing.T) {
	if !buttons.Has(buttons.Action) {
		t.Skip("this board has no action button (the Echo Pop)")
	}
	deviceIdle(t)
	r := newHostRig(t)
	r.g.Man.Capabilities = append(slices.Clone(r.g.Man.Capabilities), addonapi.CapButtonsClaim, addonapi.CapButtons)
	r.g.Agreed.Capabilities = r.g.Man.Capabilities
	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.ClaimButtons(ctx, addonapi.ButtonGesture{Button: addonapi.ButtonAction, Press: addonapi.PressPress}); err != nil {
		t.Fatal(err)
	}
	defer buttons.ClaimLast(r.h.addonClaimed)()
	tap := buttons.Event{Name: buttons.Action, Kind: buttons.Tap}
	told := func() addonapi.ButtonEvent {
		t.Helper()
		r.h.buttonReport(tap)
		for {
			select {
			case ev := <-c.Events():
				if ev.Event != addonapi.EventButton {
					continue
				}
				var b addonapi.ButtonEvent
				if err := ev.Decode(&b); err != nil {
					t.Fatal(err)
				}
				return b
			case <-ctx.Done():
				t.Fatal("no button event")
			}
		}
	}
	if b := told(); !b.Claimed {
		t.Errorf("its own press: %+v, want claimed", b)
	}
	defer buttons.Claim(func(e buttons.Event) bool { return e == tap })()
	if b := told(); b.Claimed || b.Press != addonapi.PressPress {
		t.Errorf("the sign-in's press: %+v, want an ordinary press", b)
	}
}
