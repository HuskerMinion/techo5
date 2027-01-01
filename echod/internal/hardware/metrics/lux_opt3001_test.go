package metrics

import (
	"path/filepath"
	"testing"
)

// The Echo Spot's OPT3001 on 6.18 (iio:device1, beside the SoC's ADC as iio:device0): lux in
// in_illuminance_input, as the opt3001 driver gives it.
func TestLuxPathOPT3001(t *testing.T) {
	root := t.TempDir()
	iioDevice(t, root, "iio:device0", "11001000.adc", map[string]string{"in_voltage0_input": "12\n"})
	iioDevice(t, root, "iio:device1", "opt3001", map[string]string{
		"in_illuminance_input":            "14.120000\n",
		"in_illuminance_integration_time": "0.800000\n",
	})
	r := Reader{Root: root}
	at := r.LuxPath()
	if filepath.Base(at) != "in_illuminance_input" || filepath.Base(filepath.Dir(at)) != "iio:device1" {
		t.Fatalf("LuxPath %q, want iio:device1's in_illuminance_input", at)
	}
	if got := r.Lux(at); !got.Known || got.Value < 14.11 || got.Value > 14.13 {
		t.Errorf("Lux %+v, want 14.12", got)
	}
}

// Another driver's in_illuminance_input is never read: only the opt3001 is taken by name.
func TestLuxPathSkipsOtherIlluminanceInput(t *testing.T) {
	root := t.TempDir()
	iioDevice(t, root, "iio:device0", "some-other-als", map[string]string{"in_illuminance_input": "10\n"})
	if at := (Reader{Root: root}).LuxPath(); at != "" {
		t.Errorf("LuxPath %q, want none", at)
	}
}

// The values are made up, in the format idme holds.
func TestOPT3001MatchesAmazon(t *testing.T) {
	for _, c := range []struct {
		alscal, board string
		at300         int64
		in, want      float64
	}{
		{"00,1E\x00", "", 30000, 2.5, 25},            // 30 at 300 lux: ten times what the chip sees
		{"00,06.23", "", 6230, 1, 48},                // 300000/6230 = 48.15
		{"00,06.5", "", 6500, 6.5, 300},              // one digit is tenths
		{"00,06.05", "", 6500, 6.5, 300},             // and so is ".05", in Amazon's driver
		{"00,06.125", "", 6125, 0, 0},                // darkness
		{"00,1E", opt3001EVT + "00", 30000, 2.5, 10}, // the first test units: 25*10/23
	} {
		cal, ok := parseOPT3001Cal(c.alscal, c.board)
		if !ok || cal.at300 != c.at300 {
			t.Errorf("%q parsed %+v, %v; want %d at 300 lux", c.alscal, cal, ok, c.at300)
			continue
		}
		if got := cal.lux(c.in); got != c.want {
			t.Errorf("%q: %v at the chip = %v lux, want %v", c.alscal, c.in, got, c.want)
		}
	}
	for _, bad := range []string{"", "00", "00,", "00,zz", "00,00", "00,06.x", "00,-6"} {
		if cal, ok := parseOPT3001Cal(bad, ""); ok {
			t.Errorf("%q parsed %+v, want no calibration", bad, cal)
		}
	}
}

// Lux applies the unit's calibration to the OPT3001's file and to no other.
func TestLuxOPT3001Calibrated(t *testing.T) {
	was := opt3001Calibration
	t.Cleanup(func() { opt3001Calibration = was })
	opt3001Calibration = func() (opt3001Cal, bool) { return opt3001Cal{at300: 30000}, true }
	root := t.TempDir()
	iioDevice(t, root, "iio:device1", "opt3001", map[string]string{"in_illuminance_input": "2.500000\n"})
	r := Reader{Root: root}
	if got := r.Lux(r.LuxPath()); !got.Known || got.Value != 25 {
		t.Errorf("Lux %+v, want 25", got)
	}
	other := t.TempDir()
	iioDevice(t, other, "iio:device0", "tsl2572", map[string]string{"in_illuminance0_input": "2.5\n"})
	r = Reader{Root: other}
	if got := r.Lux(r.LuxPath()); !got.Known || got.Value != 2.5 {
		t.Errorf("another sensor: Lux %+v, want 2.5", got)
	}
}
