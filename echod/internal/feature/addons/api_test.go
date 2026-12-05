package addons

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeAPI records what the supervisor asked of the API's server.
type fakeAPI struct {
	mu     sync.Mutex
	opened []APIGrant
	events []string
}

func (f *fakeAPI) Open(g APIGrant) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, g)
	f.events = append(f.events, "open "+g.ID)
	return "/run/techo5-addons/" + g.ID + "/api.sock", nil
}

func (f *fakeAPI) Close(id string) {
	f.mu.Lock()
	f.events = append(f.events, "close "+id)
	f.mu.Unlock()
}

func (f *fakeAPI) Removed(id string) {
	f.mu.Lock()
	f.events = append(f.events, "removed "+id)
	f.mu.Unlock()
}

// Serve makes the fake a StreamAPI too, for the Panel's shape of the supervisor (api_panel_test.go):
// it records the grant and the stream it was handed, and ends.
func (f *fakeAPI) Serve(g APIGrant, rw io.ReadWriteCloser) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, g)
	f.events = append(f.events, "serve "+g.ID)
	return nil
}

func (f *fakeAPI) saw() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.events)
}

// apiVersion is a version of the test add-on that speaks the API.
func (r *rig) apiVersion(id, ver string) catalog.Version {
	v := r.version(id, ver, []byte("{}"))
	v.Requires, v.API = []string{"api1"}, 1
	v.Capabilities, v.Commands = []string{"commands", "speak", "settings"}, []string{"next"}
	b, _ := json.Marshal(catalog.Manifest{ID: id, Version: ver, Command: []string{id}, Ports: v.Ports, MemoryMB: v.MemoryMB,
		API: 1, Capabilities: v.Capabilities, Commands: []addonapi.Command{{Name: "next"}},
		Settings: &addonapi.Settings{Fields: []addonapi.Setting{{Key: "token", Label: "Token", Type: addonapi.TypeSecret}}}})
	m := r.assets.put("/"+id+"/"+ver+"/addon.json", b)
	v.Manifest = &m
	return v
}

