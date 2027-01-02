package bluetooth

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The two switches reconnect, and write the settings, for a change and not for what they are (#1500). One
// that could not be saved is put back, and turned again it is a change.
func TestTurningASwitchToWhatItIsDoesNothing(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "state.json")
	config.Use(file)
	keyed := linkKeyed
	linkKeyed = func() bool { return true }
	t.Cleanup(func() { linkKeyed = keyed })
	links, _, _ := newFakes()
	b := &Proxy{links: links, wanted: make(chan struct{}, 1), enable: &esphome.Switch{}, connect: &esphome.Switch{}}
	var asked atomic.Int32
	t.Cleanup(component.Reconnect.Listen(func(struct{}) { asked.Add(1) }))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	for _, s := range []struct {
		name string
		turn func(bool)
		sw   *esphome.Switch
		is   func() bool
	}{
		{"proxy", b.setProxy, b.enable, func() bool { return config.Get().Bluetooth.Proxy }},
		{"connections", b.setConnections, b.connect, func() bool { return config.Get().Bluetooth.ProxyConnections }},
	} {
		turn := func(on bool) int32 {
			before := asked.Load()
			s.turn(on)
			return asked.Load() - before
		}
		was := s.is()
		if n := turn(!was); n != 1 || s.is() == was || s.sw.Get() == was {
			t.Errorf("%s changed: %d reconnects, saved %v, shown %v", s.name, n, s.is(), s.sw.Get())
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if n := turn(!was); n != 0 || s.sw.Get() == was {
			t.Errorf("%s the same again: %d reconnects, shown %v", s.name, n, s.sw.Get())
		}
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("%s the same again wrote the settings: %v", s.name, err)
		}
		if os.Geteuid() == 0 {
			continue // root writes to any folder
		}
		_ = os.Chmod(dir, 0o500)
		if n := turn(was); n != 0 || s.is() == was || s.sw.Get() == was {
			t.Errorf("%s not saved: %d reconnects, holds %v, shown %v", s.name, n, s.is(), s.sw.Get())
		}
		_ = os.Chmod(dir, 0o700)
		if n := turn(was); n != 1 || s.is() != was {
			t.Errorf("%s turned again: %d reconnects, holds %v", s.name, n, s.is())
		}
	}
}
