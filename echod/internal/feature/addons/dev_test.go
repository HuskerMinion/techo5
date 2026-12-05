package addons

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// devDir points the dev folder at an empty one of this test's own.
func devDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "addons-dev")
	old := DevRoot
	DevRoot = dir
	t.Cleanup(func() { DevRoot = old })
	return dir
}

// devAddon drops one add-on in the dev folder the way the owner would: a folder of its id, its
// addon.json, and its program beside it.
func devAddon(t *testing.T, dir, id string, man catalog.Manifest) string {
	t.Helper()
	d := filepath.Join(dir, id)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if man.ID == "" {
		man.ID = id
	}
	if len(man.Command) == 0 {
		man.Command = []string{id + ".wasm"}
	}
	b, _ := json.Marshal(man)
	if err := os.WriteFile(filepath.Join(d, "addon.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, man.Command[0]), []byte("\x00asm\x01\x00\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

// A folder in the dev folder is loaded as an installed add-on is: it shows up, it runs, its program
// is the file beside its manifest, and everything its manifest declares is granted without a box —
// putting the folder there was the agreement. And nothing is written into the owner's folder.
func TestDevAddonIsLoadedAndRuns(t *testing.T) {
	r := newRig(t)
	dir := devDir(t)
	devAddon(t, dir, "meals", catalog.Manifest{Version: "0.1.0", MemoryMB: 8, API: 1,
		Capabilities: []string{"speak", "commands"}, Commands: []addonapi.Command{{Name: "next"}}})
	r.run()
	r.waitState("meals", StateRunning)

	sp := r.procs.last().spec
	if sp.Path != filepath.Join(dir, "meals", "meals.wasm") {
		t.Errorf("started %s, want the program beside its addon.json", sp.Path)
	}
	if _, err := os.Stat(filepath.Join(dir, "meals", "installed.json")); !os.IsNotExist(err) {
		t.Error("the daemon wrote a record into the owner's folder")
	}
	st := r.state("meals")
	if !st.Enabled {
		t.Error("a dev add-on does not start switched on")
	}

	// The grant is everything the manifest declares, and it is served from the dev folder.
	if g, ok := r.m.APIGrantOf("meals"); !ok {
		t.Error("the dev add-on speaks no API grant")
	} else if g.Dir != filepath.Join(dir, "meals") || g.BinDir != filepath.Join(dir, "meals") {
		t.Errorf("grant folders: %+v", g)
	} else if len(g.Agreed.Capabilities) != 2 {
		t.Errorf("agreed: %+v, want everything the manifest declares", g.Agreed)
	}

	// Stopping it holds for the run and writes no record: the folder is the owner's.
	if err := r.m.Stop("meals"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "meals", "installed.json")); !os.IsNotExist(err) {
		t.Error("stopping a dev add-on wrote into the owner's folder")
	}

	// Removing it stops and forgets it, and touches no file of it: the folder is the owner's, and
	// deleting the folder is the removal that lasts.
	if err := r.m.Remove("meals", false); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(dir, "meals", "meals.wasm")) || !exists(filepath.Join(dir, "meals", "addon.json")) {
		t.Error("removing a dev add-on deleted the owner's files")
	}
	if len(r.m.Installed()) != 0 {
		t.Error("still listed after removal")
	}
}

// What the dev folder holds that should not run is left alone with a line in the log: a manifest
// that does not read, a manifest that is another one's, a program that is not there, a manifest
// asking for root on a device that cannot give it, and an id already installed.
func TestDevFolderSkipsWhatItShould(t *testing.T) {
	r := newRig(t)
	dir := devDir(t)
	_ = os.MkdirAll(filepath.Join(dir, "nojson"), 0o755)
	devAddon(t, dir, "wrongid", catalog.Manifest{ID: "someone-else", Version: "0.1.0", MemoryMB: 8})
	noprogram := filepath.Join(dir, "noprogram")
	_ = os.MkdirAll(noprogram, 0o755)
	b, _ := json.Marshal(catalog.Manifest{ID: "noprogram", Version: "0.1.0", MemoryMB: 8, Command: []string{"gone.wasm"}})
	if err := os.WriteFile(filepath.Join(noprogram, "addon.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	devAddon(t, dir, "wantsroot", catalog.Manifest{Version: "0.1.0", MemoryMB: 8, Root: true})
	r.run()
	for _, id := range []string{"nojson", "wrongid", "noprogram", "wantsroot"} {
		for _, st := range r.m.Installed() {
			if st.ID == id {
				t.Errorf("%s was loaded", id)
			}
		}
	}
}
