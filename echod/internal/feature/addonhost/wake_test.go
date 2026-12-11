package addonhost

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

func newTestHostWake(t *testing.T, names map[string]string) (*Host, *wake.Library, *[wakeword.Slots]*wake.Model, *sync.Mutex, *atomic.Int32, *[]config.WakeWord) {
	t.Helper()
	dir := t.TempDir()
	// Put one built-in word on disk so we can verify disk-phrase conflict and library integration.
	if err := os.WriteFile(filepath.Join(dir, "okay_nabu.tflite"), []byte("model"), 0o644); err != nil {
		t.Fatal(err)
	}
	lib := wake.NewLibrary(dir)

	h := newHost(t.TempDir(), func() string { return t.TempDir() }, func(uint32) bool { return true }, &device{})
	h.names = func() map[string]string { return names }

	var slotsMu sync.Mutex
	var activeSlots [wakeword.Slots]*wake.Model
	var reconnects atomic.Int32
	saved := []config.WakeWord{{}, {}}

	dev := wakeDevice{
		lib: lib,
		reconcile: func() {
			slotsMu.Lock()
			defer slotsMu.Unlock()
			avail := lib.AssistantModels()
			for i := range wakeword.Slots {
				activeSlots[i] = nil
				if i < len(saved) && saved[i].ID != "" {
					if m, ok := wake.Find(avail, saved[i].ID); ok && m.Kind == wake.KindAddon && saved[i].Addon == m.Addon {
						mc := m
						activeSlots[i] = &mc
					}
				}
			}
		},
		activeSlots: func() [wakeword.Slots]*wake.Model {
			slotsMu.Lock()
			defer slotsMu.Unlock()
			return activeSlots
		},
		slotOf: func(addonID, globalID string) (int, bool) {
			slotsMu.Lock()
			defer slotsMu.Unlock()
			for i, m := range activeSlots {
				if m != nil && m.ID == globalID && m.Addon == addonID {
					return i + 1, true
				}
			}
			return 0, false
		},
		report: func(addonID, globalID string, score, cutoff float64, endAt time.Time, endSample uint64) (int, string) {
			slotsMu.Lock()
			defer slotsMu.Unlock()
			for i, m := range activeSlots {
				if m != nil && m.ID == globalID && m.Addon == addonID {
					return i + 1, ""
				}
			}
			return 0, "wake word is not selected in any slot"
		},
		reconnect:  func() { reconnects.Add(1) },
		savedSlots: func() []config.WakeWord { return slices.Clone(saved) },
		clearSlotID: func(slot int) error {
			saved[slot].ID = ""
			saved[slot].Addon = ""
			return nil
		},
		reconnectWait: 20 * time.Millisecond,
	}
	h.startWakeWith(dev)
	return h, lib, &activeSlots, &slotsMu, &reconnects, &saved
}

