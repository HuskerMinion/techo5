package detect

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// picky is a fake engine that will not load a model whose file says "bad model", nor anything once
// down is set.
type picky struct {
	fake
	down *atomic.Bool
}

func (p *picky) load(m wake.Model) error {
	if b, _ := os.ReadFile(m.Path); bytes.Equal(b, []byte("bad model")) || p.down.Load() {
		return errors.New("will not load")
	}
	return p.fake.load(m)
}

// pickyEngines has every engine built from here on a picky one, and reports the switch that turns
// them all down.
func pickyEngines(t *testing.T) *atomic.Bool {
	t.Helper()
	down := &atomic.Bool{}
	was := build
	build = func(wake.Kind) (backend, error) { return &picky{fake{loaded: map[string]float64{}}, down}, nil }
	t.Cleanup(func() { build = was })
	return down
}

// replacing writes model over "alfred" as a replacement sent from the setup page would, with an undo
// that puts the old file back (or fails with undoErr), and counts the undos.
func replacing(d *Detect, model string, undos *int, undoErr error) func() (string, func() error) {
	path := filepath.Join(d.lib.Dir(), "alfred.tflite")
	return func() (string, func() error) {
		old, _ := os.ReadFile(path)
		_ = os.WriteFile(path, []byte(model), 0o644)
		return "alfred", func() error {
			*undos++
			if undoErr != nil {
				return undoErr
			}
			return os.WriteFile(path, old, 0o644)
		}
	}
}

// A model sent from the setup page under an id a slot is running is what the slot then runs: the slot
// is cleared and loaded again, so the owner need not choose another word and back.
func TestASwapLoadsTheNewModelInTheRunningSlot(t *testing.T) {
	d, built := refreshing(t)
	undos := 0
	if _, changed, err := d.swapLocked(replacing(d, "new model", &undos, nil)); err != nil || changed || undos != 0 {
		t.Fatalf("swap = %v, %v with %d undos; want taken, nothing moved", changed, err, undos)
	}
	if *built != 2 || !d.engine.slots[0].loaded {
		t.Errorf("%d engines built, slot 1 loaded=%v; want a second engine for the new model, listening", *built, d.engine.slots[0].loaded)
	}
}

// A replacement for an id no slot runs only writes the files: nothing is loaded again.
func TestASwapOfAWordNotRunningLoadsNothing(t *testing.T) {
	d, built := refreshing(t)
	if running, changed, err := d.swapLocked(func() (string, func() error) { return "hey_other", nil }); err != nil || changed || running != nil || *built != 1 {
		t.Errorf("swap = %v, %v, %v after %d builds; want nothing loaded again", running, changed, err, *built)
	}
}

// A slot the engine refused stays off when its word is replaced: the device was not listening for it,
// and a replacement does not start it, nor any other word the selection asked for and did not get.
func TestASwapLeavesRefusedSlotsOff(t *testing.T) {
	dir := t.TempDir()
	for _, w := range []struct{ id, model string }{{"alfred", "bad model"}, {"bob", "bad model"}, {"carl", "good model"}} {
		_ = os.WriteFile(filepath.Join(dir, w.id+".tflite"), []byte(w.model), 0o644)
		_ = os.WriteFile(filepath.Join(dir, w.id+".json"), []byte(`{"type":"micro","wake_word":"`+w.id+`","model":"`+w.id+`.tflite"}`), 0o644)
	}
	pickyEngines(t)
	busy, _ := fixture(t, warm{0: true, 1: true})
	d := &Detect{engine: New(2, nil), busy: busy, lib: wake.NewLibrary(dir)}
	if got := d.load([]string{"alfred", "bob"}); len(got) != 0 {
		t.Fatalf("loaded %v, want both refused", got)
	}
	// Both would load now; a reload of the whole selection would start them.
	_ = os.WriteFile(filepath.Join(dir, "bob.tflite"), []byte("good model"), 0o644)

	undos := 0
	if _, _, err := d.swapLocked(replacing(d, "new model", &undos, nil)); err != nil {
		t.Fatal(err)
	}
	if d.engine.slots[0].loaded || d.engine.slots[1].loaded {
		t.Errorf("slots loaded %v, %v after a swap; want both still off", d.engine.slots[0].loaded, d.engine.slots[1].loaded)
	}
}

// A new model the engine will not load is undone and the old one loaded again, so the device goes on
// listening for the word it had, and says so.
func TestASwapTheEngineRefusesPutsTheOldModelBack(t *testing.T) {
	d, _ := refreshing(t)
	pickyEngines(t)

	undos := 0
	_, changed, err := d.swapLocked(replacing(d, "bad model", &undos, nil))
	if !errors.Is(err, wake.ErrKeptOld) || changed || undos != 1 {
		t.Fatalf("swap = %v, %v with %d undos; want the old one kept, undone once", changed, err, undos)
	}
	if !d.engine.slots[0].loaded {
		t.Error("slot 1 is off; want the old model listening again")
	}
	if b, _ := os.ReadFile(filepath.Join(d.lib.Dir(), "alfred.tflite")); !bytes.Equal(b, []byte("old model")) {
		t.Errorf("on disk %q, want the old model", b)
	}
}

// When the old model will not load again either, or cannot be put back, the slot is off and the error
// says so, rather than promising the old word is still listened for.
func TestASwapThatCannotGoBackSaysTheSlotIsOff(t *testing.T) {
	for _, c := range []struct {
		name    string
		undoErr error
		want    func(error) bool
	}{
		{"old refused too", nil, func(err error) bool { return errors.Is(err, wake.ErrNeitherLoads) }},
		{"put back failed", errors.New("disk full"), func(err error) bool {
			return err != nil && bytes.Contains([]byte(err.Error()), []byte("disk full")) && bytes.Contains([]byte(err.Error()), []byte("is off"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, _ := refreshing(t)
			down := pickyEngines(t)
			down.Store(true)

			undos := 0
			running, changed, err := d.swapLocked(replacing(d, "new model", &undos, c.undoErr))
			if !c.want(err) || !changed || undos != 1 {
				t.Fatalf("swap = %v, %v, %v with %d undos", running, changed, err, undos)
			}
			if d.engine.slots[0].loaded || slices.Contains(running, "alfred") {
				t.Errorf("slot 1 loaded=%v, running %v; want it off and not reported running", d.engine.slots[0].loaded, running)
			}
		})
	}
}
