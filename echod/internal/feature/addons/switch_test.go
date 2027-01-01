package addons

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
)

// switchRig is an installed, running add-on with its Home Assistant entities, and its switch.
func switchRig(t *testing.T, api API) (*rig, *Feature, *esphome.Switch) {
	t.Helper()
	if !Supported() {
		t.Skip("no add-ons on this build")
	}
	r := newRig(t)
	f := &Feature{Manager: r.m, entities: map[string]*esphome.Update{}, summarized: map[string]string{},
		switches: map[string]*esphome.Switch{}, wanted: map[string]bool{}}
	r.m.changed = f.publish
	r.serve(catalog.Catalog{Format: 1, Serial: 1, Addons: []catalog.Addon{entry("techo5-plex", r.version("techo5-plex", "0.1.0", nil))}})
	r.run()
	if api != nil {
		r.m.SetAPI(api)
	}
	if err := r.m.Install(context.Background(), "techo5-plex", "0.1.0", r.shown("techo5-plex", "0.1.0"), true); err != nil {
		t.Fatal(err)
	}
	r.waitState("techo5-plex", StateRunning)
	for _, e := range f.Entities() {
		if sw, ok := e.(*esphome.Switch); ok {
			return r, f, sw
		}
	}
	t.Fatal("no switch for an installed add-on")
	return nil, nil, nil
}

// carriedOut waits until what Home Assistant asked of the switch is done.
func carriedOut(t *testing.T, f *Feature) {
	t.Helper()
	for range 500 {
		f.mu.Lock()
		n := len(f.wanted)
		f.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the switch was never carried out")
}

// backOn gives a switch that goes back a moment to do so: Home Assistant is told right after carriedOut.
func backOn(sw *esphome.Switch) {
	for i := 0; i < 100 && !sw.Get(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
}

// The switch is the setup page's Stop and Start, and follows them.
func TestTheSwitchIsStopAndStart(t *testing.T) {
	r, f, sw := switchRig(t, nil)
	if got := sw.Object(); got != "run_addon_techo5_plex" {
		t.Errorf("object id %q", got)
	}
	if !sw.Get() {
		t.Error("off for an add-on that runs")
	}

	sw.OnCommand(false)
	carriedOut(t, f)
	r.waitState("techo5-plex", StateStopped)
	if sw.Get() || r.state("techo5-plex").Enabled || savedOn(t, r, "techo5-plex") {
		t.Error("turned off, but the add-on is still switched on")
	}
	sw.OnCommand(true)
	carriedOut(t, f)
	r.waitState("techo5-plex", StateRunning)
	if !sw.Get() || !savedOn(t, r, "techo5-plex") {
		t.Error("turned on, but the add-on is still switched off")
	}

	// And from the setup page.
	if err := r.m.Stop("techo5-plex"); err != nil {
		t.Fatal(err)
	}
	if sw.Get() {
		t.Error("still on after the setup page's Stop")
	}
	if err := r.m.Start("techo5-plex"); err != nil {
		t.Fatal(err)
	}
	if !sw.Get() {
		t.Error("still off after the setup page's Start")
	}
}

// Off and right back on ends as on, and neither holds up Home Assistant's connection while the add-on
// shuts down.
func TestASwitchTurnedOffAndRightBackOn(t *testing.T) {
	api := &slowToStop{in: make(chan struct{}), out: make(chan struct{})}
	r, f, sw := switchRig(t, api)
	n := r.procs.count()

	sw.OnCommand(false)
	<-api.in
	if sw.Get() {
		t.Error("still on while the add-on shuts down")
	}
	sw.OnCommand(true)
	if !sw.Get() {
		t.Error("still off after it was turned back on")
	}
	close(api.out)
	carriedOut(t, f)
	r.waitState("techo5-plex", StateRunning)
	if got := r.procs.count(); got != n+1 {
		t.Errorf("%d programs started, want %d", got, n+1)
	}
	if !sw.Get() || !savedOn(t, r, "techo5-plex") {
		t.Error("running, but not switched on")
	}
}

// While the add-on is being updated the switch does nothing, and goes back to what it was.
func TestASwitchGoesBackDuringAnUpdate(t *testing.T) {
	r, f, sw := switchRig(t, nil)
	r.m.mu.Lock()
	r.m.busy = &job{ID: "techo5-plex", What: "trial"}
	r.m.mu.Unlock()
	sw.OnCommand(false)
	carriedOut(t, f)
	backOn(sw)
	if !sw.Get() || !savedOn(t, r, "techo5-plex") {
		t.Error("turned off during an update")
	}
}

// A removed add-on takes its switch with it.
func TestTheSwitchGoesWithTheAddon(t *testing.T) {
	r, f, _ := switchRig(t, nil)
	if err := r.m.Remove("techo5-plex", false); err != nil {
		t.Fatal(err)
	}
	if got := f.Entities(); len(got) != 0 {
		t.Errorf("%d entities left", len(got))
	}
}

// When the change can't be saved, the add-on stays as it was, and the switch says so.
func TestASwitchThatCannotBeSavedGoesBack(t *testing.T) {
	r, f, sw := switchRig(t, nil)
	block := filepath.Join(r.dir("techo5-plex"), "installed.json.new") // where the record is written first
	if err := os.Mkdir(block, 0o755); err != nil {
		t.Fatal(err)
	}
	sw.OnCommand(false)
	carriedOut(t, f)
	backOn(sw)
	if st := r.state("techo5-plex"); !sw.Get() || !st.Enabled || st.State != StateRunning {
		t.Errorf("the switch is on: %v, the add-on: %+v", sw.Get(), st)
	}
	if err := r.m.Stop("techo5-plex"); err == nil {
		t.Error("Stop did not say that it could not save")
	}

	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	sw.OnCommand(false)
	carriedOut(t, f)
	r.waitState("techo5-plex", StateStopped)
	if sw.Get() || savedOn(t, r, "techo5-plex") {
		t.Error("still switched on once it could be saved")
	}
}

// The same command again writes nothing: an automation may send it every minute, and the record is on flash.
func TestTheSameCommandAgainWritesNothing(t *testing.T) {
	r, f, sw := switchRig(t, nil)
	file := func() os.FileInfo {
		t.Helper()
		fi, err := os.Stat(filepath.Join(r.dir("techo5-plex"), "installed.json"))
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	for _, on := range []bool{true, false} {
		sw.OnCommand(on)
		carriedOut(t, f)
		before := file() // a write replaces the file, so it would be another one
		sw.OnCommand(on)
		carriedOut(t, f)
		if !os.SameFile(before, file()) {
			t.Errorf("switched to %v twice, the record was written twice", on)
		}
	}
}
