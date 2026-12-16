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
