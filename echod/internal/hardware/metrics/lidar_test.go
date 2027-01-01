package metrics

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTSL2540RawReadsVisibleAndIRCounts(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("sys/bus/iio/devices/iio:device0/name", "tsl2540\n")
	write("sys/bus/iio/devices/iio:device0/in_illuminance_raw", "1234\n")
	write("sys/bus/iio/devices/iio:device0/in_intensity_ir_raw", "256\n")

	r := Reader{Root: root}
	vis, ir := r.TSL2540Raw()
	if !vis.Known || vis.Value != 1234 {
		t.Errorf("visible = %+v, want 1234", vis)
	}
	if !ir.Known || ir.Value != 256 {
		t.Errorf("ir = %+v, want 256", ir)
	}
	// Mainline TSL2540 raw counts must not be picked up as a calibrated lux file.
	if p := r.LuxPath(); p != "" {
		t.Errorf("LuxPath() = %q, want empty for mainline TSL2540 raw counts", p)
	}
}

func TestI2CHwmonTempReadsByBusAddressAndDriver(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("sys/bus/i2c/devices/0-0048/hwmon/hwmon1/name", "tmp108\n")
	write("sys/bus/i2c/devices/0-0048/hwmon/hwmon1/temp1_input", "31250\n")
	write("sys/bus/i2c/devices/2-0048/hwmon/hwmon2/name", "tmp112\n")
	write("sys/bus/i2c/devices/2-0048/hwmon/hwmon2/temp1_input", "29500\n")
	write("sys/bus/i2c/devices/2-004a/hwmon/hwmon3/name", "tmp108\n")
	write("sys/bus/i2c/devices/2-004a/hwmon/hwmon3/temp1_input", "34125\n")

	r := Reader{Root: root}
	if got := r.I2CHwmonTemp("0-0048", "tmp108"); !got.Known || got.Value != 31.25 {
		t.Errorf("0-0048 tmp108 = %+v, want 31.25", got)
	}
	if got := r.I2CHwmonTemp("2-0048", "tmp112"); !got.Known || got.Value != 29.5 {
		t.Errorf("2-0048 tmp112 = %+v, want 29.5", got)
	}
	if got := r.I2CHwmonTemp("2-004a", "tmp108"); !got.Known || got.Value != 34.125 {
		t.Errorf("2-004a tmp108 = %+v, want 34.125", got)
	}
	if got := r.I2CHwmonTemp("2-0048", "tmp108"); got.Known {
		t.Errorf("wrong driver matched: %+v", got)
	}
	if got := r.I2CHwmonTemp("0-0049", "tmp108"); got.Known {
		t.Errorf("missing address matched: %+v", got)
	}
}
