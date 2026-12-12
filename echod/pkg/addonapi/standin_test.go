package addonapi

import "testing"

func TestValidStandsIn(t *testing.T) {
	for _, ok := range [][]string{nil, {}, {StandInWeather}} {
		if err := ValidStandsIn(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range [][]string{{"clock"}, {"Weather"}, {""}, {StandInWeather, StandInWeather}} {
		if err := ValidStandsIn(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
}
