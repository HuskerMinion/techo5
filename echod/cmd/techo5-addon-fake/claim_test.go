package main

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// A long hold goes where the hold before it went, as on a device: to the add-on that claimed the hold,
// whether or not it listed long_hold.
func TestTheFakesLongHoldFollowsItsHold(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	c, keys, out, done := fakeWith(t, `"buttons.claim"`, "dot")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	claim := func(presses ...string) {
		t.Helper()
		var a addonapi.ButtonsClaim
		for _, p := range presses {
			a.Claims = append(a.Claims, addonapi.ButtonGesture{Button: addonapi.ButtonAction, Press: p})
		}
		if err := c.Call(ctx, addonapi.OpButtonsClaim, a, nil); err != nil {
			t.Fatal(err)
		}
	}
	claim(addonapi.PressHold)
	_, _ = io.WriteString(keys, "button action long_hold\n")
	waitFor(t, out, "button action: long_hold, claimed by ")
	claim(addonapi.PressPress)
	_, _ = io.WriteString(keys, "button action long_hold\n")
	waitFor(t, out, "button action: long_hold\n")
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