// Registration enforces per-add-on (8) and device-wide (16) limits, formats "<phrase> (<Add-on>)",
// rejects case-folded duplicate phrases and colliding global IDs, updates in place on re-register,
// and coalesces Home Assistant reconnects.
func TestWakeRegistryLimitsAndFormatting(t *testing.T) {
	h, lib, _, _, reconnects, _ := newTestHostWake(t, map[string]string{
		"wake-a": "Wake A",
		"wake-b": "Wake B",
		"wake-c": "Wake C",
		"wake_a": "Wake A Underscore",
	})
	w := h.wake

	// Register 8 words on wake-a; 9th is refused with busy.
	for i := range addonapi.MaxWakeWordsPerAddon {
		id := fmt.Sprintf("w_%d", i)
		res, err := w.Register("wake-a", addonapi.WakeRegister{ID: id, Phrase: fmt.Sprintf("Phrase %d", i), Languages: []string{"en"}})
		if err != nil {
			t.Fatalf("register %d: %v", i, err)
		}
		if res.WakeWordID != fmt.Sprintf("addon_wake_a_w_%d", i) || res.Phrase != fmt.Sprintf("Phrase %d (Wake A)", i) {
			t.Fatalf("unexpected register result: %+v", res)
		}
	}
	if _, err := w.Register("wake-a", addonapi.WakeRegister{ID: "ninth", Phrase: "Ninth"}); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("9th word on wake-a: got %v, want busy", err)
	}

	// Re-registering an existing ID updates in place without hitting the 8-word cap.
	res, err := w.Register("wake-a", addonapi.WakeRegister{ID: "w_0", Phrase: "Updated Zero", Tail: true, Languages: []string{"en", "de"}})
	if err != nil || res.Phrase != "Updated Zero (Wake A)" {
		t.Fatalf("in-place update: res=%+v err=%v", res, err)
	}

	// Case-folded duplicate phrase on the same add-on is refused with bad_request.
	if _, err := w.Register("wake-a", addonapi.WakeRegister{ID: "w_1", Phrase: "updated zero"}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("duplicate phrase: got %v, want bad_request", err)
	}

	// Global ID collision between wake-a and wake_a (both map to addon_wake_a_w_0) is refused.
	if _, err := w.Register("wake_a", addonapi.WakeRegister{ID: "w_0", Phrase: "Other"}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("global id collision: got %v, want bad_request", err)
	}

	// Fill 8 more on wake-b (total 16); 17th on wake-c is refused with busy.
	for i := range addonapi.MaxWakeWordsPerAddon {
		if _, err := w.Register("wake-b", addonapi.WakeRegister{ID: fmt.Sprintf("b_%d", i), Phrase: fmt.Sprintf("Beta %d", i)}); err != nil {
			t.Fatalf("wake-b register %d: %v", i, err)
		}
	}
	if _, err := w.Register("wake-c", addonapi.WakeRegister{ID: "c_0", Phrase: "Gamma 0"}); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("17th total word: got %v, want busy", err)
	}

	// All 16 words are present in wake.Library.AddonModels().
	if got := len(lib.AddonModels()); got != addonapi.MaxWakeWordsTotal {
		t.Fatalf("AddonModels = %d, want %d", got, addonapi.MaxWakeWordsTotal)
	}

	// Coalesced reconnect fires once after the burst rather than 16 times.
	time.Sleep(60 * time.Millisecond)
	if got := reconnects.Load(); got != 1 {
		t.Fatalf("coalesced reconnect count = %d, want 1", got)
	}
}

