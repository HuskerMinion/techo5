//go:build iris

package clockdisplay

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The unit chosen on the clock is kept to; with none chosen, Home Assistant's is shown.
func TestIrisTemp(t *testing.T) {
	for _, c := range []struct {
		temp, unit, chosen string
		degrees            int
		celsius, ok        bool
	}{
		{"21.4°", "°C", "", 21, true, true},
		{"-3.6°", "°C", "", -4, true, true},
		{"70°", "°F", "", 70, false, true},
		{"20°", "°C", config.UnitsF, 68, false, true},
		{"68°", "°F", config.UnitsC, 20, true, true},
		{"12°", "", config.UnitsC, 12, true, true}, // the device's own weather, in the unit chosen
		{"54°", "", config.UnitsF, 54, false, true},
		{"", "°C", "", 0, false, false},
		{"warm", "°C", "", 0, false, false},
	} {
		degrees, celsius, ok := irisTemp(c.temp, c.unit, config.Home{Units: c.chosen})
		if degrees != c.degrees || celsius != c.celsius || ok != c.ok {
			t.Errorf("irisTemp(%q, %q) with %q chosen = %d, %v, %v; want %d, %v, %v",
				c.temp, c.unit, c.chosen, degrees, celsius, ok, c.degrees, c.celsius, c.ok)
		}
	}
}

func TestIrisHumidity(t *testing.T) {
	for in, want := range map[string]string{"": "", "7%": "7", "64%": "64", "99%": "99", "100%": "99"} {
		if got := irisHumidity(in); got != want {
			t.Errorf("irisHumidity(%q) = %q, want %q", in, got, want)
		}
	}
}
