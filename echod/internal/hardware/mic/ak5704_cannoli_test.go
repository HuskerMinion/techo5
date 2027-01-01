//go:build dot && cannoli && !churro && !laser

package mic

import "testing"

// At the same setting, the level of an AK5704 board is that of a TLV320ADC5140 board.
func TestTheAK5704ReadsLikeTheTLV320ADC5140(t *testing.T) {
	for _, testCase := range []struct {
		setting      int
		amp, digital uint32
	}{
		{14, 1, 150}, // Fire OS's values for the AK5704, where it sets the TLV320ADC5140 to 14 dB
		{20, 3, 150},
		{9, 0, 145},
		{0, 0, 121},
		{60, 15, 161},
	} {
		amp, digital := akmSteps(testCase.setting - akmLouderDB)
		if amp != testCase.amp || digital != testCase.digital {
			t.Errorf("%d dB: amplifier %d, digital %d; want %d, %d", testCase.setting, amp, digital, testCase.amp, testCase.digital)
		}
	}
}
