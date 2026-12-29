//go:build dot && lidar

package diag

import (
	"os"
	"path/filepath"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

func TestLidarSensorsExposeRawLightAndThreeTemperatures(t *testing.T) {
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
	write("sys/bus/iio/devices/iio:device0/in_illuminance_raw", "432\n")
	write("sys/bus/iio/devices/iio:device0/in_intensity_ir_raw", "89\n")
	write("sys/bus/i2c/devices/0-0048/hwmon/hwmon1/name", "tmp108\n")
	write("sys/bus/i2c/devices/0-0048/hwmon/hwmon1/temp1_input", "30500\n")
	write("sys/bus/i2c/devices/2-0048/hwmon/hwmon2/name", "tmp112\n")
	write("sys/bus/i2c/devices/2-0048/hwmon/hwmon2/temp1_input", "28200\n")
	write("sys/bus/i2c/devices/2-004a/hwmon/hwmon3/name", "tmp108\n")
	write("sys/bus/i2c/devices/2-004a/hwmon/hwmon3/temp1_input", "33700\n")

	s := newLidarSensors(metrics.Reader{Root: root})
	es := s.entities()
	if len(es) != 5 {
		t.Fatalf("entities = %d, want 5", len(es))
	}
	// Raw light entities must not advertise lux or illuminance.
	for _, light := range []*esphome.Sensor{s.visible, s.ir} {
		if light.Unit != "" || light.DeviceClass != "" {
			t.Errorf("%s advertised Unit=%q DeviceClass=%q, want raw counts", light.ObjectID, light.Unit, light.DeviceClass)
		}
	}

	if !s.light() {
		t.Error("the first counts were not sent")
	}
	s.sampleTemps()
	if got := s.visible.Get(); got != 432 {
		t.Errorf("visible = %v, want 432", got)
	}
	if got := s.ir.Get(); got != 89 {
		t.Errorf("ir = %v, want 89", got)
	}
	wantTemps := []float32{30.5, 28.2, 33.7}
	for i, want := range wantTemps {
		if got := s.temps[i].sensor.Get(); got != want {
			t.Errorf("temp[%d] (%s) = %v, want %v", i, s.temps[i].addr, got, want)
		}
	}

	for _, tc := range s.temps {
		if !tc.sensor.DisabledByDefault {
			t.Errorf("%s is on by default, unlike the other Dots' board temperature", tc.sensor.ObjectID)
		}
	}

	// Counts that waver are not sent, and what is sent is measured against what was sent last.
	write("sys/bus/iio/devices/iio:device0/in_illuminance_raw", "440\n")
	write("sys/bus/iio/devices/iio:device0/in_intensity_ir_raw", "92\n")
	if s.light() || s.visible.Get() != 432 || s.ir.Get() != 89 {
		t.Errorf("a waver was sent: %v, %v", s.visible.Get(), s.ir.Get())
	}
	write("sys/bus/iio/devices/iio:device0/in_illuminance_raw", "0\n")
	if !s.light() || s.visible.Get() != 0 {
		t.Errorf("the light going out was not sent: %v", s.visible.Get())
	}

	// A first count of 0 is one, not the sensor's silence.
	write("sys/bus/iio/devices/iio:device0/in_intensity_ir_raw", "0\n")
	if dark := newLidarSensors(metrics.Reader{Root: root}); !dark.light() {
		t.Error("a dark room's first counts were not sent")
	}

	// Ensure lidar does not expose the calibrated Lux entity.
	for _, e := range Get().Entities() {
		if e.Object() == "lux" {
			t.Error("Get().Entities() unexpectedly includes lux on lidar")
		}
	}
}
