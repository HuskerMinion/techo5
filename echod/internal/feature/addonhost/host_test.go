package addonhost

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/keepawake"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// mealsManifest is what Meals (#720) would declare.
func mealsManifest() catalog.Manifest {
	return catalog.Manifest{ID: "meals", Version: "0.1.0", Command: []string{"meals"}, MemoryMB: 20, API: 1,
		Capabilities: []string{"commands", "events", "timers", "keepawake", "settings", "entities"},
		Commands: []addonapi.Command{
			{Name: "next"},
			{Name: "step", Args: map[string]addonapi.Arg{"to": {Type: addonapi.TypeString, Max: 4, Required: true}}},
		},
		Settings: &addonapi.Settings{Test: true, Fields: []addonapi.Setting{
			{Key: "address", Label: "Mealie address", Type: addonapi.TypeString},
			{Key: "token", Label: "API token", Type: addonapi.TypeSecret},
			{Key: "loud", Label: "Read aloud", Type: addonapi.TypeBool},
		}},
		Entities: []addonapi.Entity{
			{Domain: addonapi.DomainSensor, ID: "step", Name: "Step", Text: true},
			{Domain: addonapi.DomainSwitch, ID: "cooking", Name: "Cooking"},
			{Domain: addonapi.DomainNumber, ID: "servings", Name: "Servings", Min: 1, Max: 12, Step: 1},
		},
	}
}

type hostRig struct {
	t    *testing.T
	h    *Host
	root string
	g    addons.APIGrant

	mu      sync.Mutex
	removed bool
}

