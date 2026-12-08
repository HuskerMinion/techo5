package addonapi

import (
	"math"
	"testing"
)

// Every valid sound.tone filter list passes ValidToneFilters, and any single out-of-range, non-finite
// or off-step value rejects the whole list (#927).
func TestValidToneFilters(t *testing.T) {
	valid := []ToneFilter{
		{FreqHz: 40, GainDB: -6, Q: 0.3},
		{FreqHz: 250, GainDB: -0.5, Q: 1.0},
		{FreqHz: 1000, GainDB: 0, Q: 1.4},
		{FreqHz: 4000, GainDB: 3.5, Q: 4.0},
		{FreqHz: 16000, GainDB: 6, Q: 8.0},
	}
	if err := ValidToneFilters(nil); err != nil {
		t.Errorf("nil filters refused: %v", err)
	}
	if err := ValidToneFilters([]ToneFilter{}); err != nil {
		t.Errorf("empty filters refused: %v", err)
	}
	if err := ValidToneFilters(valid); err != nil {
		t.Errorf("5 boundary filters refused: %v", err)
	}

	// More than 5 filters is refused as too_large.
	six := append(append([]ToneFilter(nil), valid...), ToneFilter{FreqHz: 500, GainDB: 1, Q: 1})
	if err := ValidToneFilters(six); CodeOf(err) != CodeTooLarge {
		t.Errorf("6 filters: err=%v (code %q), want %q", err, CodeOf(err), CodeTooLarge)
	}

	good := ToneFilter{FreqHz: 1000, GainDB: 1.5, Q: 1.0}
	badCases := []struct {
		name string
		f    ToneFilter
	}{
		{"freq too low", ToneFilter{FreqHz: 39.9, GainDB: 1, Q: 1}},
		{"freq zero", ToneFilter{FreqHz: 0, GainDB: 1, Q: 1}},
		{"freq too high", ToneFilter{FreqHz: 16000.1, GainDB: 1, Q: 1}},
		{"freq NaN", ToneFilter{FreqHz: math.NaN(), GainDB: 1, Q: 1}},
		{"freq Inf", ToneFilter{FreqHz: math.Inf(1), GainDB: 1, Q: 1}},
		{"gain too low", ToneFilter{FreqHz: 1000, GainDB: -6.5, Q: 1}},
		{"gain too high", ToneFilter{FreqHz: 1000, GainDB: 6.5, Q: 1}},
		{"gain not 0.5 step (0.25)", ToneFilter{FreqHz: 1000, GainDB: 0.25, Q: 1}},
		{"gain not 0.5 step (-1.1)", ToneFilter{FreqHz: 1000, GainDB: -1.1, Q: 1}},
		{"gain NaN", ToneFilter{FreqHz: 1000, GainDB: math.NaN(), Q: 1}},
		{"gain Inf", ToneFilter{FreqHz: 1000, GainDB: math.Inf(-1), Q: 1}},
		{"q too low", ToneFilter{FreqHz: 1000, GainDB: 1, Q: 0.29}},
		{"q zero", ToneFilter{FreqHz: 1000, GainDB: 1, Q: 0}},
		{"q too high", ToneFilter{FreqHz: 1000, GainDB: 1, Q: 8.01}},
		{"q NaN", ToneFilter{FreqHz: 1000, GainDB: 1, Q: math.NaN()}},
		{"q Inf", ToneFilter{FreqHz: 1000, GainDB: 1, Q: math.Inf(1)}},
	}
	for _, tc := range badCases {
		// Place the bad filter after a good one to ensure the whole list is rejected.
		err := ValidToneFilters([]ToneFilter{good, tc.f})
		if CodeOf(err) != CodeBadRequest {
			t.Errorf("%s: err=%v (code %q), want %q", tc.name, err, CodeOf(err), CodeBadRequest)
		}
	}
}
