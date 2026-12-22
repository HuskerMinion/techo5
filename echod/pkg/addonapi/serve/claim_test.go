package serve

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

var (
	singlePress = addonapi.ButtonGesture{Button: addonapi.ButtonAction, Press: addonapi.PressPress}
	doublePress = addonapi.ButtonGesture{Button: addonapi.ButtonAction, Press: addonapi.PressDouble}
)

// openOther opens a second add-on beside the rig's and dials it.
func openOther(t *testing.T, r *rig, id string, caps ...string) *addonapi.Client {
	t.Helper()
	path, err := r.s.Open(Grant{ID: id, UID: uint32(os.Getuid()), Caps: caps})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.s.Close(id) })
	c, err := addonapi.Dial(ctx(t), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// A claim needs its capability, takes exactly the list it is given, and an empty list gives every press
// back.
func TestButtonsClaim(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapTimers))
	c := r.dial()
	if _, err := c.ClaimButtons(ctx(t), singlePress); code(err) != addonapi.CodeDenied {
		t.Fatalf("without buttons.claim: %v, want denied", err)
	}

	r = newRig(t, voiceGrant(addonapi.CapButtonsClaim))
	c = r.dial()
	got, err := c.ClaimButtons(ctx(t), singlePress, doublePress)
	if err != nil || len(got.Claims) != 2 {
		t.Fatalf("claim: %+v %v", got, err)
	}
	if id := r.s.ClaimedBy(addonapi.ButtonAction, addonapi.PressPress); id != "meals" {
		t.Errorf("press claimed by %q, want meals", id)
	}
	if id := r.s.ClaimedBy(addonapi.ButtonAction, addonapi.PressHold); id != "" {
		t.Errorf("hold claimed by %q, want nobody", id)
	}
	// A new list replaces the old one.
	if _, err := c.ClaimButtons(ctx(t), singlePress); err != nil {
		t.Fatal(err)
	}
	if id := r.s.ClaimedBy(addonapi.ButtonAction, addonapi.PressDouble); id != "" {
		t.Errorf("double press still claimed by %q after a list without it", id)
	}
	got, err = c.ClaimButtons(ctx(t))
	if err != nil || got.Claims == nil || len(got.Claims) != 0 || r.s.AnyClaims() {
		t.Errorf("empty list: %+v %v, any claims %v", got, err, r.s.AnyClaims())
	}
}

// Only the action button's presses can be claimed, each once, a long hold only with its hold, and a double
// or triple press only with the press each of them starts with.
func TestButtonsClaimRefusesBadRequests(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapButtonsClaim))
	c := r.dial()
	for name, gs := range map[string][]addonapi.ButtonGesture{
		"the mute":           {{Button: addonapi.ButtonMute, Press: addonapi.PressPress}},
		"a volume key":       {{Button: addonapi.ButtonVolumeUp, Press: addonapi.PressPress}},
		"an unknown press":   {{Button: addonapi.ButtonAction, Press: "quadruple_press"}},
		"twice":              {singlePress, singlePress},
		"long hold, no hold": {{Button: addonapi.ButtonAction, Press: addonapi.PressLong}},
		"double, no press":   {doublePress},
		"triple, no press":   {{Button: addonapi.ButtonAction, Press: addonapi.PressTriple}},
		"both, no press":     {doublePress, {Button: addonapi.ButtonAction, Press: addonapi.PressTriple}},
	} {
		if _, err := c.ClaimButtons(ctx(t), gs...); code(err) != addonapi.CodeBadRequest {
			t.Errorf("%s: %v, want bad_request", name, err)
		}
	}
	if r.s.AnyClaims() {
		t.Error("a refused claim took something")
	}
	if _, err := c.ClaimButtons(ctx(t), addonapi.ButtonGesture{Button: addonapi.ButtonAction, Press: addonapi.PressHold},
		addonapi.ButtonGesture{Button: addonapi.ButtonAction, Press: addonapi.PressLong}); err != nil {
		t.Errorf("hold and long hold together: %v", err)
	}
	if _, err := c.ClaimButtons(ctx(t), singlePress, addonapi.ButtonGesture{Button: addonapi.ButtonAction, Press: addonapi.PressTriple}); err != nil {
		t.Errorf("press and triple press together: %v", err)
	}
}

// A press another add-on claimed is busy, and the first keeps it.
func TestButtonsClaimIsOneAddonsAtATime(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapButtonsClaim))
	c := r.dial()
	if _, err := c.ClaimButtons(ctx(t), singlePress); err != nil {
		t.Fatal(err)
	}
	other := openOther(t, r, "other", addonapi.CapButtonsClaim)
	if _, err := other.ClaimButtons(ctx(t), doublePress, singlePress); code(err) != addonapi.CodeBusy {
		t.Fatalf("second claim: %v, want busy", err)
	}
	if id := r.s.ClaimedBy(addonapi.ButtonAction, addonapi.PressPress); id != "meals" {
		t.Errorf("press claimed by %q, want meals", id)
	}
	if id := r.s.ClaimedBy(addonapi.ButtonAction, addonapi.PressDouble); id != "" {
		t.Errorf("a refused claim took the double press for %q", id)
	}
}