// An add-on that speaks the API is given its socket before it starts, named in TECHO5_ADDON_API, with
// the capabilities it was agreed to; the socket goes when it stops, and what it set on the device when
// it is removed. Its settings stay with its state when that is kept.
func TestAnAPIAddonIsGivenItsSocket(t *testing.T) {
	if wasmHost {
		t.Skip("a Panel serves the API over a stream, not a socket (TestAnAPIAddonIsGivenItsStream)")
	}
	r := newRig(t)
	api := &fakeAPI{}
	r.m.SetAPI(api)
	v := r.apiVersion("meals", "0.1.0")
	r.serve(catalog.Catalog{Format: 2, Serial: 1, Addons: []catalog.Addon{entry("meals", v)}})
	r.run()
	if err := r.m.Install(context.Background(), "meals", "0.1.0", r.shown("meals", "0.1.0"), true); err != nil {
		t.Fatal(err)
	}
	r.waitState("meals", StateRunning)
	sp := r.procs.last().spec
	if !slices.Contains(sp.Env, "TECHO5_ADDON_API=/run/techo5-addons/meals/api.sock") {
		t.Errorf("environment: %q", sp.Env)
	}
	api.mu.Lock()
	g := api.opened[0]
	api.mu.Unlock()
	if g.UID != firstUID || !slices.Equal(g.Capabilities(), []string{"commands", "speak", "settings"}) ||
		g.BinDir != filepath.Join(r.dir("meals"), "bin") {
		t.Errorf("grant %+v, capabilities %v", g, g.Capabilities())
	}
	if got, ok := r.m.APIGrantOf("meals"); !ok || got.UID != firstUID || !slices.Equal(got.Requires, []string{"api1"}) {
		t.Errorf("APIGrantOf: %+v %v", got, ok)
	}
	if !slices.Equal(g.Requires, []string{"api1"}) {
		t.Errorf("the grant carries requires %v, not its version's", g.Requires)
	}

	// A restart of its program keeps the socket where it was: it is opened once per start.
	r.procs.last().exit(nil)
	r.clock.waitPending(t, 1, restartFirst)
	r.clock.Advance(restartFirst)
	eventually(t, "a second start", func() bool { return r.procs.count() == 2 })
	if n := strings.Count(strings.Join(api.saw(), ","), "open"); n != 1 {
		t.Errorf("opened %d times across a restart: %v", n, api.saw())
	}

	if err := r.m.Stop("meals"); err != nil {
		t.Fatal(err)
	}
	if got := api.saw(); got[len(got)-1] != "close meals" {
		t.Errorf("after Stop: %v", got)
	}
	if err := os.WriteFile(filepath.Join(r.dir("meals"), "settings.json"), []byte(`{"token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.m.Remove("meals", true); err != nil {
		t.Fatal(err)
	}
	if got := api.saw(); got[len(got)-1] != "removed meals" {
		t.Errorf("after Remove: %v", got)
	}
	if !exists(filepath.Join(r.dir("meals"), "settings.json")) {
		t.Error("its settings went with a removal that kept its state")
	}
	if _, ok := r.m.APIGrantOf("meals"); ok {
		t.Error("a removed add-on still has a grant")
	}
}

// What is granted is what the manifest uses and the owner agreed to: an add-on whose record agreed to
// less (installed before an update that asked for more, say) is not granted the rest.
func TestTheGrantIsWhatWasAgreedTo(t *testing.T) {
	g := APIGrant{Man: catalog.Manifest{Capabilities: []string{"speak", "timers", "media"}},
		Agreed: catalog.Asks{Capabilities: []string{"timers", "speak"}}}
	if got := g.Capabilities(); !slices.Equal(got, []string{"speak", "timers"}) {
		t.Errorf("granted %v", got)
	}
}

// An add-on whose names in Home Assistant would be another installed add-on's is refused: meals'
// button for next is addon_meals_next, which is what meals-next's update entity would be.
func TestAnAddonWhoseNamesClashIsRefused(t *testing.T) {
	r := newRig(t)
	r.m.SetAPI(&fakeAPI{})
	v := r.apiVersion("meals", "0.1.0")
	w := r.version("meals-next", "0.1.0", nil)
	w.Ports = nil
	b, _ := json.Marshal(catalog.Manifest{ID: "meals-next", Version: "0.1.0", Command: []string{"meals-next"}, MemoryMB: w.MemoryMB})
	m := r.assets.put("/meals-next/0.1.0/addon.json", b)
	w.Manifest = &m
	r.serve(catalog.Catalog{Format: 2, Serial: 1, Addons: []catalog.Addon{entry("meals", v), entry("meals-next", w)}})
	r.run()
	if err := r.m.Install(context.Background(), "meals", "0.1.0", r.shown("meals", "0.1.0"), true); err != nil {
		t.Fatal(err)
	}
	err := r.m.Install(context.Background(), "meals-next", "0.1.0", r.shown("meals-next", "0.1.0"), true)
	if err == nil || !strings.Contains(err.Error(), "addon_meals_next") {
		t.Errorf("a clashing install: %v", err)
	}
	if _, ok := r.m.addons["meals-next"]; ok {
		t.Error("it was installed")
	}
}

// An update that adds a command reaches Home Assistant at once: the entities are read again once it is
// kept, as they are for an install. One that adds nothing there does not ask for that.
func TestAnUpdateWithNewNamesRelists(t *testing.T) {
	r := newRig(t)
	r.m.SetAPI(&fakeAPI{})
	var mu sync.Mutex
	relists := 0
	r.m.changed = func(entities bool) {
		if entities {
			mu.Lock()
			relists++
			mu.Unlock()
		}
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return relists }
	v1 := r.apiVersion("meals", "0.1.0")
	r.serve(catalog.Catalog{Format: 2, Serial: 1, Addons: []catalog.Addon{entry("meals", v1)}})
	r.run()
	if err := r.m.Install(context.Background(), "meals", "0.1.0", r.shown("meals", "0.1.0"), true); err != nil {
		t.Fatal(err)
	}
	r.waitState("meals", StateRunning)
	before := count()

	v2 := r.version("meals", "0.2.0", []byte("{}"))
	v2.Requires, v2.API = []string{"api1"}, 1
	v2.Capabilities, v2.Commands = []string{"commands", "speak", "settings"}, []string{"back", "next"}
	b, _ := json.Marshal(catalog.Manifest{ID: "meals", Version: "0.2.0", Command: []string{"meals"}, Ports: v2.Ports, MemoryMB: v2.MemoryMB,
		API: 1, Capabilities: v2.Capabilities, Commands: []addonapi.Command{{Name: "next"}, {Name: "back"}},
		Settings: &addonapi.Settings{Fields: []addonapi.Setting{{Key: "token", Label: "Token", Type: addonapi.TypeSecret}}}})
	m := r.assets.put("/meals/0.2.0/addon.json", b)
	v2.Manifest = &m
	r.serve(catalog.Catalog{Format: 2, Serial: 2, Addons: []catalog.Addon{entry("meals", v1, v2)}})
	if err := r.m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- r.m.Update(context.Background(), "meals", r.offered("meals"), true, false) }()
	eventually(t, "the new version to start", func() bool { return r.procs.count() == 2 })
	r.clock.waitPending(t, 1, trialFor)
	if count() != before+1 {
		t.Fatalf("relisted %d times at start of trial, want 1 at once", count()-before)
	}
	r.clock.Advance(trialFor)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if count() != before+1 {
		t.Errorf("relisted %d times after keeping update, want 1", count()-before)
	}

	// An update that adds another command and fails its trial relists when it starts, and relists back
	// when the previous version is restored.
	v3 := r.version("meals", "0.3.0", []byte("{}"))
	v3.Requires, v3.API = []string{"api1"}, 1
	v3.Capabilities, v3.Commands = []string{"commands", "speak", "settings"}, []string{"back", "next", "stop"}
	b3, _ := json.Marshal(catalog.Manifest{ID: "meals", Version: "0.3.0", Command: []string{"meals"}, Ports: v3.Ports, MemoryMB: v3.MemoryMB,
		API: 1, Capabilities: v3.Capabilities, Commands: []addonapi.Command{{Name: "next"}, {Name: "back"}, {Name: "stop"}},
		Settings: &addonapi.Settings{Fields: []addonapi.Setting{{Key: "token", Label: "Token", Type: addonapi.TypeSecret}}}})
	m3 := r.assets.put("/meals/0.3.0/addon.json", b3)
	v3.Manifest = &m3
	r.serve(catalog.Catalog{Format: 2, Serial: 3, Addons: []catalog.Addon{entry("meals", v1, v2, v3)}})
	if err := r.m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	beforeRollback := count()
	done3 := make(chan error, 1)
	go func() { done3 <- r.m.Update(context.Background(), "meals", r.offered("meals"), true, false) }()
	eventually(t, "0.3.0 to start", func() bool { return r.procs.count() == 3 })
	eventually(t, "0.3.0 to relist at start", func() bool { return count() == beforeRollback+1 })
	r.waitState("meals", StateRunning)
	r.procs.last().exit(errors.New("exit status 1"))
	if err := <-done3; err == nil {
		t.Fatal("broken 0.3.0 stayed up")
	}
	if count() != beforeRollback+2 {
		t.Errorf("relisted %d times across rolled-back update, want 2 (in and back)", count()-beforeRollback)
	}
}

// A routine update whose entities and buttons are unchanged does not relist, whereas an update that
// changes entity metadata (such as a select's options or a sensor's unit) under the same entity ids
// relists so Home Assistant gets the new entity definition.
func TestAnUpdateRelistsWhenEntityMetadataChanges(t *testing.T) {
	r := newRig(t)
	r.m.SetAPI(&fakeAPI{})
	var mu sync.Mutex
	relists := 0
	r.m.changed = func(entities bool) {
		if entities {
			mu.Lock()
			relists++
			mu.Unlock()
		}
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return relists }

	makeVer := func(ver string, opts []string, unit string) catalog.Version {
		v := r.version("meals", ver, []byte("{}"))
		v.Requires, v.API = []string{"api1"}, 1
		v.Capabilities = []string{"commands", "entities"}
		v.Commands = []string{"next"}
		v.Entities = []string{"select.mode", "sensor.temp"}
		b, _ := json.Marshal(catalog.Manifest{
			ID: "meals", Version: ver, Command: []string{"meals"}, Ports: v.Ports, MemoryMB: v.MemoryMB,
			API: 1, Capabilities: v.Capabilities,
			Commands: []addonapi.Command{{Name: "next"}},
			Entities: []addonapi.Entity{
				{Domain: addonapi.DomainSelect, ID: "mode", Name: "Mode", Options: opts},
				{Domain: addonapi.DomainSensor, ID: "temp", Name: "Temp", Unit: unit},
			},
		})
		m := r.assets.put("/meals/"+ver+"/addon.json", b)
		v.Manifest = &m
		return v
	}

	v1 := makeVer("0.1.0", []string{"prep", "cook"}, "C")
	v2 := makeVer("0.2.0", []string{"prep", "cook"}, "C")
	r.serve(catalog.Catalog{Format: 2, Serial: 1, Addons: []catalog.Addon{entry("meals", v1, v2)}})
	r.run()
	if err := r.m.Install(context.Background(), "meals", "0.1.0", r.shown("meals", "0.1.0"), true); err != nil {
		t.Fatal(err)
	}
	r.waitState("meals", StateRunning)
	before := count()

	// 0.1.0 -> 0.2.0 with identical entity metadata: no relist.
	done := make(chan error, 1)
	go func() { done <- r.m.Update(context.Background(), "meals", "", false, true) }()
	eventually(t, "0.2.0 to start", func() bool { return r.procs.count() == 2 })
	r.clock.waitPending(t, 1, trialFor)
	r.clock.Advance(trialFor)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if count() != before {
		t.Fatalf("identical entity update relisted %d times, want 0", count()-before)
	}

	// 0.2.0 -> 0.3.0 changing Options and Unit on the same entities: relists once.
	v3 := makeVer("0.3.0", []string{"prep", "cook", "rest"}, "°C")
	r.serve(catalog.Catalog{Format: 2, Serial: 2, Addons: []catalog.Addon{entry("meals", v1, v2, v3)}})
	if err := r.m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	done3 := make(chan error, 1)
	go func() { done3 <- r.m.Update(context.Background(), "meals", "", false, true) }()
	eventually(t, "0.3.0 to start", func() bool { return r.procs.count() == 3 })
	r.clock.waitPending(t, 1, trialFor)
	r.clock.Advance(trialFor)
	if err := <-done3; err != nil {
		t.Fatal(err)
	}
	if count() != before+1 {
		t.Fatalf("entity metadata change relisted %d times, want 1", count()-before)
	}
}

// On the Skylight Calendar 15, an add-on asking for screen.hold is refused in Available and Install with a
// plain reason about its volume buttons, whatever its kernel reports: an add-on that holds the screen is
// listed, not installable.
func TestSkylightManagerRefusesScreenHold(t *testing.T) {
	r := newRig(t)
	r.m.SetAPI(&fakeAPI{})
	r.m.device = func() catalog.Device {
		return catalog.Device{Family: "show", Board: "skylight", Running: "v1.6.60", Arch: "arm"}
	}
	v := r.version("kiosk", "0.1.0", []byte("{}"))
	v.Requires, v.API = []string{"api1", "screen1", "hold1"}, 1
	v.Capabilities = []string{"commands", "screen", "screen.hold"}
	v.Commands = []string{"lock"}
	b, _ := json.Marshal(catalog.Manifest{
		ID: "kiosk", Version: "0.1.0", Command: []string{"kiosk"}, Ports: v.Ports, MemoryMB: v.MemoryMB,
		API: 1, Capabilities: v.Capabilities, Commands: []addonapi.Command{{Name: "lock"}},
	})
	m := r.assets.put("/kiosk/0.1.0/addon.json", b)
	v.Manifest = &m
	r.serve(catalog.Catalog{Format: 2, Serial: 1, Addons: []catalog.Addon{entry("kiosk", v)}})
	r.run()

	avail := r.m.Available()
	if len(avail) != 1 || avail[0].Runs || !strings.Contains(avail[0].Why, "volume buttons") {
		t.Fatalf("Available on Skylight: %+v", avail)
	}
	err := r.m.Install(context.Background(), "kiosk", "0.1.0", avail[0].Shown, true)
	if err == nil || !strings.Contains(err.Error(), "volume buttons") {
		t.Fatalf("Install on Skylight: %v", err)
	}
}

// stoppingAPI is the fake API that is also told of stops (Stopper).
type stoppingAPI struct {
	fakeAPI
	whys []string
}

func (f *stoppingAPI) Stopping(id, why string, in time.Duration) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.whys = append(f.whys, id+" "+why+" "+in.String())
	return false
}

func (f *stoppingAPI) told() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.whys)
}

// An add-on is told why it is stopped before its SIGTERM, with the time it then has: the owner's Stop,
// and a removal, each say so.
func TestAnAddonIsToldWhyItStops(t *testing.T) {
	r := newRig(t)
	api := &stoppingAPI{}
	r.m.SetAPI(api)
	v := r.apiVersion("meals", "0.1.0")
	r.serve(catalog.Catalog{Format: 2, Serial: 1, Addons: []catalog.Addon{entry("meals", v)}})
	r.run()
	if err := r.m.Install(context.Background(), "meals", "0.1.0", r.shown("meals", "0.1.0"), true); err != nil {
		t.Fatal(err)
	}
	r.waitState("meals", StateRunning)
	if err := r.m.Stop("meals"); err != nil {
		t.Fatal(err)
	}
	if err := r.m.Start("meals"); err != nil {
		t.Fatal(err)
	}
	r.waitState("meals", StateRunning)
	if err := r.m.Remove("meals", false); err != nil {
		t.Fatal(err)
	}
	want := []string{"meals stop " + stopGrace.String(), "meals remove " + stopGrace.String()}
	if got := api.told(); !slices.Equal(got, want) {
		t.Errorf("told %v, want %v", got, want)
	}
}

// The place is kept with the install and follows the version: an update that gives, moves or takes a
// page reaches the grant and asks Home Assistant to read the list again.
func TestAnUpdateMovesThePlace(t *testing.T) {
	r := newRig(t)
	r.m.SetAPI(&fakeAPI{})
	var mu sync.Mutex
	relists := 0
	r.m.changed = func(entities bool) {
		if entities {
			mu.Lock()
			relists++
			mu.Unlock()
		}
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return relists }
	makeVer := func(ver, place string) catalog.Version {
		v := r.version("meals", ver, []byte("{}"))
		v.Requires, v.API, v.Place = []string{"api1"}, 1, place
		if place != "" {
			v.Requires = append(v.Requires, addonapi.LevelPlace1)
		}
		v.Capabilities, v.Commands = []string{"commands"}, []string{"next"}
		b, _ := json.Marshal(catalog.Manifest{
			ID: "meals", Version: ver, Command: []string{"meals"}, Ports: v.Ports, MemoryMB: v.MemoryMB,
			API: 1, Capabilities: v.Capabilities, Place: place,
			Commands: []addonapi.Command{{Name: "next"}},
		})
		m := r.assets.put("/meals/"+ver+"/addon.json", b)
		v.Manifest = &m
		return v
	}
	var versions []catalog.Version
	for i, place := range []string{"playback", "ring", ""} {
		ver := fmt.Sprintf("0.%d.0", i+1)
		versions = append(versions, makeVer(ver, place))
		r.serve(catalog.Catalog{Format: 2, Serial: int64(i + 1), Addons: []catalog.Addon{entry("meals", versions...)}})
		before := count()
		if i == 0 {
			r.run()
			if err := r.m.Install(context.Background(), "meals", ver, r.shown("meals", ver), true); err != nil {
				t.Fatal(err)
			}
			r.waitState("meals", StateRunning)
		} else {
			if err := r.m.Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- r.m.Update(context.Background(), "meals", "", false, true) }()
			eventually(t, ver+" to start", func() bool { return r.procs.count() == i+1 })
			r.clock.waitPending(t, 1, trialFor)
			r.clock.Advance(trialFor)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if g, ok := r.m.APIGrantOf("meals"); !ok || g.Place != place {
			t.Errorf("%s: the grant's place is %q, want %q", ver, g.Place, place)
		}
		if count() == before {
			t.Errorf("%s: no relist", ver)
		}
	}
}