func newHostRig(t *testing.T) *hostRig {
	t.Helper()
	dir, err := os.MkdirTemp("", "ahost")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	root := filepath.Join(dir, "addons")
	if err := os.MkdirAll(filepath.Join(root, "meals", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &hostRig{t: t, root: root}
	r.h = newHost(filepath.Join(dir, "run"), func() string { return root }, func(uint32) bool { return true }, &device{})
	r.h.srv.Chown = func(string, int) error { return nil }
	r.g = addons.APIGrant{ID: "meals", UID: uint32(os.Getuid()), Man: mealsManifest(),
		Agreed: catalog.Asks{Capabilities: mealsManifest().Capabilities}, BinDir: filepath.Join(root, "meals", "bin")}
	r.h.grants = func() []addons.APIGrant {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.removed {
			return nil
		}
		return []addons.APIGrant{r.g}
	}
	r.h.names = func() map[string]string { return map[string]string{"meals": "Meals"} }
	t.Cleanup(func() { r.h.Close("meals") })
	return r
}

func form(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// Settings are written only when Save changes them, root's and 0600, holding only what the schema
// declares; a secret left empty keeps the one saved, and its Clear box clears it.
func TestSettingsAreWrittenOnlyOnChange(t *testing.T) {
	r := newHostRig(t)
	path := filepath.Join(r.root, "meals", settingsFile)
	changed, err := r.h.SaveSettings("meals", form(map[string]string{"set_address": "http://mealie.local", "secret_token": "s3cret", "set_loud": "yes"}))
	if err != nil || !changed {
		t.Fatalf("the first save: %v %v", changed, err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the file: %v %v", fi, err)
	}
	before := fi.ModTime()
	// The same again, the secret left empty as the page leaves it: nothing is written.
	changed, err = r.h.SaveSettings("meals", form(map[string]string{"set_address": "http://mealie.local", "set_loud": "yes"}))
	if err != nil || changed {
		t.Errorf("saving the same: %v %v", changed, err)
	}
	if fi, _ := os.Stat(path); !fi.ModTime().Equal(before) {
		t.Error("the file was written for no change")
	}
	_, values, _ := r.h.Settings("meals")
	if values["token"] != "s3cret" || values["loud"] != true {
		t.Errorf("values %v", values)
	}
	// A box left unticked is off; the Clear box clears the secret.
	if _, err := r.h.SaveSettings("meals", form(map[string]string{"set_address": "http://mealie.local", "clear_token": "yes"})); err != nil {
		t.Fatal(err)
	}
	_, values, _ = r.h.Settings("meals")
	if values["token"] != "" || values["loud"] != false {
		t.Errorf("after clearing: %v", values)
	}
	// What the schema does not declare is not handed on, whatever the file says.
	if err := os.WriteFile(path, []byte(`{"address":"x","old":"y","loud":"not a bool"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, values, _ = r.h.Settings("meals")
	if len(values) != 1 || values["address"] != "x" {
		t.Errorf("read %v", values)
	}
	if _, err := r.h.SaveSettings("meals", form(map[string]string{"set_address": strings.Repeat("x", addonapi.MaxStringLength+1)})); err == nil {
		t.Error("a setting past its length was saved")
	}
	if _, err := r.h.SaveSettings("other", form(nil)); err == nil {
		t.Error("an add-on without settings saved some")
	}
}

// An add-on not granted settings has none to draw, whatever its manifest declares.
func TestSettingsNeedTheCapability(t *testing.T) {
	r := newHostRig(t)
	r.g.Agreed.Capabilities = []string{"commands"}
	if _, _, ok := r.h.Settings("meals"); ok {
		t.Error("settings without the capability agreed to")
	}
}

func TestEntitiesAreTheAddonsOwn(t *testing.T) {
	skipWithoutAddons(t)
	r := newHostRig(t)
	var ids []string
	for _, e := range r.h.Entities() {
		ids = append(ids, e.Object())
	}
	// The command that needs an argument has no button; every object id is under the add-on's prefix.
	want := []string{"addon_meals_next", "addon_meals_step", "addon_meals_cooking", "addon_meals_servings"}
	if !slices.Equal(ids, want) {
		t.Errorf("entities %v, want %v", ids, want)
	}
	// Removed, they are not listed again.
	r.mu.Lock()
	r.removed = true
	r.mu.Unlock()
	if got := r.h.Entities(); len(got) != 0 {
		t.Errorf("a removed add-on's entities: %d", len(got))
	}
	// Without the capability, none.
	r.mu.Lock()
	r.removed = false
	r.g.Agreed.Capabilities = []string{"commands"}
	r.mu.Unlock()
	r.h.entities = map[string]*addonEntities{}
	if got := r.h.Entities(); len(got) != 1 || got[0].Object() != "addon_meals_next" {
		t.Errorf("with commands alone: %d", len(got))
	}
}

// An entity's category in the manifest is the category Home Assistant is told; none stays none.
func TestEntitiesCarryTheirCategory(t *testing.T) {
	skipWithoutAddons(t)
	r := newHostRig(t)
	r.mu.Lock()
	r.g.Man.Entities = slices.Clone(r.g.Man.Entities)
	r.g.Man.Entities[1].Category = addonapi.CategoryConfig
	r.g.Man.Entities[2].Category = addonapi.CategoryDiagnostic
	r.mu.Unlock()
	r.h.entities = map[string]*addonEntities{}
	got := map[string]esphome.EntityCategory{}
	for _, e := range r.h.Entities() {
		switch e := e.(type) {
		case *esphome.Switch:
			got[e.Object()] = e.Category
		case *esphome.Number:
			got[e.Object()] = e.Category
		case *esphome.TextSensor:
			got[e.Object()] = e.Category
		}
	}
	want := map[string]esphome.EntityCategory{
		"addon_meals_step":     esphome.CategoryNone,
		"addon_meals_cooking":  esphome.CategoryConfig,
		"addon_meals_servings": esphome.CategoryDiagnostic,
	}
	if !maps.Equal(got, want) {
		t.Errorf("categories %v, want %v", got, want)
	}
}

// A text entity is a Home Assistant text with the manifest's length, whose state the add-on sets.
func TestTextEntity(t *testing.T) {
	skipWithoutAddons(t)
	r := newHostRig(t)
	r.mu.Lock()
	r.g.Man.Entities = append(slices.Clone(r.g.Man.Entities), addonapi.Entity{Domain: addonapi.DomainText, ID: "server", Name: "Server", Max: 40})
	r.mu.Unlock()
	r.h.entities = map[string]*addonEntities{}
	r.h.Entities()
	ae := r.h.entitiesOf("meals")
	tx, ok := ae.byID["server"].(*esphome.Text)
	if !ok || tx.MaxLength != 40 {
		t.Fatalf("the text entity is %+v", ae.byID["server"])
	}
	if err := ae.set("server", "192.0.2.199"); err != nil || tx.Get() != "192.0.2.199" {
		t.Errorf("set: %v, %q", err, tx.Get())
	}
}

// The page the catalog gave is where every entity and command button of the add-on is; without one they
// are on the device itself, whatever its addon.json says. A change of page remakes them.
func TestEntitiesAreOnThePageTheCatalogGives(t *testing.T) {
	skipWithoutAddons(t)
	r := newHostRig(t)
	r.mu.Lock()
	r.g.Man.Place = addonapi.PagePlayback
	r.g.Man.Entities = append(slices.Clone(r.g.Man.Entities), addonapi.Entity{Domain: addonapi.DomainText, ID: "server", Name: "Server"})
	r.mu.Unlock()
	for _, place := range []string{"", addonapi.PagePlayback, addonapi.PageMicrophone, addonapi.PageRing, ""} {
		r.mu.Lock()
		r.g.Place = place
		r.mu.Unlock()
		// Worked out here from the component constants and the board, not with deviceOf, so a wrong
		// mapping there can't also set what this expects.
		var want uint32
		switch place {
		case addonapi.PagePlayback:
			want = component.DevicePlayback
		case addonapi.PageMicrophone:
			if layout.HasMicrophone() {
				want = component.DeviceMicrophone
			}
		case addonapi.PageRing:
			if led.HasRing {
				want = component.DeviceRing
			}
		}
		list := r.h.Entities()
		if len(list) < 5 {
			t.Fatalf("entities: %d", len(list))
		}
		for _, e := range list[:5] { // the add-on's; the daemon's own of the microphone follow
			var got uint32
			switch e := e.(type) {
			case *esphome.Button:
				got = e.DeviceID
			case *esphome.TextSensor:
				got = e.DeviceID
			case *esphome.Switch:
				got = e.DeviceID
			case *esphome.Number:
				got = e.DeviceID
			case *esphome.Text:
				got = e.DeviceID
			default:
				t.Fatalf("%q: an entity of type %T", place, e)
			}
			if got != want {
				t.Errorf("%q: %s is on device %d, want %d", place, e.Object(), got, want)
			}
		}
	}
}

// A routine version bump (0.1.0 -> 0.2.0) whose entity and command declarations are unchanged keeps the
// exact *esphome.Entity pointers Home Assistant already holds, so entity.set lands on the live entity
// without Entities() re-running; changing entity metadata rebuilds them.
func TestEntitiesStayLiveAcrossAnUnchangedVersionBump(t *testing.T) {
	skipWithoutAddons(t)
	r := newHostRig(t)
	first := r.h.Entities()
	if len(first) != 4 {
		t.Fatalf("initial entities: %d", len(first))
	}
	liveStep := first[1].(*esphome.TextSensor)

	// Bump to 0.2.0 with identical entity/command spec and re-open without calling Entities() again.
	r.mu.Lock()
	r.g.Man.Version = "0.2.0"
	g2 := r.g
	r.mu.Unlock()
	path, err := r.h.Open(g2)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetEntity(ctx, "step", "Simmer for 10 min"); err != nil {
		t.Fatal(err)
	}
	if liveStep.Get() != "Simmer for 10 min" {
		t.Fatalf("live TextSensor held by Home Assistant got %q, want updated state", liveStep.Get())
	}
	after := r.h.Entities()
	for i := range first {
		if after[i] != first[i] {
			t.Errorf("entity %d pointer changed across identical version bump", i)
		}
	}

	// Changing entity metadata (servings Max 12 -> 24) rebuilds that entity on the next Open/Entities.
	r.mu.Lock()
	r.g.Man.Version = "0.3.0"
	r.g.Man.Entities = slices.Clone(r.g.Man.Entities)
	r.g.Man.Entities[2].Max = 24
	g3 := r.g
	r.mu.Unlock()
	r.h.ensureEntities(g3)
	rebuilt := r.h.Entities()
	if rebuilt[3] == first[3] || rebuilt[3].(*esphome.Number).Max != 24 {
		t.Errorf("changed metadata kept stale pointer or Max: same=%v max=%v", rebuilt[3] == first[3], rebuilt[3].(*esphome.Number).Max)
	}
}

func TestFireKeepsWhoseEventItIs(t *testing.T) {
	var got []component.Event
	stop := component.Fire.Listen(func(e component.Event) { got = append(got, e) })
	defer stop()
	d := &device{}
	if err := d.Fire("meals", "step_changed", map[string]string{"step": "3"}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != AddonEvent || got[0].Data["addon"] != "meals" || got[0].Data["name"] != "step_changed" || got[0].Data["step"] != "3" {
		t.Errorf("fired %+v", got)
	}
	if err := d.Fire("meals", "x", map[string]string{"addon": "other"}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("an event posing as another add-on's: %v", err)
	}
}

func TestResample(t *testing.T) {
	in := []int16{0, 100, 200, 300}
	if got := resample(in, 16000, 48000); len(got) != 12 || got[3] != 100 {
		t.Errorf("up: %v", got)
	}
	if got := resample(in, 48000, 48000); len(got) != 4 {
		t.Errorf("same: %v", got)
	}
}

// The whole of it, end to end: an add-on's client against the real server and this device's side,
// with the real timers and keep-awake. Its commands answer Home Assistant's action, its timer is one of
// the device's own, its hold keeps the screen in use until its connection drops, its entity's state
// reaches Home Assistant's entity, its settings reach it when saved, and its removal takes its timers.
func TestEndToEnd(t *testing.T) {
	skipWithoutAddons(t)
	r := newHostRig(t)
	r.g.Man.Entities = append(slices.Clone(r.g.Man.Entities), addonapi.Entity{Domain: addonapi.DomainText, ID: "server", Name: "Server", Max: 20})
	if _, err := r.h.SaveSettings("meals", form(map[string]string{"set_address": "http://mealie.local", "secret_token": "s3cret"})); err != nil {
		t.Fatal(err)
	}
	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	w := c.Welcome()
	if w.Addon != "meals" || w.Settings["token"] != "s3cret" || !slices.Contains(w.Capabilities, "timers") || w.Device.Family != addons.Family() {
		t.Errorf("welcome %+v", w)
	}

	// The add-on answers its commands, and records what else it is told.
	var mu sync.Mutex
	var told []string
	var written []any
	go func() {
		for ev := range c.Events() {
			mu.Lock()
			told = append(told, ev.Event)
			var ec addonapi.EntityCommand
			if ev.Event == addonapi.EventEntityCommand && ev.Decode(&ec) == nil && ec.ID == "server" {
				written = append(written, ec.State)
			}
			mu.Unlock()
			if ev.Event == addonapi.EventCommand {
				var ce addonapi.CommandEvent
				_ = ev.Decode(&ce)
				if ce.Call != 0 {
					_ = c.ReplyCommand(context.Background(), ce.Call, true, "Step two: stir the "+ce.Command)
				}
			}
		}
	}()
	action := r.h.Actions()[0]
	call, _ := esphome.NewCall(map[string]any{"addon": "meals", "command": "next", "args": ""})
	got, err := action.Run(call)
	if err != nil || got.(map[string]string)["text"] != "Step two: stir the next" {
		t.Errorf("addon_command: %v %v", got, err)
	}
	call, _ = esphome.NewCall(map[string]any{"addon": "meals", "command": "step", "args": `{"to":"12345"}`})
	if _, err := action.Run(call); err == nil {
		t.Error("addon_command with an argument past its length")
	}
	call, _ = esphome.NewCall(map[string]any{"addon": "nobody", "command": "next", "args": ""})
	if _, err := action.Run(call); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("addon_command to an add-on not running: %v", err)
	}

	// Its timer is one of the device's own, which it alone can cancel.
	id, err := c.StartTimer(ctx, "rice", 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { timer.Get().CancelAllOwned("meals") })
	if list := timer.Get().OwnedBy("meals", time.Now()); len(list) != 1 || list[0].ID != id {
		t.Errorf("the device's timers: %+v", list)
	}
	other := timer.Get().Start("pasta", time.Hour)
	t.Cleanup(func() { timer.Get().Cancel(other) })
	if err := c.CancelTimer(ctx, other); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("canceling the device's own timer: %v", err)
	}
	// Canceled on the device, the add-on is told.
	timer.Get().Cancel(id)
	eventuallyTrue(t, "the cancel to be told", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Contains(told, addonapi.EventTimer)
	})

	// Its hold keeps the screen in use, until its connection drops.
	if _, err := c.HoldAwake(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	if !keepawake.Held() {
		t.Error("the hold did not reach the screen")
	}

	// Its entity's state reaches Home Assistant's even before Home Assistant has reconnected to list them
	// (Open prepared them before the socket accepted hello), and Entities() hands those same entities out.
	if err := c.SetEntity(ctx, "step", "Chop the onions"); err != nil {
		t.Fatal(err)
	}
	r.h.Entities()
	if ts := r.h.entitiesOf("meals").byID["step"].(*esphome.TextSensor); ts.Get() != "Chop the onions" {
		t.Errorf("the sensor says %q", ts.Get())
	}
	if err := c.SetEntity(ctx, "servings", 40.0); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("a number past its bounds: %v", err)
	}
	// A switch turned in Home Assistant is the add-on's to carry out: it is told.
	r.h.entitiesOf("meals").byID["cooking"].(*esphome.Switch).OnCommand(true)
	eventuallyTrue(t, "the switch to be told", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Contains(told, addonapi.EventEntityCommand)
	})
	// Text written there is the add-on's too, but not what its entity could not hold.
	tx := r.h.entitiesOf("meals").byID["server"].(*esphome.Text)
	tx.OnCommand("two\nlines")
	tx.OnCommand("longer than the twenty characters")
	tx.OnCommand("mealie.local")
	eventuallyTrue(t, "the text to be told", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Equal(written, []any{"mealie.local"})
	})

	// Saved settings reach it.
	if _, err := r.h.SaveSettings("meals", form(map[string]string{"set_address": "http://other"})); err != nil {
		t.Fatal(err)
	}
	eventuallyTrue(t, "the settings to be told", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Contains(told, addonapi.EventSettings)
	})

	// What it was not granted is refused.
	if _, err := c.Speak(ctx, "hello"); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Errorf("speak without the capability: %v", err)
	}

	// Its connection drops: the hold goes with it, the timer does not.
	if _, err := c.StartTimer(ctx, "beans", time.Hour); err != nil {
		t.Fatal(err)
	}
	c.Close()
	eventuallyTrue(t, "the hold to end with the connection", func() bool { return !keepawake.Held() })
	if len(timer.Get().OwnedBy("meals", time.Now())) != 1 {
		t.Error("a dropped connection took the add-on's timer")
	}
	// Removed, its timers go, and its socket.
	r.h.Removed("meals")
	if len(timer.Get().OwnedBy("meals", time.Now())) != 0 {
		t.Error("a removed add-on's timer is left")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the socket outlived the add-on: %v", err)
	}
}

func eventuallyTrue(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited too long for %s", what)
}

// An add-on's audio is not fetched from the device: an address naming it by number is refused before
// anything is fetched.
func TestAddonAudioIsNotFromTheDevice(t *testing.T) {
	d := &device{host: newHostRig(t).h}
	for _, u := range []string{"http://127.0.0.1:8181/x.mp3", "http://[::1]/x.mp3", "http://169.254.1.1/x", "http://a b/x"} {
		if _, err := d.Media("meals", addonapi.OpMediaPlay, addonapi.MediaPlay{URL: u, Kind: addonapi.MediaAudio}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
			t.Errorf("%s: %v", u, err)
		}
	}
}

// An add-on's own sound is never louder than -6 dBFS before the device's volume.
func TestAddonSoundsAreCapped(t *testing.T) {
	loud := []int16{32767, -32768, 100}
	got := capPeak(loud, maxPeak)
	for _, s := range got {
		if s > 16384 || s < -16384 {
			t.Errorf("a sample at %d", s)
		}
	}
	quiet := []int16{100, -200}
	if got := capPeak(quiet, maxPeak); got[1] != -200 {
		t.Error("a quiet sound was changed")
	}
}

// An updated add-on whose manifest adds a new entity can set its initial state right after hello, before
// Home Assistant has reconnected and called Entities() for the new version.
func TestUpdatedAddonSetsNewEntityBeforeRelist(t *testing.T) {
	skipWithoutAddons(t)
	r := newHostRig(t)
	r.h.Entities() // 0.1.0's entities cached

	r.mu.Lock()
	r.g.Man.Version = "0.2.0"
	r.g.Man.Entities = append(slices.Clone(r.g.Man.Entities),
		addonapi.Entity{Domain: addonapi.DomainBinarySensor, ID: "paused", Name: "Paused"})
	g2 := r.g
	r.mu.Unlock()

	path, err := r.h.Open(g2)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetEntity(ctx, "paused", true); err != nil {
		t.Fatalf("setting new entity before Entities() relist: %v", err)
	}
	ents := r.h.Entities()
	var found *esphome.BinarySensor
	for _, e := range ents {
		if e.Object() == "addon_meals_paused" {
			found = e.(*esphome.BinarySensor)
		}
	}
	if found == nil || !found.Get() {
		t.Fatalf("new entity after relist: %+v", found)
	}
}

// Ring look selects and the Turn screen select are told when the installed add-on list changes: when
// add-ons load/relist, when a turn.style add-on opens, and when an add-on is removed.
func TestTurnStylesNotifyOnAddonListChange(t *testing.T) {
	skipWithoutAddons(t)
	r := newHostRig(t)
	oldLooks := led.InstalledLooks
	stopRelist := r.h.startTurn()
	t.Cleanup(func() {
		stopRelist()
		led.InstalledLooks = oldLooks
	})

	var ringHits, turnHits int
	stopRing := led.LooksChanged.Listen(func(struct{}) { ringHits++ })
	stopTurn := TurnStylesChanged.Listen(func(struct{}) { turnHits++ })
	t.Cleanup(func() {
		stopRing()
		stopTurn()
	})

	component.Relist.Emit(struct{}{})
	if ringHits != 1 || turnHits != 1 {
		t.Fatalf("after Relist: ring=%d turn=%d, want 1, 1", ringHits, turnHits)
	}

	r.mu.Lock()
	r.g.Man.Capabilities = append(slices.Clone(r.g.Man.Capabilities), addonapi.CapTurnStyle)
	r.g.Agreed.Capabilities = append(slices.Clone(r.g.Agreed.Capabilities), addonapi.CapTurnStyle)
	g := r.g
	r.mu.Unlock()
	if _, err := r.h.Open(g); err != nil {
		t.Fatal(err)
	}
	if ringHits != 2 || turnHits != 2 {
		t.Fatalf("after Open with turn.style: ring=%d turn=%d, want 2, 2", ringHits, turnHits)
	}

	r.h.Removed("meals")
	if ringHits != 3 || turnHits != 3 {
		t.Fatalf("after Removed: ring=%d turn=%d, want 3, 3", ringHits, turnHits)
	}
}

// Two add-ons with the same display name must keep a stable order regardless of the order grants
// arrive in, so neither swaps between the plain label and the "[id]" suffix on a refresh.
func TestSkinAddonsTieBreaksOnID(t *testing.T) {
	r := newHostRig(t)
	grant := func(id string) addons.APIGrant {
		caps := []string{addonapi.CapScreenSkin}
		return addons.APIGrant{
			ID:     id,
			Man:    catalog.Manifest{ID: id, Capabilities: caps},
			Agreed: catalog.Asks{Capabilities: caps},
		}
	}
	alpha, beta := grant("alpha"), grant("beta")
	r.h.names = func() map[string]string {
		return map[string]string{"alpha": "Paper", "beta": "paper"}
	}
	want := []SkinAddon{{ID: "alpha", Name: "Paper"}, {ID: "beta", Name: "paper"}}

	for name, order := range map[string][]addons.APIGrant{
		"alpha then beta": {alpha, beta},
		"beta then alpha": {beta, alpha},
	} {
		r.h.grants = func() []addons.APIGrant { return order }
		if got := r.h.SkinAddons(); !slices.Equal(got, want) {
			t.Errorf("%s: SkinAddons() = %+v, want %+v", name, got, want)
		}
	}
}

// skipWithoutAddons skips a test of what only a device that runs add-ons offers: the Panel build has no
// add-ons (Android does not let an app run a program it downloaded), so the API there makes no entities
// and no addon_command action, and has nothing to serve.
func skipWithoutAddons(t *testing.T) {
	t.Helper()
	if !addons.Supported() {
		t.Skip("this build runs no add-ons")
	}
}
