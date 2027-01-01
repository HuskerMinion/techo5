//go:build !dot && !spot && !panel

package speaker

import "testing"

// Only a Show that holds the capture node beside the stream, one on Amazon's 4.9 kernel, resets a storm.
func TestStormResetIsForShowsOn49(t *testing.T) {
	if !stormReset(cronosDRAMHold(false) != "") {
		t.Error("a Show on 4.9 does not reset a storm")
	}
	if stormReset(cronosDRAMHold(true) != "") {
		t.Error("a Show on 6.18 resets a storm")
	}
}
