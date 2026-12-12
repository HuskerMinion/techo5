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
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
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
		if res.WakeWordID != fmt.Sprintf("addon_wake-a:w_%d", i) || res.Phrase != fmt.Sprintf("Phrase %d (Wake A)", i) {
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
	(*saved)[0] = config.WakeWord{ID: "addon_custom-wake:alexa", Addon: "custom-wake"}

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
	if (*saved)[0].ID != "addon_custom-wake:alexa" || (*saved)[0].Addon != "custom-wake" {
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
	(*saved)[0] = config.WakeWord{ID: "addon_custom-wake:alexa", Addon: "custom-wake"}
	(*saved)[1] = config.WakeWord{ID: "addon_custom:hey", Addon: "custom"}

	h.wakeClearSaved("custom")
	if (*saved)[0].ID != "addon_custom-wake:alexa" || (*saved)[0].Addon != "custom-wake" {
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

// After add-on "a-b" stops while its word "c" (addon_a-b:c) is saved in state.json, another add-on
// "a" registering "b_c" gets a distinct injective ID (addon_a:b_c) and cannot hijack "a-b"'s slot.
func TestWakeIDCollisionAfterOwnerStops(t *testing.T) {
	h, _, _, _, _, saved := newTestHostWake(t, map[string]string{
		"a-b": "Add-on AB",
		"a":   "Add-on A",
	})
	w := h.wake
	(*saved)[0] = config.WakeWord{ID: addonapi.WakeWordID("a-b", "c"), Addon: "a-b"}

	res, err := w.Register("a-b", addonapi.WakeRegister{ID: "c", Phrase: "Alpha"})
	if err != nil || !res.Active || res.Slot != 1 {
		t.Fatalf("owner register: res=%+v err=%v", res, err)
	}

	// Owner stops; saved slot remains owned by "a-b".
	w.Drop("a-b")

	// Add-on "a" registering "b_c" produces a distinct WakeWordID and must not activate slot 1.
	other, err := w.Register("a", addonapi.WakeRegister{ID: "b_c", Phrase: "Beta"})
	if err != nil {
		t.Fatalf("other add-on register: %v", err)
	}
	if other.WakeWordID == res.WakeWordID {
		t.Fatalf("WakeWordID collided: both got %q", other.WakeWordID)
	}
	if other.Active || other.Slot != 0 {
		t.Fatalf("other add-on hijacked saved slot: %+v", other)
	}
}

// notifyActive runs outside caller locks (never blocking Register/onSlotsChanged) and serializes
// passes so a newer slot change cannot be overwritten by an older snapshot leaving lastActive stale.
func TestWakeNotifyActiveAsyncAndSerialized(t *testing.T) {
	h, _, slots, slotsMu, _, saved := newTestHostWake(t, map[string]string{"custom-wake": "Custom Wake"})
	w := h.wake

	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var calls atomic.Int32

	origActive := w.dev.activeSlots
	w.dev.activeSlots = func() [wakeword.Slots]*wake.Model {
		n := calls.Add(1)
		snap := origActive()
		if n == 1 {
			close(firstEntered)
			<-releaseFirst
		}
		return snap
	}

	(*saved)[0] = config.WakeWord{ID: addonapi.WakeWordID("custom-wake", "alexa"), Addon: "custom-wake"}
	done := make(chan error, 1)
	go func() {
		_, err := w.Register("custom-wake", addonapi.WakeRegister{ID: "alexa", Phrase: "Alexa"})
		done <- err
	}()

	// Register must return immediately while drainNotify is blocked in pass 1.
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Register: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(releaseFirst)
		t.Fatal("Register blocked waiting for notifyActive")
	}

	select {
	case <-firstEntered:
	case <-time.After(2 * time.Second):
		close(releaseFirst)
		t.Fatal("drainNotify did not start")
	}

	// While pass 1 holds the stale [alexa] snapshot, clear the slot and trigger notifyActive again.
	slotsMu.Lock()
	slots[0] = nil
	slotsMu.Unlock()
	w.notifyActive()

	close(releaseFirst)

	// Wait until pass 2 has settled and left lastActive empty (not stale with [alexa]).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w.mu.Lock()
		running := w.notifyRunning
		pending := w.notifyPending
		active := slices.Clone(w.lastActive["custom-wake"])
		w.mu.Unlock()
		if calls.Load() >= 2 && !running && !pending {
			if len(active) != 0 {
				t.Fatalf("lastActive = %+v, want empty after second pass", active)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for serialized notifyActive passes (calls=%d)", calls.Load())
}

// Open (which runs during update trials) must never erase saved wake words from state.json; only
// a committed Updated without wake.detect (or Removed) clears them.
func TestWakeClearSavedOnlyOnCommittedUpdateOrRemoval(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	h, _, _, _, _, saved := newTestHostWake(t, map[string]string{"custom-wake": "Custom Wake"})
	runDir, err := os.MkdirTemp("", "awakehost")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(runDir) })
	h.srv.Dir = runDir
	h.srv.Chown = func(string, int) error { return nil }
	(*saved)[0] = config.WakeWord{ID: addonapi.WakeWordID("custom-wake", "alexa"), Addon: "custom-wake"}
	t.Cleanup(func() { h.Close("custom-wake") })

	withoutWake := addons.APIGrant{
		ID:   "custom-wake",
		Name: "Custom Wake",
		UID:  uint32(os.Getuid()),
		Man: catalog.Manifest{
			ID: "custom-wake", Version: "0.2.0", Command: []string{"custom-wake"}, MemoryMB: 40, API: 1,
			Capabilities: []string{addonapi.CapMicListen},
		},
		Agreed: catalog.Asks{Capabilities: []string{addonapi.CapMicListen}},
	}
	withWake := addons.APIGrant{
		ID:   "custom-wake",
		Name: "Custom Wake",
		UID:  uint32(os.Getuid()),
		Man: catalog.Manifest{
			ID: "custom-wake", Version: "0.2.0", Command: []string{"custom-wake"}, MemoryMB: 40, API: 1,
			Capabilities: []string{addonapi.CapMicListen, addonapi.CapWakeDetect},
		},
		Agreed: catalog.Asks{Capabilities: []string{addonapi.CapMicListen, addonapi.CapWakeDetect}},
	}

	// Open during a trial (even without wake.detect) must leave saved state untouched.
	if _, err := h.Open(withoutWake); err != nil {
		t.Fatal(err)
	}
	if (*saved)[0].ID != addonapi.WakeWordID("custom-wake", "alexa") {
		t.Fatalf("Open erased saved wake word during trial: %+v", (*saved)[0])
	}

	// Committed update that keeps wake.detect leaves saved state untouched.
	h.Updated(withWake)
	if (*saved)[0].ID != addonapi.WakeWordID("custom-wake", "alexa") {
		t.Fatalf("Updated with wake.detect cleared saved wake word: %+v", (*saved)[0])
	}

	// Committed update that dropped wake.detect clears the saved slot.
	h.Updated(withoutWake)
	if (*saved)[0].ID != "" || (*saved)[0].Addon != "" {
		t.Fatalf("Updated without wake.detect did not clear saved slot: %+v", (*saved)[0])
	}
}

// addonDisplayName strips hidden and bidi-override runes from the add-on's catalog name before
// formatting "<phrase> (<Add-on Name>)".
func TestWakeAddonDisplayNameStripsHidden(t *testing.T) {
	h, _, _, _, _, _ := newTestHostWake(t, map[string]string{
		"custom-wake": "  Wake\u202e\u200bName  ",
	})
	res, err := h.wake.Register("custom-wake", addonapi.WakeRegister{ID: "alexa", Phrase: "Alexa"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Phrase != "Alexa (WakeName)" {
		t.Fatalf("Phrase = %q, want %q", res.Phrase, "Alexa (WakeName)")
	}
}

// Add-on wake-word changes trigger Home Assistant reconnects at most once per wakeReconnectFloor
// (trailing): a burst produces one reconnect, further changes inside the floor window schedule a
// single trailing reconnect at the window's end, and no extra reconnects follow.
func TestWakeReconnectFloor(t *testing.T) {
	prevFloor := wakeReconnectFloor
	wakeReconnectFloor = 150 * time.Millisecond
	t.Cleanup(func() { wakeReconnectFloor = prevFloor })

	h, _, _, _, _, _ := newTestHostWake(t, map[string]string{"wake-a": "Wake A"})
	w := h.wake

	var mu sync.Mutex
	var times []time.Time
	w.dev.reconnect = func() {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
	}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(times)
	}
	waitFor := func(want int, limit time.Duration) {
		t.Helper()
		deadline := time.Now().Add(limit)
		for time.Now().Before(deadline) {
			if count() >= want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d reconnects (got %d)", want, count())
	}

	// Initial burst coalesces to one reconnect.
	for i := range 4 {
		if _, err := w.Register("wake-a", addonapi.WakeRegister{
			ID:     fmt.Sprintf("w_%d", i),
			Phrase: fmt.Sprintf("Phrase %d", i),
		}); err != nil {
			t.Fatalf("register %d: %v", i, err)
		}
	}
	waitFor(1, time.Second)

	// Many changes inside the floor window schedule at most one trailing reconnect at the window's end.
	if _, err := w.Register("wake-a", addonapi.WakeRegister{ID: "w_4", Phrase: "Phrase 4"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Unregister("wake-a", "w_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Register("wake-a", addonapi.WakeRegister{ID: "w_5", Phrase: "Phrase 5"}); err != nil {
		t.Fatal(err)
	}

	// Past reconnectWait (20 ms) but still inside the floor (150 ms): still only 1 reconnect.
	time.Sleep(60 * time.Millisecond)
	if got := count(); got != 1 {
		t.Fatalf("reconnect count inside floor window = %d, want 1", got)
	}

	// Trailing reconnect fires once the floor elapses.
	waitFor(2, time.Second)
	mu.Lock()
	gap := times[1].Sub(times[0])
	mu.Unlock()
	if gap < wakeReconnectFloor-20*time.Millisecond {
		t.Fatalf("gap between reconnects = %v, want at least ~%v", gap, wakeReconnectFloor)
	}

	// No extra reconnects follow once the trailing one has fired.
	time.Sleep(60 * time.Millisecond)
	if got := count(); got != 2 {
		t.Fatalf("final reconnect count = %d, want 2", got)
	}
}

// A wake.report with stop goes to the device's stop path (detect.ReportAddonStop) with the word's
// global id and the resolved end sample, never to the wake path, and its refusal is busy.
func TestWakeReportStopGoesToStop(t *testing.T) {
	var wakes, stops int
	var stopWord string
	var stopSample uint64
	refuse := false
	w := &hostWake{
		dev: wakeDevice{
			report: func(string, string, float64, float64, time.Time, uint64) (int, string) {
				wakes++
				return 1, ""
			},
			stop: func(addonID, globalID string, endSample uint64) (int, string) {
				stops++
				stopWord, stopSample = globalID, endSample
				if refuse {
					return 0, "nothing is sounding to stop"
				}
				return 2, ""
			},
		},
		byAddon: map[string]map[string]wakeEntry{
			"w": {"alexa": {localID: "alexa", globalID: addonapi.WakeWordID("w", "alexa")}},
		},
	}
	res, err := w.Report("w", serve.WakeReport{LocalID: "alexa", EndSample: 1600, Score: 1, Stop: true})
	if err != nil || !res.Accepted || res.Slot != 2 {
		t.Fatalf("stop: res=%+v err=%v, want accepted in slot 2", res, err)
	}
	if wakes != 0 || stops != 1 || stopWord != "addon_w:alexa" || stopSample != 1600 {
		t.Fatalf("wakes=%d stops=%d word=%q sample=%d, want only the stop path for addon_w:alexa at 1600", wakes, stops, stopWord, stopSample)
	}
	refuse = true
	if _, err := w.Report("w", serve.WakeReport{LocalID: "alexa", EndSample: 1920, Score: 1, Stop: true}); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("refused stop: err=%v, want busy", err)
	}
	if _, err := w.Report("w", serve.WakeReport{LocalID: "alexa", EndSample: 2240, Score: 1}); err != nil || wakes != 1 {
		t.Fatalf("wake: err=%v wakes=%d, want the wake path", err, wakes)
	}
}
