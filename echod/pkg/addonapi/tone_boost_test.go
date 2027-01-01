package addonapi

import "testing"

// Filters that overlap are held to 6 dB of boost together (#927); a lone filter at the limit, filters
// far apart, and cuts that add up all pass.
func TestToneFiltersTogetherAreHeldToSixDB(t *testing.T) {
	for _, c := range []struct {
		name    string
		filters []ToneFilter
		ok      bool
	}{
		{"one at +6", []ToneFilter{{1000, 6, 1}}, true},
		{"one at +6, narrow, low", []ToneFilter{{40, 6, 8}}, true},
		{"one at +6, wide, high", []ToneFilter{{16000, 6, 0.3}}, true},
		{"two at +6 on one frequency", []ToneFilter{{1000, 6, 1}, {1000, 6, 1}}, false},
		{"five at +6 on one frequency", []ToneFilter{{1000, 6, 1}, {1000, 6, 1}, {1000, 6, 1}, {1000, 6, 1}, {1000, 6, 1}}, false},
		{"two at +3 on one frequency", []ToneFilter{{1000, 3, 1}, {1000, 3, 1}}, true},
		{"three at +6 far apart, narrow", []ToneFilter{{100, 6, 8}, {1000, 6, 8}, {10000, 6, 8}}, true},
		{"five cuts at -6 on one frequency", []ToneFilter{{500, -6, 1}, {500, -6, 1}, {500, -6, 1}, {500, -6, 1}, {500, -6, 1}}, true},
		{"three mids at +6 an octave apart, wide", []ToneFilter{{500, 6, 0.7}, {1000, 6, 0.7}, {2000, 6, 0.7}}, false},
	} {
		err := ValidToneFilters(c.filters)
		if (err == nil) != c.ok {
			db, at := ToneBoost(c.filters)
			t.Errorf("%s: err %v (boost %.2f dB at %.0f Hz), want ok %v", c.name, err, db, at, c.ok)
		}
	}
}
