//go:build !dot

package presence

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// A proximity reading of nearOn is somebody near, and they stay near for hold after the last one:
// nothing else, the room's background (about 10 on the Smart Display), makes anybody near.
func TestAProximityReadingIsSomebodyNearForHold(t *testing.T) {
	f := Get()
	f.mu.Lock()
	f.present, f.lastSeen = false, time.Time{}
	f.mu.Unlock()
	t0 := time.Unix(1_800_000_000, 0)
	near := func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.present }

	f.nearStep(16, t0)
	if near() {
		t.Fatal("the background reading counted as somebody")
	}
	f.nearStep(900, t0.Add(time.Second))
	if !near() {
		t.Fatal("a hand's reading did not count as somebody")
	}
	f.nearStep(12, t0.Add(time.Second+hold-time.Second))
	if !near() {
		t.Fatal("somebody went before hold was out")
	}
	f.nearStep(12, t0.Add(2*time.Second+hold))
	if near() {
		t.Fatal("somebody still near after hold")
	}
}

// The Smart Display 8's VCNL4200: found by its IIO name, set to the longest pulse and 50 mA, and
// read as a decimal.
func TestIIONear(t *testing.T) {
	root := t.TempDir()
	other := filepath.Join(root, "iio:device0")
	dev := filepath.Join(root, "iio:device2")
	for _, d := range []string{other, dev} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, v string) {
		if err := os.WriteFile(p, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(other, "name"), "bma253\n")
	write(filepath.Join(dev, "name"), "vcnl4000\n")
	write(filepath.Join(dev, "in_proximity_raw"), "412.000000000\n")
	write(filepath.Join(dev, "in_proximity_integration_time"), "0.000096\n")
	write(filepath.Join(dev, "in_proximity_calibbias"), "0.120000\n")
	defer func(r string) { iioRoot = r }(iioRoot)
	iioRoot = root
	s, err := openIIONear()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.read(); err != nil || n != 412 {
		t.Fatalf("read = %d, %v; want 412", n, err)
	}
	for _, kv := range iioNearSettings {
		if b, _ := os.ReadFile(filepath.Join(dev, kv[0])); string(b) != kv[1] {
			t.Errorf("%s = %q, want %q", kv[0], b, kv[1])
		}
	}
}

type countedNear struct{ reads *atomic.Int32 }

func (c countedNear) read() (int, error) { c.reads.Add(1); return 10, nil }
func (countedNear) close() error         { return nil }

// With Presence detection off and Gestures on, the camera blocked, the proximity sensor does not watch:
// it is for somebody near only, and On, which counts Gestures while there is a camera, is not its switch.
// Presence detection going off stops a sensor watching.
func TestTheProximitySensorWatchesForPresenceDetectionOnly(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Presence().Gestures(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Presence().On(false); err != nil {
		t.Fatal(err)
	}
	oldCam := cameraThere
	cameraThere = func() bool { return true } // a camera, blocked: On is true for Gestures alone
	t.Cleanup(func() { cameraThere = oldCam })
	if !On() {
		t.Fatal("Gestures alone with a camera is not On")
	}
	var opened, reads atomic.Int32
	old := openNear
	openNear = func() (nearSensor, error) { opened.Add(1); return countedNear{&reads}, nil }
	t.Cleanup(func() { openNear = old })
	oldEvery := nearEvery
	nearEvery = 5 * time.Millisecond
	t.Cleanup(func() { nearEvery = oldEvery })

	f := Get()
	// Far longer than it takes: saving the settings below waits for the disk, over a second on a busy one.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	f.watchNear(ctx, nil) // returns at once
	if ctx.Err() != nil || opened.Load() != 0 {
		t.Fatalf("Gestures alone opened the proximity sensor %d times", opened.Load())
	}

	if err := config.Set().Presence().On(true); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { f.watchNear(ctx, nil); close(done) }()
	for reads.Load() == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if err := config.Set().Presence().On(false); err != nil {
		t.Fatal(err)
	}
	f.poke()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the proximity sensor kept watching with Presence detection off and Gestures on")
	}
}
