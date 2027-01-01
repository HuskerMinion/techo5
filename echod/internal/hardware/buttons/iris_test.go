//go:build dot && iris

package buttons

import "testing"

// All four buttons are listed, or Home Assistant has no events for the one left out and the setup page
// asks for another; and none resets the clock with volume down.
func TestTheIrisListsItsButtons(t *testing.T) {
	for _, b := range irisButtons {
		if !Has(b.name) {
			t.Errorf("%s is not listed", b.name)
		}
	}
	if Has(ResetKey()) {
		t.Errorf("%s and volume down would reset the clock", ResetKey())
	}
}
