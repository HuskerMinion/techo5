package detect

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func newAddonDetectRig(t *testing.T) (*Detect, *int) {
	t.Helper()
	dir := t.TempDir()
	for _, id := range []string{"okay_nabu", "hey_jarvis"} {
		if err := os.WriteFile(filepath.Join(dir, id+".tflite"), []byte("model"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	handed := 0
	was := build
	build = func(wake.Kind) (backend, error) {
		return &refuser{fake: fake{loaded: map[string]float64{}}, handed: &handed}, nil
	}
	t.Cleanup(func() { build = was })

	busy, _ := fixture(t, warm{0: true, 1: true})
	d := &Detect{engine: New(2, nil), busy: busy, lib: wake.NewLibrary(dir)}
	return d, &handed
}

// Loading an add-on wake word clears the local engine slot (zero local inference, sliders ignored),
// marks the slot active for HA and addonhost, and ReconcileAddonWords falls back on drop and
// restores on re-register without writing state.json.
func TestAddonSlotLoadFallbackAndRestore(t *testing.T) {
	d, handed := newAddonDetectRig(t)
	d.lib.SetAddonWords([]wake.Model{{
		ID:        "addon_w_alexa",
		Phrase:    "Alexa (Wake)",
		Kind:      wake.KindAddon,
		Addon:     "w",
		Languages: []string{"en"},
		Tail:      true,
	}})

	notified := 0
	d.SetSlotsChanged(func() { notified++ })

	// Load add-on word in slot 0 and built-in word in slot 1.
	accepted := d.load([]string{"addon_w_alexa", "hey_jarvis"})
	if !slices.Equal(accepted, []string{"addon_w_alexa", "hey_jarvis"}) {
		t.Fatalf("accepted = %v, want [addon_w_alexa hey_jarvis]", accepted)
	}
	if *handed != 1 {
		t.Fatalf("local engine handed %d models, want 1 (add-on slot must not load into TFLite)", *handed)
	}
	if slot, ok := d.AddonSlotOf("addon_w_alexa"); !ok || slot != 1 {
		t.Fatalf("AddonSlotOf = (%d, %v), want (1, true)", slot, ok)
	}
	if notified != 1 {
		t.Fatalf("onSlotsChanged fired %d times, want 1", notified)
	}

	// Simulate the add-on stopping: its words leave wake.Library, and ReconcileAddonWords falls
	// back slot 0 to okay_nabu while preserving slot 1.
	d.lib.SetAddonWords(nil)
	active := slices.Clone(accepted)
	savedChoice := func() []string {
		// Mirror voice.SavedWakeWords: slot 0 saved as addon_w_alexa falls back to okay_nabu when
		// absent from AssistantModels, while slot 1 stays hey_jarvis.
		avail := d.lib.AssistantModels()
		out := []string{}
		if _, ok := wake.Find(avail, "addon_w_alexa"); ok {
			out = append(out, "addon_w_alexa")
		} else {
			out = append(out, "okay_nabu")
		}
		out = append(out, "hey_jarvis")
		return out
	}
	d.reconcileAddonWords(savedChoice, func() []string { return active }, func(ids []string) { active = ids })
	if !slices.Equal(active, []string{"okay_nabu", "hey_jarvis"}) {
		t.Fatalf("after drop active = %v, want [okay_nabu hey_jarvis]", active)
	}
	if _, ok := d.AddonSlotOf("addon_w_alexa"); ok {
		t.Fatal("addon_w_alexa still reported active after fallback")
	}

	// Simulate the add-on restarting and re-registering: slot 0 switches back to addon_w_alexa.
	d.lib.SetAddonWords([]wake.Model{{
		ID:        "addon_w_alexa",
		Phrase:    "Alexa (Wake)",
		Kind:      wake.KindAddon,
		Addon:     "w",
		Languages: []string{"en"},
	}})
	d.reconcileAddonWords(savedChoice, func() []string { return active }, func(ids []string) { active = ids })
	if !slices.Equal(active, []string{"addon_w_alexa", "hey_jarvis"}) {
		t.Fatalf("after restore active = %v, want [addon_w_alexa hey_jarvis]", active)
	}
	if slot, ok := d.AddonSlotOf("addon_w_alexa"); !ok || slot != 1 {
		t.Fatalf("after restore AddonSlotOf = (%d, %v), want (1, true)", slot, ok)
	}
}

// ReportAddonWake enforces selection, mute, SoftwareCut, unmute settle, refractory, listening,
// calls/talk-back/takes, command-word contest, and allows interrupting a thinking/replying turn.
func TestReportAddonWakeGatesAndPath(t *testing.T) {
	d, _ := newAddonDetectRig(t)
	d.lib.SetAddonWords([]wake.Model{{
		ID:     "addon_w_alexa",
		Phrase: "Alexa (Wake)",
		Kind:   wake.KindAddon,
		Addon:  "w",
		Tail:   true,
	}})
	d.load([]string{"addon_w_alexa"})

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var (
		muted, softCut, listening, turnOpen, talkBack, ringing, takesHeld bool
		callWake                                                          bool
		canAnswer                                                         = true
		phoneSt                                                           = phone.State{Phase: phone.Idle}
		crossedCount, triggerCount                                        int
		lastCrossedSample                                                 uint64
		lastCrossedTail                                                   bool
	)
	d.addonGates = &addonWakeGates{
		now:          func() time.Time { return now },
		muted:        func() bool { return muted },
		softwareCut:  func() bool { return softCut },
		listening:    func() bool { return listening },
		turnOpen:     func() bool { return turnOpen },
		canAnswer:    func(int) bool { return canAnswer },
		phoneState:   func() phone.State { return phoneSt },
		farEnd:       func() bool { return false },
		nearOverEcho: func() bool { return false },
		talkBack:     func() bool { return talkBack },
		ringing:      func() bool { return ringing },
		takes:        func() bool { return takesHeld },
		callWake:     func() bool { return callWake },
		stopHang:     func() bool { return false },
		commands:     func() int { return 0 },
		wakeCrossed: func(slot int, score, cutoff float64, endAt time.Time, endSample uint64, tail bool) {
			crossedCount++
			lastCrossedSample = endSample
			lastCrossedTail = tail
		},
		trigger: func(slot int, at time.Time, hold bool, gate func(open func())) {
			triggerCount++
		},
	}

	// Unselected word is refused.
	if slot, reason := d.ReportAddonWake("w", "addon_w_other", 0.9, 0.5, now, 1000); slot != 0 || reason == "" {
		t.Fatalf("unselected: got (%d, %q), want refusal", slot, reason)
	}

	// Muted and SoftwareCut are refused.
	muted = true
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 {
		t.Fatal("accepted while muted")
	}
	muted = false
	softCut = true
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 {
		t.Fatal("accepted during SoftwareCut")
	}
	softCut = false

	// Post-unmute settle window is refused until it passes.
	d.setAddonSettle(2 * time.Second)
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 {
		t.Fatal("accepted during unmute settle")
	}
	now = now.Add(3 * time.Second)

	// Listening phase is refused; thinking/replying (turnOpen=true, listening=false) is allowed.
	listening = true
	turnOpen = true
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 {
		t.Fatal("accepted during listening phase")
	}
	listening = false

	// Call (with callWake=false), camera talk-back, and takes are refused.
	phoneSt = phone.State{Phase: phone.Talking}
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 {
		t.Fatal("accepted during call with callWake=false")
	}
	phoneSt = phone.State{Phase: phone.Idle}
	talkBack = true
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 {
		t.Fatal("accepted during camera talk-back")
	}
	talkBack = false
	takesHeld = true
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 {
		t.Fatal("accepted while takes holds mic")
	}
	takesHeld = false

	// Thinking/replying turn (turnOpen=true, listening=false) is accepted and enters wake path.
	slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 0.92, 0.80, now, 48000)
	if slot != 1 || reason != "" {
		t.Fatalf("interrupting thinking/replying: got (%d, %q), want (1, \"\")", slot, reason)
	}
	if crossedCount != 1 || triggerCount != 1 || lastCrossedSample != 48000 || !lastCrossedTail {
		t.Fatalf("wake path: crossed=%d trigger=%d sample=%d tail=%v", crossedCount, triggerCount, lastCrossedSample, lastCrossedTail)
	}

	// Immediate second report inside 800 ms refractory is refused; after 800 ms it succeeds.
	now = now.Add(400 * time.Millisecond)
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.95, 0.80, now, 54400); slot != 0 {
		t.Fatal("accepted inside 800 ms refractory window")
	}
	now = now.Add(Refractory)
	if slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 0.95, 0.80, now, 67200); slot != 1 || reason != "" {
		t.Fatalf("after refractory: got (%d, %q), want (1, \"\")", slot, reason)
	}
}
