//go:build dot && cannoli && !brownie && !churro && !laser

package diag

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

func writeThermalZone(t *testing.T, root, zone, kind, temp string) {
	t.Helper()
	dir := filepath.Join(root, "sys/class/thermal", zone)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeAtomic := func(name, body string) {
		tmp := filepath.Join(dir, "."+name+".tmp")
		if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeAtomic("type", kind+"\n")
	writeAtomic("temp", temp+"\n")
}

func TestBoardTempSensorMetadata(t *testing.T) {
	b := newBoardTemp(metrics.Reader{Root: t.TempDir()})
	es := b.entities()
	if len(es) != 1 {
		t.Fatalf("entities = %d, want 1", len(es))
	}
	s, ok := es[0].(*esphome.Sensor)
	if !ok {
		t.Fatalf("entity is %T, want *esphome.Sensor", es[0])
	}
	if s.ObjectID != "board_temperature" {
		t.Errorf("ObjectID = %q, want board_temperature", s.ObjectID)
	}
	if s.Name != "Board temperature (near room)" {
		t.Errorf("Name = %q, want Board temperature (near room)", s.Name)
	}
	if s.Category != esphome.CategoryDiagnostic {
		t.Errorf("Category = %v, want diagnostic", s.Category)
	}
	if !s.DisabledByDefault {
		t.Error("DisabledByDefault = false, want true")
	}
	if s.Unit != "°C" {
		t.Errorf("Unit = %q, want °C", s.Unit)
	}
	if s.DeviceClass != "temperature" {
		t.Errorf("DeviceClass = %q, want temperature", s.DeviceClass)
	}
	if s.StateClass != esphome.StateClassMeasurement {
		t.Errorf("StateClass = %v, want measurement", s.StateClass)
	}
	if s.Decimals != 1 {
		t.Errorf("Decimals = %d, want 1", s.Decimals)
	}

	found := false
	for _, e := range Get().Entities() {
		if e.Object() == "board_temperature" {
			found = true
			break
		}
	}
	if !found {
		t.Error("Get().Entities() does not include board_temperature on cannoli")
	}
}

func TestBoardTempSamplesAPNTC0AndRateLimits(t *testing.T) {
	root := t.TempDir()
	writeThermalZone(t, root, "thermal_zone0", "soc_max", "45000")
	writeThermalZone(t, root, "thermal_zone1", "ap_ntc2", "24600")
	writeThermalZone(t, root, "thermal_zone2", "ap_ntc0", "23400")

	b := newBoardTemp(metrics.Reader{Root: root})
	now := time.Now()
	b.sample(now)
	if got := b.sensor.Get(); got != float32(23.4) {
		t.Fatalf("initial reading = %v, want 23.4", got)
	}

	// Faster than once a minute is ignored.
	writeThermalZone(t, root, "thermal_zone2", "ap_ntc0", "25100")
	b.sample(now.Add(boardTempEvery - time.Second))
	if got := b.sensor.Get(); got != float32(23.4) {
		t.Errorf("reading before interval = %v, want still 23.4", got)
	}

	// At the interval, the new reading is published.
	b.sample(now.Add(boardTempEvery))
	if got := b.sensor.Get(); got != float32(25.1) {
		t.Errorf("reading at interval = %v, want 25.1", got)
	}

	// A missing zone leaves the last reading alone rather than zeroing it or reading ap_ntc2.
	if err := os.Remove(filepath.Join(root, "sys/class/thermal/thermal_zone2/temp")); err != nil {
		t.Fatal(err)
	}
	b.sample(now.Add(2 * boardTempEvery))
	if got := b.sensor.Get(); got != float32(25.1) {
		t.Errorf("reading with missing zone = %v, want still 25.1", got)
	}
}

func TestBoardTempIgnoresAPNTC2WhenAPNTC0Missing(t *testing.T) {
	root := t.TempDir()
	writeThermalZone(t, root, "thermal_zone0", "soc_max", "45000")
	writeThermalZone(t, root, "thermal_zone1", "ap_ntc2", "24600")

	b := newBoardTemp(metrics.Reader{Root: root})
	now := time.Now()
	b.sample(now)
	if got := b.sensor.Get(); got != 0 {
		t.Errorf("reading without ap_ntc0 = %v, want 0 (unset)", got)
	}

	// The failed read did not arm the rate limit, so ap_ntc0 publishes as soon as it appears.
	writeThermalZone(t, root, "thermal_zone2", "ap_ntc0", "21800")
	b.sample(now.Add(time.Second))
	if got := b.sensor.Get(); got != float32(21.8) {
		t.Errorf("reading once ap_ntc0 appeared = %v, want 21.8", got)
	}
}

func TestBoardTempRunSamplesImmediatelyAndPeriodically(t *testing.T) {
	was := boardTempEvery
	boardTempEvery = 20 * time.Millisecond
	t.Cleanup(func() { boardTempEvery = was })

	root := t.TempDir()
	writeThermalZone(t, root, "thermal_zone0", "ap_ntc0", "23400")

	b := newBoardTemp(metrics.Reader{Root: root})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.run(ctx)
	}()
	// Registered after restoring boardTempEvery so cleanups stop the loop before putting it back.
	t.Cleanup(func() {
		cancel()
		<-done
	})

	shows := func(want float32) {
		t.Helper()
		for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
			if b.sensor.Get() == want {
				return
			}
		}
		t.Fatalf("board temperature = %v, want %v", b.sensor.Get(), want)
	}

	shows(float32(23.4))
	writeThermalZone(t, root, "thermal_zone0", "ap_ntc0", "24200")
	shows(float32(24.2))
}
