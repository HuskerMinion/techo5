//go:build panel

package addons

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
)

// The memory the wasm host costs: the decode of a module is the expensive part (about 24 times
// the module's size under the interpreter, measured on a Panel), so it is compiled once and kept
// across the add-on's restarts, freed when the supervisor is done with it, bounded by a size cap
// at the door, and weighed at its real cost against the memory the device has before the first
// start — on the dev path, where no install-time check sits behind it, that last one is the only
// bound there is.

// miniExitWasm is a module that exits with status 1 the moment it starts: a crash, as an add-on
// that dies on startup would.
func miniExitWasm(t *testing.T) []byte {
	t.Helper()
	var c miniCode
	c.i32(1)
	c.call(0) // proc_exit(1)
	return miniWasm([]miniType{{params: miniI32}}, []miniImport{{"proc_exit", 0}}, nil, c.Bytes(), nil)
}

// A crash-looping add-on pays the decode once, not once per restart: the compiled module is kept
// while the supervisor keeps restarting it, and goes when it gives up after five crashes in a
// row — the card says how to try again, and nothing of the module is held afterwards. This is
// the churn the Panel measurements plateaued on.
func TestWasmCrashLoopCompilesOnceAndFreesAfterGivingUp(t *testing.T) {
	r := newRig(t)
	start = runWasm // the real host: this is about what it compiles and what it frees
	dir := devDir(t)
	addon := devAddon(t, dir, "meals", catalog.Manifest{Version: "0.1.0", MemoryMB: 8})
	code := miniExitWasm(t)
	if err := os.WriteFile(filepath.Join(addon, "meals.wasm"), code, 0o644); err != nil {
		t.Fatal(err)
	}
	wasmCompiles.Store(0)
	r.run()
	// Five quick crashes: the module exits the moment it starts, so every restart is a real run
	// of the real host; the backoff waits are moved on by hand.
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); {
		if r.state("meals").State == StateGaveUp {
			break
		}
		eventually(t, "a wait or giving up", func() bool {
			return r.clock.pending(time.Hour) > 0 || r.state("meals").State == StateGaveUp
		})
		if r.state("meals").State == StateGaveUp {
			break
		}
		r.clock.Advance(time.Minute) // past this backoff, whatever it had grown to
	}
	if got := r.state("meals").State; got != StateGaveUp {
		t.Fatalf("state %s, want %s after five crashes", got, StateGaveUp)
	}
	if !strings.Contains(r.state("meals").Problem, "5 times") {
		t.Errorf("the card does not say it gave up after five: %q", r.state("meals").Problem)
	}
	if n := wasmCompiles.Load(); n != 1 {
		t.Errorf("the module was compiled %d times across the crash loop, want 1", n)
	}
	wasmImagesMu.Lock()
	_, held := wasmImages[filepath.Join(addon, "meals.wasm")]
	wasmImagesMu.Unlock()
	if held {
		t.Error("the compiled module is still held after the supervisor gave up")
	}
}

// A module bigger than the cap is not read at all: the interpreter's cost grows with the
// module's size, so an unbounded module is an unbounded daemon. The dev folder skips it at load,
// and the host refuses it whatever path a module came by.
func TestWasmModuleTooBig(t *testing.T) {
	old := maxModuleMB
	maxModuleMB = 1
	t.Cleanup(func() { maxModuleMB = old })
	r := newRig(t)
	dir := devDir(t)
	big := devAddon(t, dir, "big", catalog.Manifest{Version: "0.1.0", MemoryMB: 8})
	if err := os.WriteFile(filepath.Join(big, "big.wasm"), make([]byte, 2<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	devAddon(t, dir, "small", catalog.Manifest{Version: "0.1.0", MemoryMB: 8})
	r.run()
	r.waitState("small", StateRunning)
	if got := r.state("big"); got.ID != "" {
		t.Errorf("a module over the size cap was loaded: %+v", got)
	}
}

// The memory check before a start weighs what the module really costs the daemon — its cap plus
// the interpreter's decode of it, about 24 times its size — not just the cap its manifest names.
// A 6 MB module under an 8 MB cap is about 152 MB of daemon: a device with 200 MB free says no
// before the first start, and says it in the real number. The thin module, whose decode is a
// megabyte, fits and runs.
func TestWasmMemoryCheckWeighsTheRealCost(t *testing.T) {
	r := newRig(t)
	memAvailableMB = func() (int, error) { return 200, nil }
	dir := devDir(t)
	fat := devAddon(t, dir, "fat", catalog.Manifest{Version: "0.1.0", MemoryMB: 8})
	if err := os.WriteFile(filepath.Join(fat, "fat.wasm"), make([]byte, 6<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	devAddon(t, dir, "thin", catalog.Manifest{Version: "0.1.0", MemoryMB: 8})
	r.run()
	r.waitState("thin", StateRunning)
	r.waitState("fat", StateNoMemory)
	if why := r.state("fat").Problem; !strings.Contains(why, "152 MB") {
		t.Errorf("the refusal says %q, want the real cost: cap plus decode", why)
	}
}