// An add-on that goes gives its claims back: the button is the device's again.
func TestButtonsClaimGoesWithTheConnection(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapButtonsClaim))
	c := r.dial()
	if _, err := c.ClaimButtons(ctx(t), singlePress); err != nil {
		t.Fatal(err)
	}
	c.Close()
	eventually(t, "the claim to go with the connection", func() bool {
		return r.s.ClaimedBy(addonapi.ButtonAction, addonapi.PressPress) == "" && !r.s.AnyClaims()
	})

	c = r.dial()
	if _, err := c.ClaimButtons(ctx(t), singlePress); err != nil {
		t.Fatal(err)
	}
	r.s.Close("meals")
	if id := r.s.ClaimedBy(addonapi.ButtonAction, addonapi.PressPress); id != "" {
		t.Errorf("press still claimed by %q after the add-on stopped", id)
	}
}

// theConn is the one connection the rig's add-on has now.
func theConn(t *testing.T, r *rig) *conn {
	t.Helper()
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	conns := r.s.addons["meals"].conns
	if len(conns) != 1 {
		t.Fatalf("%d connections, want 1", len(conns))
	}
	for c := range conns {
		return c
	}
	return nil
}

// A claim handled just after its connection closed takes nothing: there is no close left to clear it, and
// it would keep the press from every other add-on.
func TestButtonsClaimAfterTheConnectionClosed(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapButtonsClaim))
	r.dial()
	c := theConn(t, r)
	c.close()
	b, err := json.Marshal(addonapi.ButtonsClaim{Claims: []addonapi.ButtonGesture{singlePress}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.claimOp(c, addonapi.Request{Op: addonapi.OpButtonsClaim, Args: b}); code(err) != addonapi.CodeUnavailable {
		t.Errorf("claim on a closed connection: %v, want unavailable", err)
	}
	if r.s.AnyClaims() {
		t.Error("the claim outlived its connection")
	}
	other := openOther(t, r, "other", addonapi.CapButtonsClaim)
	if _, err := other.ClaimButtons(ctx(t), singlePress); err != nil {
		t.Errorf("another add-on's claim: %v", err)
	}
}

// A close still letting go of what its connection held leaves alone the claims the add-on has made on a
// new connection meanwhile.
func TestSlowCloseKeepsTheNewConnectionsClaims(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapButtonsClaim, addonapi.CapKeepAwake))
	first := r.dial()
	if _, err := first.HoldAwake(ctx(t), time.Minute); err != nil {
		t.Fatal(err)
	}
	old := theConn(t, r)
	// The close lets the screen go through the device, which is made to take its time.
	r.d.mu.Lock()
	closed := make(chan struct{})
	go func() { defer close(closed); old.close() }()
	eventually(t, "the old connection to be out", func() bool {
		r.s.mu.Lock()
		defer r.s.mu.Unlock()
		return len(r.s.addons["meals"].conns) == 0
	})
	var err error
	func() {
		defer r.d.mu.Unlock()
		_, err = r.dial().ClaimButtons(ctx(t), singlePress)
	}()
	if err != nil {
		t.Fatal(err)
	}
	<-closed
	if id := r.s.ClaimedBy(addonapi.ButtonAction, addonapi.PressPress); id != "meals" {
		t.Errorf("press claimed by %q after the old connection's close was done, want meals", id)
	}
}

// The add-on a press was left to hears it as claimed, even without buttons; one granted buttons hears it
// as an ordinary press.
func TestClaimedPressIsTold(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapButtonsClaim))
	c := r.dial()
	watcher := openOther(t, r, "watcher", addonapi.CapButtons)
	if _, err := c.ClaimButtons(ctx(t), singlePress); err != nil {
		t.Fatal(err)
	}
	r.s.Button(addonapi.ButtonEvent{Button: addonapi.ButtonAction, Press: addonapi.PressPress}, "meals")
	var b addonapi.ButtonEvent
	if err := nextEvent(t, c, addonapi.EventButton).Decode(&b); err != nil || !b.Claimed || b.Press != addonapi.PressPress {
		t.Errorf("claimant: %+v %v", b, err)
	}
	b = addonapi.ButtonEvent{}
	if err := nextEvent(t, watcher, addonapi.EventButton).Decode(&b); err != nil || b.Claimed {
		t.Errorf("watcher: %+v %v", b, err)
	}
	// A press it did not claim reaches the claimant only if it was granted buttons: it was not.
	r.s.Button(addonapi.ButtonEvent{Button: addonapi.ButtonAction, Press: addonapi.PressHold}, "")
	noEvent(t, c, addonapi.EventButton, 30*time.Millisecond)
}
