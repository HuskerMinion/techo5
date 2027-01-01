package metrics

import (
	"os"
	"path/filepath"
	"testing"
)

// iioDevice makes an IIO device directory with a name and the given attributes.
func iioDevice(t *testing.T, root, dev, name string, attrs map[string]string) {
	t.Helper()
	dir := filepath.Join(root, "sys/bus/iio/devices", dev)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"name": name + "\n"}
	for k, v := range attrs {
		files[k] = v
	}
	for k, v := range files {
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The Echo Dot 4th gen's TSL2572 (iio:device1, beside the SoC's ADC as iio:device0): lux in
// in_illuminance0_input, as the tsl2x7x driver gives it.
func TestLuxPathTSL2572(t *testing.T) {
	root := t.TempDir()
	iioDevice(t, root, "iio:device0", "11001000.adc", map[string]string{"in_voltage0_raw": "12\n"})
	iioDevice(t, root, "iio:device1", "tsl2572", map[string]string{"in_illuminance0_input": "291.371000\n"})
	r := Reader{Root: root}
	at := r.LuxPath()
	if filepath.Base(at) != "in_illuminance0_input" || filepath.Base(filepath.Dir(at)) != "iio:device1" {
		t.Fatalf("LuxPath %q, want iio:device1's in_illuminance0_input", at)
	}
	if got := r.Lux(at); !got.Known || int(got.Value) != 291 {
		t.Errorf("Lux %+v, want 291", got)
	}
}

// Another driver's in_illuminance0_input is never read: only the tsl2x7x parts are taken by name.
func TestLuxPathSkipsOtherIlluminance(t *testing.T) {
	root := t.TempDir()
	iioDevice(t, root, "iio:device0", "some-other-als", map[string]string{"in_illuminance0_input": "10\n"})
	if at := (Reader{Root: root}).LuxPath(); at != "" {
		t.Errorf("LuxPath %q, want none", at)
	}
}