// Drop keeps state.json intact so a restarted add-on gets its slot back, while wakeClearSaved
// (remove or capability drop) clears state.json only when a slot belongs to that add-on.
func TestWakeLifecycleDropAndClearSaved(t *testing.T) {
	h, lib, _, _, _, saved := newTestHostWake(t, map[string]string{"custom-wake": "Custom Wake"})
	w := h.wake

	// Pre-select the add-on's wake word in slot 1 (simulating boot with saved state.json).
	(*saved)[0] = config.WakeWord{ID: "addon_custom_wake_alexa", Addon: "custom-wake"}

	res, err := w.Register("custom-wake", addonapi.WakeRegister{ID: "alexa", Phrase: "Alexa"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Active || res.Slot != 1 {
		t.Fatalf("restored saved word: active=%v slot=%d, want true/1", res.Active, res.Slot)
	}

	// Report succeeds while selected, returns not_found for unknown local ID.
	repRes, err := w.Report("custom-wake", serve.WakeReport{LocalID: "alexa", Score: 0.9, Cutoff: 0.8})
	if err != nil || !repRes.Accepted || repRes.Slot != 1 {
		t.Fatalf("Report = (%+v, %v), want accepted slot 1", repRes, err)
	}
	if _, err := w.Report("custom-wake", serve.WakeReport{LocalID: "unknown", Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeNotFound {
		t.Fatalf("unknown Report: got %v, want not_found", err)
	}

	// Drop (crash/stop/disable) removes from library and deactivates slot, keeping state.json.
	w.Drop("custom-wake")
	if len(lib.AddonModels()) != 0 {
		t.Fatal("AddonModels not empty after Drop")
	}
	if (*saved)[0].ID != "addon_custom_wake_alexa" || (*saved)[0].Addon != "custom-wake" {
		t.Fatalf("Drop modified saved slot: %+v", (*saved)[0])
	}

	// Re-registering restores slot 1 automatically.
	res, err = w.Register("custom-wake", addonapi.WakeRegister{ID: "alexa", Phrase: "Alexa"})
	if err != nil || !res.Active || res.Slot != 1 {
		t.Fatalf("re-register after Drop: res=%+v err=%v", res, err)
	}

	// Unregistering removes the word and refuses reports.
	if err := w.Unregister("custom-wake", "alexa"); err != nil {
		t.Fatal(err)
	}
	if err := w.Unregister("custom-wake", "alexa"); addonapi.CodeOf(err) != addonapi.CodeNotFound {
		t.Fatalf("second Unregister: got %v, want not_found", err)
	}

	// wakeClearSaved clears state.json for custom-wake, and ignores unrelated slots.
	(*saved)[1] = config.WakeWord{ID: "okay_nabu"}
	h.wakeClearSaved("custom-wake")
	if (*saved)[0].ID != "" || (*saved)[0].Addon != "" || (*saved)[1].ID != "okay_nabu" {
		t.Fatalf("after wakeClearSaved: saved = %+v, want [{} {ID:okay_nabu}]", *saved)
	}
}

// wakeClearSaved matches by recorded owner, never by ID prefix, so starting or removing add-on
// "custom" never wipes "custom-wake"'s saved choice in state.json.
func TestWakeClearSavedDoesNotCollideByPrefix(t *testing.T) {
	h, _, _, _, _, saved := newTestHostWake(t, map[string]string{
		"custom":      "Custom",
		"custom-wake": "Custom Wake",
	})
	(*saved)[0] = config.WakeWord{ID: "addon_custom_wake_alexa", Addon: "custom-wake"}
	(*saved)[1] = config.WakeWord{ID: "addon_custom_hey", Addon: "custom"}

	h.wakeClearSaved("custom")
	if (*saved)[0].ID != "addon_custom_wake_alexa" || (*saved)[0].Addon != "custom-wake" {
		t.Fatalf("clearing \"custom\" wiped \"custom-wake\" slot: %+v", (*saved)[0])
	}
	if (*saved)[1].ID != "" || (*saved)[1].Addon != "" {
		t.Fatalf("clearing \"custom\" did not clear its own slot: %+v", (*saved)[1])
	}

	h.wakeClearSaved("custom-wake")
	if (*saved)[0].ID != "" || (*saved)[0].Addon != "" {
		t.Fatalf("clearing \"custom-wake\" did not clear its slot: %+v", (*saved)[0])
	}
}

// After add-on "a-b" stops while its word "c" (addon_a_b_c) is saved in state.json, another add-on
// "a" cannot register "b_c" (which also maps to addon_a_b_c) to hijack the owner's saved slot.
func TestWakeIDCollisionAfterOwnerStops(t *testing.T) {
	h, _, _, _, _, saved := newTestHostWake(t, map[string]string{
		"a-b": "Add-on AB",
		"a":   "Add-on A",
	})
	w := h.wake
	(*saved)[0] = config.WakeWord{ID: "addon_a_b_c", Addon: "a-b"}

	res, err := w.Register("a-b", addonapi.WakeRegister{ID: "c", Phrase: "Alpha"})
	if err != nil || !res.Active || res.Slot != 1 {
		t.Fatalf("owner register: res=%+v err=%v", res, err)
	}

	// Owner stops; saved slot remains owned by "a-b".
	w.Drop("a-b")

	// Colliding add-on "a" registering "b_c" (same global ID addon_a_b_c) must be refused.
	if _, err := w.Register("a", addonapi.WakeRegister{ID: "b_c", Phrase: "Hijack"}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("colliding register after owner stop: got %v, want bad_request", err)
	}
}
