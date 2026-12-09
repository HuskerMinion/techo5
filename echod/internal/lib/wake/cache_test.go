package wake

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// put writes a model and, unless the manifest is empty, a sidecar beside it.
func put(t *testing.T, dir, id, manifest string, bytes int) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, id+".tflite"), make([]byte, bytes), 0o644); err != nil {
		t.Fatal(err)
	}
	if manifest == "" {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCachedIsWhatNoSlotWants(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "glados", "", 100)
	put(t, dir, "hey_jarvis", `{"wake_word":"Hey Jarvis"}`, 200)
	put(t, dir, "wall-e", "", 400)

	stale, bytes := Cached(dir, []string{"hey_jarvis"})
	if len(stale) != 2 {
		t.Fatalf("%d cached, want the two nothing is listening for", len(stale))
	}
	// The manifest counts too, so only the two unused models and neither of their sizes is the
	// selected one's.
	if bytes != 500 {
		t.Errorf("cached %d bytes, want 500", bytes)
	}

	for _, m := range stale {
		if m.ID == "hey_jarvis" {
			t.Error("the model a slot is listening for was counted as cache")
		}
	}
}

func TestPurgeLeavesWhatIsInUse(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "glados", `{"wake_word":"GLaDOS"}`, 100)
	put(t, dir, "hey_jarvis", "", 200)

	gone, freed := Purge(dir, []string{"hey_jarvis"})
	if gone != 1 {
		t.Errorf("deleted %d models, want 1", gone)
	}
	if freed == 0 {
		t.Error("freed nothing")
	}

	if _, err := os.Stat(filepath.Join(dir, "hey_jarvis.tflite")); err != nil {
		t.Errorf("the model in use was deleted: %v", err)
	}
	for _, name := range []string{"glados.tflite", "glados.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s survived the purge", name)
		}
	}
}

// Nothing selected means everything is cache, which is the whole point of the button: a device left
// with no wake word should not be holding a directory of models.
func TestPurgeWithNothingSelected(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "glados", "", 100)
	put(t, dir, "wall-e", "", 100)

	if gone, _ := Purge(dir, nil); gone != 2 {
		t.Errorf("deleted %d models, want both", gone)
	}

	// An empty directory is not an error: a device with no models is the state a new one starts in, and
	// it still has to reach Home Assistant to be offered its first.
	left, err := Installed(dir)
	if err != nil {
		t.Errorf("Installed on an emptied directory: %v", err)
	}
	if len(left) != 0 {
		t.Errorf("Installed found %d models in an emptied directory", len(left))
	}
}

// Purge deletes what a manifest points at, and a manifest is JSON that came from Home Assistant or
// was copied onto the device by hand. One naming a file outside the model directory is ignored, so
// the purge can only ever delete inside it.
func TestPurgeWillNotDeleteOutsideTheModelDirectory(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "models")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	outside := filepath.Join(home, "state.json")
	if err := os.WriteFile(outside, []byte("the device's settings"), 0o600); err != nil {
		t.Fatal(err)
	}

	put(t, dir, "glados", `{"wake_word":"GLaDOS","model":"../state.json"}`, 100)

	Purge(dir, nil)

	if _, err := os.Stat(outside); err != nil {
		t.Errorf("a manifest naming ../state.json had it deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "glados.tflite")); !os.IsNotExist(err) {
		t.Error("the model itself survived the purge")
	}
}

// The same manifest must not send the engine off to load something outside the directory either.
func TestAManifestCannotNameAModelOutsideTheDirectory(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "glados", `{"wake_word":"GLaDOS","model":"../../etc/passwd"}`, 100)

	models, err := Installed(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 {
		t.Fatalf("%d models installed, want 1", len(models))
	}
	if want := filepath.Join(dir, "glados.tflite"); models[0].Path != want {
		t.Errorf("model path is %q, want the file named after the id (%q)", models[0].Path, want)
	}
}

// A removal deletes the manifest before the model. Stopped between the two, it leaves a model with no
// manifest, which is only a model; the other way round it would leave a manifest saying the page sent
// it, which would label whatever model next took the id.
func TestRemoveDeletesTheManifestFirst(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "hey_computer", "", 100)
	// A manifest that will not delete: a directory with something in it.
	if err := os.MkdirAll(filepath.Join(dir, "hey_computer.json", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := Model{ID: "hey_computer", Path: filepath.Join(dir, "hey_computer.tflite")}
	if err := remove(dir, m); err == nil {
		t.Fatal("removed a manifest that cannot be deleted")
	}
	if _, err := os.Stat(m.Path); err != nil {
		t.Error("the model went before its manifest")
	}
}

// Stock wake words the image carries (and retired ones left on userdata) are never counted as cache
// and never deleted by Purge, even when no slot is listening for them. A retired image word is not
// stock any more: once nothing listens for it, Purge clears it as it did before stock words were kept.
func TestPurgeSparesImageWords(t *testing.T) {
	dir := t.TempDir()

	stockBytes := []byte("stock okay_nabu stand-in")
	stockSum := sha256.Sum256(stockBytes)
	stockHash := hex.EncodeToString(stockSum[:])
	shipped[stockHash] = true
	t.Cleanup(func() { delete(shipped, stockHash) })

	if err := os.WriteFile(filepath.Join(dir, "okay_nabu.tflite"), stockBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "okay_nabu.json"), []byte(`{"wake_word":"Okay Nabu","model":"okay_nabu.tflite"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	retiredBytes := []byte("retired terminator stand-in")
	retiredSum := sha256.Sum256(retiredBytes)
	retiredHash := hex.EncodeToString(retiredSum[:])
	retired[retiredHash] = true
	t.Cleanup(func() { delete(retired, retiredHash) })
	if err := os.WriteFile(filepath.Join(dir, "terminator.tflite"), retiredBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	put(t, dir, "my_word", `{"wake_word":"My Word","techo5_uploaded":true}`, 150)
	put(t, dir, "ha_in_use", `{"wake_word":"HA In Use","techo5_home_assistant":true}`, 180)
	put(t, dir, "ha_stale", `{"wake_word":"HA Stale","techo5_home_assistant":true}`, 220)

	stale, bytes := Cached(dir, []string{"ha_in_use"})
	ids := map[string]bool{}
	for _, m := range stale {
		ids[m.ID] = true
	}
	if len(stale) != 2 || !ids["ha_stale"] || !ids["terminator"] {
		t.Fatalf("Cached = %+v, want ha_stale and the retired terminator", stale)
	}
	if bytes == 0 {
		t.Error("cached bytes = 0, want ha_stale's and terminator's size")
	}

	gone, freed := Purge(dir, []string{"ha_in_use"})
	if gone != 2 || freed != bytes {
		t.Errorf("Purge = (%d, %d), want (2, %d)", gone, freed, bytes)
	}
	if _, err := os.Stat(filepath.Join(dir, "terminator.tflite")); !os.IsNotExist(err) {
		t.Error("the unused retired word survived purge")
	}
	for _, keep := range []string{"okay_nabu.tflite", "okay_nabu.json", "my_word.tflite", "ha_in_use.tflite"} {
		if _, err := os.Stat(filepath.Join(dir, keep)); err != nil {
			t.Errorf("%s did not survive purge: %v", keep, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "ha_stale.tflite")); !os.IsNotExist(err) {
		t.Error("unused Home Assistant model survived purge")
	}
}
