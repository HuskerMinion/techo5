//go:build dot && cannoli && brownie && laser

package diag

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

func laserZone(t *testing.T, root, zone, kind, temp string) {
	t.Helper()
	dir := filepath.Join(root, "sys/class/thermal", zone)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"type": kind, "temp": temp} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTheBoardSensorIsPublishedAsItReads(t *testing.T) {
	root := t.TempDir()
	laserZone(t, root, "thermal_zone1", "therm1_s", "24842")
	laserZone(t, root, "thermal_zone19", "tmp_112_i2c2_4b_s", "29500")
	b := newBoardTemp(metrics.Reader{Root: root})
	es := b.entities()
	if len(es) != 1 {
		t.Fatalf("entities = %d, want 1", len(es))
	}
	s := es[0].(*esphome.Sensor)
	if s.ObjectID != "board_temperature" || s.Name != "Board temperature" || !s.DisabledByDefault {
		t.Errorf("sensor = %q %q, disabled by default %v", s.ObjectID, s.Name, s.DisabledByDefault)
	}
	now := time.Now()
	b.sample(now)
	if got := s.Get(); got != 29.5 {
		t.Errorf("reading = %v, want 29.5", got)
	}
	laserZone(t, root, "thermal_zone19", "tmp_112_i2c2_4b_s", "-1000")
	b.sample(now.Add(boardTempEvery))
	if got := s.Get(); got != -1 {
		t.Errorf("reading = %v, want -1", got)
	}
}

func TestNoBoardTemperatureWithoutTheSensor(t *testing.T) {
	root := t.TempDir()
	laserZone(t, root, "thermal_zone1", "therm1_s", "24842")
	if es := newBoardTemp(metrics.Reader{Root: root}).entities(); len(es) != 0 {
		t.Errorf("entities without the zone = %v, want none", es)
	}
	// As the kernel shows a sensor that is not fitted: the zone is there and reading it fails.
	laserZone(t, root, "thermal_zone19", "tmp_112_i2c2_4b_s", "")
	if es := newBoardTemp(metrics.Reader{Root: root}).entities(); len(es) != 0 {
		t.Errorf("entities with a zone that cannot be read = %v, want none", es)
	}
}
