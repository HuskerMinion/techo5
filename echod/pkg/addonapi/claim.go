package addonapi

import "context"

// Button claims ("claim1"): an add-on with buttons.claim takes gestures of the action button for
// itself, and the device then leaves those presses to it: no turn, no setup page, no radio, no
// Bluetooth pairing. Home Assistant's button events still report every press. A claim lasts while the
// add-on is connected and goes with its last connection, so an add-on that stops or crashes gives the
// button back. The device keeps a press that something on it is waiting for (a ringing alarm or call, a
// turn running, the setup page waiting to let a browser in), and a hold or a long hold only while Home
// Assistant is connected, since without it the hold is the way to the setup page.

// LevelClaim1 is the catalog requires level for claiming button presses (buttons.claim).
const LevelClaim1 = "claim1"

// CapButtonsClaim lets an add-on take presses of the action button for itself.
const CapButtonsClaim = "buttons.claim"

// OpButtonsClaim sets the presses an add-on claims.
const OpButtonsClaim = "buttons.claim"

// ClaimButton is the one button whose presses can be claimed. The mute is a latch only the button
// releases, and the volume keys ramp and make up combinations of their own.
const ClaimButton = ButtonAction

// ClaimPresses are the presses of ClaimButton that can be claimed, as the button event names them.
var ClaimPresses = []string{PressPress, PressDouble, PressTriple, PressHold, PressLong}

// ClaimsPerSecond and ClaimBurst bound how fast an add-on may change its claims.
const (
	ClaimsPerSecond = 2
	ClaimBurst      = 10
)

// ButtonGesture is one press of one button.
type ButtonGesture struct {
	Button string `json:"button"`
	Press  string `json:"press"`
}

// ButtonsClaim is buttons.claim's arguments and its answer: every gesture the add-on takes from now on,
// replacing what it claimed before. An empty list gives every press back.
type ButtonsClaim struct {
	Claims []ButtonGesture `json:"claims"`
}

// ValidButtonsClaim checks a buttons.claim's arguments. A long hold comes only after the same press's
// hold, which has already acted by then, so it is claimed only together with the hold. A double or triple
// press likewise comes after its first press, which would have started a turn on the device, so either is
// claimed only together with the press.
func ValidButtonsClaim(c ButtonsClaim) error {
	seen := map[ButtonGesture]bool{}
	for _, g := range c.Claims {
		if g.Button != ClaimButton {
			return bad("only the %s button's presses can be claimed, not %q", ClaimButton, g.Button)
		}
		ok := false
		for _, p := range ClaimPresses {
			ok = ok || p == g.Press
		}
		if !ok {
			return bad("press %q cannot be claimed (press, double_press, triple_press, hold or long_hold)", g.Press)
		}
		if seen[g] {
			return bad("%s %s claimed twice", g.Button, g.Press)
		}
		seen[g] = true
	}
	if seen[ButtonGesture{ClaimButton, PressLong}] && !seen[ButtonGesture{ClaimButton, PressHold}] {
		return bad("long_hold is claimed only together with hold")
	}
	for _, p := range []string{PressDouble, PressTriple} {
		if seen[ButtonGesture{ClaimButton, p}] && !seen[ButtonGesture{ClaimButton, PressPress}] {
			return bad("%s is claimed only together with press", p)
		}
	}
	return nil
}

// ClaimButtons takes the given gestures for the add-on, replacing what it claimed before (buttons.claim).
func (c *Client) ClaimButtons(ctx context.Context, gestures ...ButtonGesture) (ButtonsClaim, error) {
	var out ButtonsClaim
	if gestures == nil {
		gestures = []ButtonGesture{}
	}
	err := c.Call(ctx, OpButtonsClaim, ButtonsClaim{Claims: gestures}, &out)
	return out, err
}
