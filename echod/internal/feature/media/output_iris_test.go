//go:build dot && iris

package media

import "testing"

// The Smart Clock Essential's own EQ is always on: Bass and Treble are offered, the switch for a tuning it does
// not have is not.
func TestIrisOffersToneWithoutTheEQSwitch(t *testing.T) {
	p := Get()
	if p.EQAvailable() {
		t.Error("Speaker EQ is offered without a tuning")
	}
	if !p.ToneAvailable() || p.ToneNeedsEQ() {
		t.Error("Bass and Treble are not offered by themselves")
	}
}
