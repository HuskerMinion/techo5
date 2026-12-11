package detect

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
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
// restores on re-register using the real voice.SavedWakeWords without writing state.json.
func TestAddonSlotLoadFallbackAndRestore(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	config.Use(statePath)
	if err := config.Set().Wake(0).Choice("addon_w_alexa", "w"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(1).ID("hey_jarvis"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().NoneChosen(false); err != nil {
		t.Fatal(err)
	}
	beforeBytes, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}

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
	accepted := d.load(voice.SavedWakeWords(d.lib.AssistantModels()))
	if !slices.Equal(accepted, []string{"addon_w_alexa", "hey_jarvis"}) {
		t.Fatalf("accepted = %v, want [addon_w_alexa hey_jarvis]", accepted)
	}
	if *handed != 1 {
		t.Fatalf("local engine handed %d models, want 1 (add-on slot must not load into TFLite)", *handed)
	}
	if slot, ok := d.AddonSlotOf("w", "addon_w_alexa"); !ok || slot != 1 {
		t.Fatalf("AddonSlotOf = (%d, %v), want (1, true)", slot, ok)
	}
	if slot, ok := d.AddonSlotOf("other", "addon_w_alexa"); ok || slot != 0 {
		t.Fatalf("AddonSlotOf(wrong owner) = (%d, %v), want (0, false)", slot, ok)
	}
	if notified != 1 {
		t.Fatalf("onSlotsChanged fired %d times, want 1", notified)
	}

	// Simulate the add-on stopping: its words leave wake.Library, and ReconcileAddonWords falls
	// back slot 0 to okay_nabu while preserving slot 1 via the real voice.SavedWakeWords.
	d.lib.SetAddonWords(nil)
	active := slices.Clone(accepted)
	savedChoice := func() []string { return voice.SavedWakeWords(d.lib.AssistantModels()) }
	d.reconcileAddonWords(savedChoice, func() []string { return active }, func(ids []string) { active = ids })
	if !slices.Equal(active, []string{"okay_nabu", "hey_jarvis"}) {
		t.Fatalf("after drop active = %v, want [okay_nabu hey_jarvis]", active)
	}
	if _, ok := d.AddonSlotOf("w", "addon_w_alexa"); ok {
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
	if slot, ok := d.AddonSlotOf("w", "addon_w_alexa"); !ok || slot != 1 {
		t.Fatalf("after restore AddonSlotOf = (%d, %v), want (1, true)", slot, ok)
	}

	// state.json must remain untouched across drop and restore.
	afterBytes, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(beforeBytes, afterBytes) {
		t.Fatal("reconcileAddonWords modified state.json")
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
		wakeCrossed: func(slot int, score, cutoff float64, endAt time.Time, endSample uint64, tail bool) uint64 {
			crossedCount++
			lastCrossedSample = endSample
			lastCrossedTail = tail
			return uint64(crossedCount)
		},
		trigger: func(slot int, at time.Time, token uint64, hold bool, gate func(open func())) {
			triggerCount++
		},
	}

	// Unselected word and wrong add-on owner are refused.
	if slot, reason := d.ReportAddonWake("w", "addon_w_other", 0.9, 0.5, now, 1000); slot != 0 || reason == "" {
		t.Fatalf("unselected: got (%d, %q), want refusal", slot, reason)
	}
	if slot, reason := d.ReportAddonWake("impostor", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 || reason == "" {
		t.Fatalf("wrong owner: got (%d, %q), want refusal", slot, reason)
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

	// Post-unmute settle window is refused during the window, for pre-mute or in-settle frames
	// reported after settle has passed, and for zero endAt.
	preMuteAt := now.Add(-500 * time.Millisecond)
	d.setAddonSettle(2 * time.Second)
	inSettleAt := now.Add(time.Second)
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 {
		t.Fatal("accepted during unmute settle")
	}
	now = now.Add(3 * time.Second)
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, preMuteAt, 1000); slot != 0 {
		t.Fatal("accepted pre-mute report after quick mute/unmute")
	}
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, inSettleAt, 1000); slot != 0 {
		t.Fatal("accepted delayed report whose endAt was before settleUntil")
	}
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, time.Time{}, 1000); slot != 0 {
		t.Fatal("accepted zero endAt while settleUntil was set")
	}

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

// Reloading saved wake words after a local model is dropped (#692) uses AssistantModels() so an
// active add-on wake word in the other slot stays loaded and continues accepting reports.
func TestDroppedModelReloadPreservesAddonSlot(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).Choice("addon_w_alexa", "w"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(1).ID("hey_jarvis"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().NoneChosen(false); err != nil {
		t.Fatal(err)
	}

	d, _ := newAddonDetectRig(t)
	d.lib.SetAddonWords([]wake.Model{{
		ID:        "addon_w_alexa",
		Phrase:    "Alexa (Wake)",
		Kind:      wake.KindAddon,
		Addon:     "w",
		Languages: []string{"en"},
	}})
	d.load(voice.SavedWakeWords(d.lib.AssistantModels()))

	// Simulate local slot 1 failing on live audio and being dropped, then reloaded.
	d.engine.Clear(1)
	var reloaded []string
	d.reloadSavedWith(func(ids []string) { reloaded = ids })

	if !slices.Equal(reloaded, []string{"addon_w_alexa", "hey_jarvis"}) {
		t.Fatalf("reloaded = %v, want [addon_w_alexa hey_jarvis]", reloaded)
	}
	if slot, ok := d.AddonSlotOf("w", "addon_w_alexa"); !ok || slot != 1 {
		t.Fatalf("AddonSlotOf after dropped-model reload = (%d, %v), want (1, true)", slot, ok)
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	d.addonGates = &addonWakeGates{
		now:          func() time.Time { return now },
		muted:        func() bool { return false },
		softwareCut:  func() bool { return false },
		listening:    func() bool { return false },
		turnOpen:     func() bool { return false },
		canAnswer:    func(int) bool { return true },
		phoneState:   func() phone.State { return phone.State{Phase: phone.Idle} },
		farEnd:       func() bool { return false },
		nearOverEcho: func() bool { return false },
		talkBack:     func() bool { return false },
		ringing:      func() bool { return false },
		takes:        func() bool { return false },
		callWake:     func() bool { return false },
		stopHang:     func() bool { return false },
		commands:     func() int { return 0 },
		wakeCrossed:  func(int, float64, float64, time.Time, uint64, bool) uint64 { return 1 },
		trigger:      func(int, time.Time, uint64, bool, func(func())) {},
	}
	if slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 3200); slot != 1 || reason != "" {
		t.Fatalf("ReportAddonWake after reload = (%d, %q), want (1, \"\")", slot, reason)
	}
}

type closingBackend struct {
	fake
	closed *int
}

func (b *closingBackend) close() {
	*b.closed++
}

// Switching slots from local models to add-on wake words closes unused local backends so TECHO5
// runs zero local inference when no local slot needs that backend.
func TestAddonSlotClosesUnusedLocalBackend(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"okay_nabu", "hey_jarvis"} {
		if err := os.WriteFile(filepath.Join(dir, id+".tflite"), []byte("model"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	built, closed := 0, 0
	was := build
	build = func(wake.Kind) (backend, error) {
		built++
		return &closingBackend{fake: fake{loaded: map[string]float64{}}, closed: &closed}, nil
	}
	t.Cleanup(func() { build = was })

	busy, _ := fixture(t, warm{0: true, 1: true})
	d := &Detect{engine: New(2, nil), busy: busy, lib: wake.NewLibrary(dir)}
	d.lib.SetAddonWords([]wake.Model{{
		ID: "addon_w_alexa", Phrase: "Alexa (Wake)", Kind: wake.KindAddon, Addon: "w",
	}})

	// Load one local word -> local backend built.
	d.load([]string{"okay_nabu"})
	if built != 1 || closed != 0 || len(d.engine.backends) != 1 {
		t.Fatalf("after local load: built=%d closed=%d backends=%d", built, closed, len(d.engine.backends))
	}

	// Replace with add-on word -> local backend closed and removed.
	d.load([]string{"addon_w_alexa"})
	if closed != 1 || len(d.engine.backends) != 0 {
		t.Fatalf("after switching to add-on word: closed=%d backends=%d, want 1 and 0", closed, len(d.engine.backends))
	}

	// With local word in slot 1 alongside add-on word in slot 0, backend stays open until slot 1 clears.
	d.load([]string{"okay_nabu", "hey_jarvis"})
	d.load([]string{"addon_w_alexa", "hey_jarvis"})
	if closed != 1 || len(d.engine.backends) != 1 {
		t.Fatalf("with local slot 1 active: closed=%d backends=%d, want 1 and 1", closed, len(d.engine.backends))
	}
	d.load([]string{"addon_w_alexa"})
	if closed != 2 || len(d.engine.backends) != 0 {
		t.Fatalf("after clearing local slot 1: closed=%d backends=%d, want 2 and 0", closed, len(d.engine.backends))
	}
}

// ReportAddonWake uses a fixed contest margin (so an add-on cannot report score=1, cutoff=0 to beat
// every command word) and stamps refractory before entering contest (so a losing refractory report
// cannot leave a held wake in contest that suppresses a real command word).
func TestReportAddonWakeContestFixedMarginAndRefractoryOrder(t *testing.T) {
	d, _ := newAddonDetectRig(t)
	d.lib.SetAddonWords([]wake.Model{{
		ID: "addon_w_alexa", Phrase: "Alexa (Wake)", Kind: wake.KindAddon, Addon: "w",
	}})
	d.load([]string{"addon_w_alexa"})

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	d.contest.now = func() time.Time { return now }
	d.contest.after = func(time.Duration, func()) {}
	d.addonGates = &addonWakeGates{
		now:          func() time.Time { return now },
		muted:        func() bool { return false },
		softwareCut:  func() bool { return false },
		listening:    func() bool { return false },
		turnOpen:     func() bool { return false },
		canAnswer:    func(int) bool { return true },
		phoneState:   func() phone.State { return phone.State{Phase: phone.Idle} },
		farEnd:       func() bool { return false },
		nearOverEcho: func() bool { return false },
		talkBack:     func() bool { return false },
		ringing:      func() bool { return false },
		takes:        func() bool { return false },
		callWake:     func() bool { return false },
		stopHang:     func() bool { return false },
		commands:     func() int { return 1 },
		wakeCrossed:  func(int, float64, float64, time.Time, uint64, bool) uint64 { return 1 },
		trigger:      func(int, time.Time, uint64, bool, func(func())) {},
	}

	// Zero contest margin: even with score=1.0 and cutoff=0, a real command word with a tiny
	// positive margin (0.01) beats it.
	if slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 1.0, 0, now, 1000); slot != 1 || reason != "" {
		t.Fatalf("first report: got (%d, %q), want accepted", slot, reason)
	}
	if !d.contest.commandCrossed(0.01) {
		t.Fatal("command word with 0.01 margin lost to add-on reporting score=1.0, cutoff=0")
	}

	// Refractory before contest: simulate a simultaneous winning report stamping refractory right
	// before the atomic check (inside canAnswer, after the initial unlocked refractory check). The
	// losing report must fail refractory without planting a held wake in contest, so a weak command
	// word (0.01) immediately after still wins.
	now = now.Add(Refractory + time.Second)
	d.addonGates.canAnswer = func(int) bool {
		d.addonMu.Lock()
		d.addonRefractory[0] = now
		d.addonMu.Unlock()
		return true
	}
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 1.0, 0, now, 2000); slot != 0 {
		t.Fatal("losing simultaneous report inside refractory was accepted")
	}
	if !d.contest.commandCrossed(0.01) {
		t.Fatal("losing refractory report left a held wake in contest that suppressed a command word")
	}
}

// Replaying an accepted EndSample (back-to-back across slots 1 and 2, or again after refractory)
// is refused by the per-add-on EndSample watermark, while a strictly newer EndSample succeeds.
func TestReportAddonWakeReplayWatermark(t *testing.T) {
	d, _ := newAddonDetectRig(t)
	d.lib.SetAddonWords([]wake.Model{
		{ID: "addon_w:first", Phrase: "First (Wake)", Kind: wake.KindAddon, Addon: "w"},
		{ID: "addon_w:second", Phrase: "Second (Wake)", Kind: wake.KindAddon, Addon: "w"},
	})
	d.load([]string{"addon_w:first", "addon_w:second"})

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	d.addonGates = &addonWakeGates{
		now:          func() time.Time { return now },
		muted:        func() bool { return false },
		softwareCut:  func() bool { return false },
		listening:    func() bool { return false },
		turnOpen:     func() bool { return false },
		canAnswer:    func(int) bool { return true },
		phoneState:   func() phone.State { return phone.State{Phase: phone.Idle} },
		farEnd:       func() bool { return false },
		nearOverEcho: func() bool { return false },
		talkBack:     func() bool { return false },
		ringing:      func() bool { return false },
		takes:        func() bool { return false },
		callWake:     func() bool { return false },
		stopHang:     func() bool { return false },
		commands:     func() int { return 0 },
		wakeCrossed:  func(int, float64, float64, time.Time, uint64, bool) uint64 { return 1 },
		trigger:      func(int, time.Time, uint64, bool, func(func())) {},
	}

	// Accept slot 1 at endSample 16000.
	if slot, reason := d.ReportAddonWake("w", "addon_w:first", 0.9, 0.5, now, 16000); slot != 1 || reason != "" {
		t.Fatalf("slot 1 first report: got (%d, %q), want (1, \"\")", slot, reason)
	}
	// Back-to-back replay of the same endSample (or an older one) on slot 2 must be refused even
	// though slot 2 has its own refractory clock.
	if slot, _ := d.ReportAddonWake("w", "addon_w:second", 0.9, 0.5, now, 16000); slot != 0 {
		t.Fatal("replayed same endSample on slot 2 was accepted")
	}
	if slot, _ := d.ReportAddonWake("w", "addon_w:second", 0.9, 0.5, now, 15680); slot != 0 {
		t.Fatal("replayed older endSample on slot 2 was accepted")
	}
	// After refractory passes, replaying 16000 on slot 1 is still refused.
	now = now.Add(Refractory + time.Second)
	if slot, _ := d.ReportAddonWake("w", "addon_w:first", 0.9, 0.5, now, 16000); slot != 0 {
		t.Fatal("replayed endSample on slot 1 after refractory was accepted")
	}
	// A strictly newer endSample succeeds.
	if slot, reason := d.ReportAddonWake("w", "addon_w:first", 0.9, 0.5, now, 16320); slot != 1 || reason != "" {
		t.Fatalf("strictly newer endSample: got (%d, %q), want (1, \"\")", slot, reason)
	}
}

// ReportAddonWake passes the exact endAt to wakeCrossed (for audio slicing) but passes now (not
// an up-to-4 s old endAt) to nearest-device arbitration (trigger) so decide/kept are never skewed.
func TestReportAddonWakeTriggerUsesNowNotOldEndAt(t *testing.T) {
	d, _ := newAddonDetectRig(t)
	d.lib.SetAddonWords([]wake.Model{{
		ID: "addon_w:alexa", Phrase: "Alexa (Wake)", Kind: wake.KindAddon, Addon: "w",
	}})
	d.load([]string{"addon_w:alexa"})

	now := time.Date(2026, 6, 1, 12, 0, 10, 0, time.UTC)
	endAt := now.Add(-3500 * time.Millisecond)
	d.contest.now = func() time.Time { return now }
	d.contest.after = func(time.Duration, func()) {}

	var gotCrossedAt, gotTriggerAt time.Time
	var gotHold bool
	d.addonGates = &addonWakeGates{
		now:          func() time.Time { return now },
		muted:        func() bool { return false },
		softwareCut:  func() bool { return false },
		listening:    func() bool { return false },
		turnOpen:     func() bool { return false },
		canAnswer:    func(int) bool { return true },
		phoneState:   func() phone.State { return phone.State{Phase: phone.Idle} },
		farEnd:       func() bool { return false },
		nearOverEcho: func() bool { return false },
		talkBack:     func() bool { return false },
		ringing:      func() bool { return false },
		takes:        func() bool { return false },
		callWake:     func() bool { return false },
		stopHang:     func() bool { return false },
		commands:     func() int { return 1 },
		wakeCrossed: func(_ int, _, _ float64, at time.Time, _ uint64, _ bool) uint64 {
			gotCrossedAt = at
			return 9
		},
		trigger: func(_ int, at time.Time, _ uint64, hold bool, _ func(func())) {
			gotTriggerAt = at
			gotHold = hold
		},
	}

	if slot, reason := d.ReportAddonWake("w", "addon_w:alexa", 0.9, 0.5, endAt, 16000); slot != 1 || reason != "" {
		t.Fatalf("ReportAddonWake = (%d, %q), want (1, \"\")", slot, reason)
	}
	if !gotCrossedAt.Equal(endAt) {
		t.Fatalf("wakeCrossed at = %v, want endAt %v", gotCrossedAt, endAt)
	}
	if !gotHold || !gotTriggerAt.Equal(now) {
		t.Fatalf("trigger(hold=%v, at=%v), want hold=true at=now(%v)", gotHold, gotTriggerAt, now)
	}
}
