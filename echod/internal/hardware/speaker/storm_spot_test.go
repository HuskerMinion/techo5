//go:build spot

package speaker

import "testing"

// The Spot's amplifier would be on while the stream is closed, so it resets nothing on either kernel.
func TestStormResetIsNotForTheSpot(t *testing.T) {
	if stormReset(true) || stormReset(false) {
		t.Error("a Spot resets a storm")
	}
}
