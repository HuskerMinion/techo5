package addons

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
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
	return devAddonFile(t, dir, id, man, []byte("\x00asm\x01\x00\x00\x00"))
}

// devAddonFile is devAddon with the program's bytes given: what sits beside the addon.json is
// whatever the owner dropped there.
func devAddonFile(t *testing.T, dir, id string, man catalog.Manifest, program []byte) string {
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
	if err := os.WriteFile(filepath.Join(d, man.Command[0]), program, 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}
