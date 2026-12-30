//go:build !dot

package ambient

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The lux is the driver's raw count times its scale, and a sensor that cannot be read says so.
func TestRawLuxIsCountsTimesScale(t *testing.T) {
	dir := t.TempDir()
	r := &rawLux{dir: dir, factor: 1}
	if _, ok, err := r.sample(); err == nil || ok {
		t.Errorf("an empty directory read as a sensor: ok=%v err=%v", ok, err)
	}
	for name, v := range map[string]string{"in_illuminance_raw": "94\n", "in_illuminance_scale": "0.024000\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lux, ok, err := r.sample()
	if err != nil || !ok || math.Abs(lux-2.256) > 1e-9 {
		t.Errorf("sample() = %v, %v, %v; want 2.256", lux, ok, err)
	}
}

// The View's lux is the count times the scale times the glass factor, and the proximity half is
// looked at on the first sample and then only once a recheck period has passed.
func TestRawLuxGlassAndProximityStop(t *testing.T) {
	dir := t.TempDir()
	for name, v := range map[string]string{"in_illuminance_raw": "30\n", "in_illuminance_scale": "0.024000\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stops := 0
	r := &rawLux{dir: dir, factor: viewGlass, stop: func() (bool, error) { stops++; return stops == 1, nil }}
	for i := 0; i < 3; i++ {
		lux, ok, err := r.sample()
		if err != nil || !ok || math.Abs(lux-72) > 1e-9 {
			t.Fatalf("sample() = %v, %v, %v; want 72 (30 x 0.024 x %v)", lux, ok, err, viewGlass)
		}
	}
	if stops != 1 {
		t.Errorf("proximity looked at %d times in three samples, want once", stops)
	}
	r.next = time.Now().Add(-time.Second)
	if _, _, err := r.sample(); err != nil {
		t.Fatal(err)
	}
	if stops != 2 {
		t.Errorf("proximity not looked at again after the recheck period: %d", stops)
	}
}

// The proximity half is looked at after a light reading, never before it: the driver switches the chip on at its
// first reading, so a look before that finds it off from power-on. A sample that cannot be read does not look.
func TestRawLuxProximityAfterTheReading(t *testing.T) {
	dir := t.TempDir()
	stops := 0
	r := &rawLux{dir: dir, factor: viewGlass, stop: func() (bool, error) { stops++; return true, nil }}
	if _, _, err := r.sample(); err == nil || stops != 0 {
		t.Fatalf("no reading yet: err=%v stops=%d, want an error and no look", err, stops)
	}
	for name, v := range map[string]string{"in_illuminance_raw": "30\n", "in_illuminance_scale": "0.024000\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := r.sample(); err != nil || stops != 1 {
		t.Fatalf("first reading: err=%v stops=%d, want the look right after it", err, stops)
	}
}

// The glass factor and the proximity shutdown are the View's alone; the Smart Display 8, with the same sensor,
// keeps the driver's lux and its proximity half.
func TestVCNLBoard(t *testing.T) {
	if f, stop := vcnlBoard(true); f != viewGlass || stop == nil {
		t.Errorf("View: factor %v, stop %v; want %v and the shutdown", f, stop != nil, viewGlass)
	}
	if f, stop := vcnlBoard(false); f != 1 || stop != nil {
		t.Errorf("other board: factor %v, stop %v; want 1 and none", f, stop != nil)
	}
}
