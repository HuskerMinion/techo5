package voice

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func attachSampleRing(r *wakeRig, baseSample uint64) {
	r.listenFromSample = func(_ string, fromSample uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
		r.mu.Lock()
		endSample := baseSample + uint64(len(r.ring))
		startSample := max(fromSample, baseSample)
		var pre []int16
		if startSample < endSample {
			pre = append([]int16(nil), r.ring[startSample-baseSample:]...)
		} else {
			startSample = endSample
		}
		ch := make(chan []int16, len(r.live))
		for _, f := range r.live {
			ch <- f
		}
		close(ch)
		r.mu.Unlock()
		return ch, pre, startSample, endSample, func() {}
	}
}

// Add-on wake word with tail=false (the default) sends wake word audio ending strictly at the
// reported endSample with zero wait, followed by command audio starting at endSample.
func TestAddonWakeAudioTailFalseZeroWait(t *testing.T) {
	wake.Lib().SetAddonWords([]wake.Model{{
		ID: "addon_porcupine_jarvis", Phrase: "Hey Jarvis (Porcupine)", Kind: wake.KindAddon, Addon: "porcupine",
	}})
	t.Cleanup(func() { wake.Lib().SetAddonWords(nil) })

	r := newWakeRig(t, "")
	conn := new(esphome.Conn)
	r.subscribe(conn, true, subscribeWakeWordAudio)
	r.vs.ActiveWakeWords = []string{"addon_porcupine_jarvis"}
	words := []string{"addon_porcupine_jarvis"}
	r.words.Store(&words)

	// 2.5 s of audio in ring: [0..32000) wake word, [32000..40000) command said after wake.
	wakePart := filledSamples(samplesIn(2*time.Second), 111)
	cmdPart := filledSamples(samplesIn(500*time.Millisecond), 222)
	r.ring = append(append([]int16(nil), wakePart...), cmdPart...)
	attachSampleRing(r, 0)

	endAt := r.at.Add(-500 * time.Millisecond)
	tok := r.wakeCrossedAddon(0, 0.92, 0.5, endAt, uint64(len(wakePart)), false)
	if !r.start(nextTurn{slot: 0, woke: true, at: endAt, wakeToken: tok}) {
		t.Fatal("start returned false")
	}
	r.drain()

	if r.waited != 0 {
		t.Fatalf("tail=false waited %v, want 0", r.waited)
	}
	if len(r.wakeStarts) != 1 {
		t.Fatalf("wakeStarts = %d, want 1", len(r.wakeStarts))
	}
	w := r.wakeStarts[0]
	wantBytes := uint32(len(wakePart) * 2)
	if w.id != "addon_porcupine_jarvis" || w.phrase != "Hey Jarvis (Porcupine)" || w.audioBytes != wantBytes {
		t.Fatalf("wakeStart = %+v, want id=addon_porcupine_jarvis phrase=\"Hey Jarvis (Porcupine)\" audioBytes=%d", w, wantBytes)
	}
	if w.probability < 0.91 || w.cutoff != 0.5 {
		t.Fatalf("scores = prob %v cutoff %v", w.probability, w.cutoff)
	}
	// Total sent audio equals wakePart + cmdPart (exact PCM boundary).
	if len(r.data) != (len(wakePart)+len(cmdPart))*2 {
		t.Fatalf("sent %d bytes, want %d", len(r.data), (len(wakePart)+len(cmdPart))*2)
	}
}

// Add-on wake word with tail=true waits wakeAudioTail and includes it in wake_word_audio_bytes.
func TestAddonWakeAudioTailTrueWaits(t *testing.T) {
	r := newWakeRig(t, "")
	conn := new(esphome.Conn)
	r.subscribe(conn, true, subscribeWakeWordAudio)
	r.vs.ActiveWakeWords = []string{"addon_porcupine_jarvis"}
	words := []string{"addon_porcupine_jarvis"}
	r.words.Store(&words)

	wakePart := filledSamples(samplesIn(2*time.Second), 111)
	r.ring = append([]int16(nil), wakePart...)
	attachSampleRing(r, 0)

	endAt := r.at
	tok := r.wakeCrossedAddon(0, 0.9, 0.5, endAt, uint64(len(wakePart)), true)
	if !r.start(nextTurn{slot: 0, woke: true, at: endAt, wakeToken: tok}) {
		t.Fatal("start returned false")
	}
	r.drain()

	if r.waited != wakeAudioTail {
		t.Fatalf("tail=true waited %v, want %v", r.waited, wakeAudioTail)
	}
	if len(r.wakeStarts) != 1 {
		t.Fatalf("wakeStarts = %d, want 1", len(r.wakeStarts))
	}
	wantBytes := uint32((len(wakePart) + samplesIn(wakeAudioTail)) * 2)
	if r.wakeStarts[0].audioBytes != wantBytes {
		t.Fatalf("audioBytes = %d, want %d", r.wakeStarts[0].audioBytes, wantBytes)
	}
}

// Plain start for an add-on wake word (wake word audio off) slices history cleanly from endSample
// without leaking the wake word into speech-to-text.
func TestAddonWakePlainStartSlicesAtEndSample(t *testing.T) {
	r := newWakeRig(t, "")
	r.vs.ActiveWakeWords = []string{"addon_porcupine_jarvis"}
	words := []string{"addon_porcupine_jarvis"}
	r.words.Store(&words)

	wakePart := filledSamples(samplesIn(1500*time.Millisecond), 111)
	cmdPart := filledSamples(samplesIn(400*time.Millisecond), 333)
	r.ring = append(append([]int16(nil), wakePart...), cmdPart...)
	attachSampleRing(r, 1000)

	endSample := uint64(1000 + len(wakePart))
	endAt := r.at.Add(-400 * time.Millisecond)
	tok := r.wakeCrossedAddon(0, 0.9, 0.5, endAt, endSample, false)
	if !r.start(nextTurn{slot: 0, woke: true, at: endAt, wakeToken: tok}) {
		t.Fatal("start returned false")
	}
	r.drain()

	if len(r.plainStarts) != 1 || len(r.wakeStarts) != 0 {
		t.Fatalf("plainStarts=%d wakeStarts=%d", len(r.plainStarts), len(r.wakeStarts))
	}
	if len(r.data) != len(cmdPart)*2 {
		t.Fatalf("sent %d bytes, want %d (only cmdPart after endSample)", len(r.data), len(cmdPart)*2)
	}
	// First sample sent must be 333 (cmdPart), not 111 (wakePart).
	first := int16(r.data[0]) | int16(r.data[1])<<8
	if first != 333 {
		t.Fatalf("first sample = %d, want 333", first)
	}
}

// When endSample was already evicted from the history ring (older than the oldest kept sample),
// plain-start add-on wake must drop pre and start from live audio instead of sending the whole ring.
func TestAddonWakePlainStartEvictedEndSampleStartsFromNow(t *testing.T) {
	r := newWakeRig(t, "")
	r.vs.ActiveWakeWords = []string{"addon_porcupine_jarvis"}
	words := []string{"addon_porcupine_jarvis"}
	r.words.Store(&words)

	// Ring holds 2 s of audio starting at sample 100000; live frame holds speech after open.
	r.ring = filledSamples(samplesIn(2*time.Second), 777)
	liveFrame := filledSamples(320, 555)
	r.live = [][]int16{liveFrame}
	attachSampleRing(r, 100000)

	// Evicted endSample (50000 < baseSample 100000).
	endAt := r.at.Add(-4 * time.Second)
	tok := r.wakeCrossedAddon(0, 0.9, 0.5, endAt, 50000, false)
	if !r.start(nextTurn{slot: 0, woke: true, at: r.at, wakeToken: tok}) {
		t.Fatal("start returned false")
	}
	r.drain()

	if len(r.plainStarts) != 1 || len(r.wakeStarts) != 0 {
		t.Fatalf("plainStarts=%d wakeStarts=%d, want 1 and 0", len(r.plainStarts), len(r.wakeStarts))
	}
	if len(r.data) != len(liveFrame)*2 {
		t.Fatalf("sent %d bytes, want %d (live audio only, no evicted ring audio)", len(r.data), len(liveFrame)*2)
	}
	first := int16(r.data[0]) | int16(r.data[1])<<8
	if first != 555 {
		t.Fatalf("first sample = %d, want 555", first)
	}
}

// When busyAt clamps the pre-detection wake window below wakeAudioMin, an add-on wake falls back to
// a plain start sliced cleanly at endSample.
func TestAddonWakeAudioBusyClampFallsBackToPlainStart(t *testing.T) {
	r := newWakeRig(t, "")
	conn := new(esphome.Conn)
	r.subscribe(conn, true, subscribeWakeWordAudio)
	r.vs.ActiveWakeWords = []string{"addon_porcupine_jarvis"}
	words := []string{"addon_porcupine_jarvis"}
	r.words.Store(&words)

	wakePart := filledSamples(samplesIn(2*time.Second), 111)
	cmdPart := filledSamples(samplesIn(200*time.Millisecond), 444)
	r.ring = append(append([]int16(nil), wakePart...), cmdPart...)
	attachSampleRing(r, 0)

	endAt := r.at.Add(-200 * time.Millisecond)
	// busyAt only 300 ms before endAt -> clamped below wakeAudioMin (1 s).
	r.busyAt = endAt.Add(-300 * time.Millisecond)
	tok := r.wakeCrossedAddon(0, 0.9, 0.5, endAt, uint64(len(wakePart)), false)
	if !r.start(nextTurn{slot: 0, woke: true, at: endAt, wakeToken: tok}) {
		t.Fatal("start returned false")
	}
	r.drain()

	if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
		t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
	}
	if len(r.data) != len(cmdPart)*2 {
		t.Fatalf("sent %d bytes, want %d", len(r.data), len(cmdPart)*2)
	}
}

// activeWakeWords preserves slot 1 when slot 0's add-on word is offline and falls back slot 0 to a
// built-in word, leaves slot 1 off when slot 1's add-on word is offline, verifies the saved add-on
// owner, never falls back to a KindAddon word, and preserves the old non-add-on behavior when slot 0
// has an invalid built-in word alongside a valid slot 1.
func TestActiveWakeWordsAddonFallbackPreservesSlots(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	models := []wake.Model{
		{ID: wake.DefaultModel, Phrase: "Okay Nabu", Kind: wake.KindMicroWakeWord},
		{ID: "hey_jarvis", Phrase: "Hey Jarvis", Kind: wake.KindMicroWakeWord},
	}

	// Slot 0 = offline add-on, Slot 1 = built-in hey_jarvis -> slot 0 falls back to okay_nabu, slot 1 stays hey_jarvis.
	_ = config.Set().Wake(0).Choice("addon_porcupine_custom", "porcupine")
	_ = config.Set().Wake(1).ID("hey_jarvis")
	_ = config.Set().NoneChosen(false)
	if got := activeWakeWords(models, 2); !slices.Equal(got, []string{wake.DefaultModel, "hey_jarvis"}) {
		t.Fatalf("slot 0 offline: got %v, want [okay_nabu hey_jarvis]", got)
	}

	// Slot 0 = offline add-on, Slot 1 = okay_nabu -> slot 0 picks other built-in so slots don't duplicate.
	_ = config.Set().Wake(0).Choice("addon_porcupine_custom", "porcupine")
	_ = config.Set().Wake(1).ID(wake.DefaultModel)
	if got := activeWakeWords(models, 2); !slices.Equal(got, []string{"hey_jarvis", wake.DefaultModel}) {
		t.Fatalf("slot 0 offline with default in slot 1: got %v, want [hey_jarvis okay_nabu]", got)
	}

	// Slot 0 = okay_nabu, Slot 1 = offline add-on -> slot 1 left off.
	_ = config.Set().Wake(0).ID(wake.DefaultModel)
	_ = config.Set().Wake(1).Choice("addon_porcupine_custom", "porcupine")
	if got := activeWakeWords(models, 2); !slices.Equal(got, []string{wake.DefaultModel}) {
		t.Fatalf("slot 1 offline: got %v, want [okay_nabu]", got)
	}

	// Once add-on registers its word with matching owner, slot 0 restores to it without modifying state.json.
	withAddon := append(slices.Clone(models), wake.Model{
		ID: "addon_porcupine_custom", Phrase: "Custom (Porcupine)", Kind: wake.KindAddon, Addon: "porcupine",
	})
	_ = config.Set().Wake(0).Choice("addon_porcupine_custom", "porcupine")
	_ = config.Set().Wake(1).ID("hey_jarvis")
	if got := activeWakeWords(withAddon, 2); !slices.Equal(got, []string{"addon_porcupine_custom", "hey_jarvis"}) {
		t.Fatalf("after add-on online: got %v", got)
	}

	// Owner check (#3): a colliding word from add-on "a" must not fill a slot owned by "a-b".
	_ = config.Set().Wake(0).Choice("addon_a_b_c", "a-b")
	_ = config.Set().Wake(1).ID("")
	wrongOwner := append(slices.Clone(models), wake.Model{
		ID: "addon_a_b_c", Phrase: "Hijack (A)", Kind: wake.KindAddon, Addon: "a",
	})
	if got := activeWakeWords(wrongOwner, 2); !slices.Equal(got, []string{wake.DefaultModel}) {
		t.Fatalf("wrong owner filled slot 0: got %v, want [okay_nabu]", got)
	}
	rightOwner := append(slices.Clone(models), wake.Model{
		ID: "addon_a_b_c", Phrase: "Real (AB)", Kind: wake.KindAddon, Addon: "a-b",
	})
	if got := activeWakeWords(rightOwner, 2); !slices.Equal(got, []string{"addon_a_b_c"}) {
		t.Fatalf("right owner did not restore slot 0: got %v, want [addon_a_b_c]", got)
	}

	// Last-resort fallback (#4): never pick a KindAddon model the owner did not choose.
	onlyAddon := []wake.Model{{
		ID: "addon_other_word", Phrase: "Word (Other)", Kind: wake.KindAddon, Addon: "other",
	}}
	_ = config.Set().Wake(0).ID("missing_builtin")
	_ = config.Set().Wake(1).ID("")
	if got := activeWakeWords(onlyAddon, 2); len(got) != 0 {
		t.Fatalf("last-resort fallback picked add-on word: got %v, want []", got)
	}
	// When slot 1 already holds the only built-in word and slot 0's add-on is offline, fallback
	// must neither duplicate slot 1's model nor pick another add-on's word: leave slot 1 listening.
	addonFirst := []wake.Model{
		{ID: "addon_other:word", Phrase: "Word (Other)", Kind: wake.KindAddon, Addon: "other"},
		{ID: "hey_jarvis", Phrase: "Hey Jarvis", Kind: wake.KindMicroWakeWord},
	}
	_ = config.Set().Wake(0).Choice("addon_porcupine:custom", "porcupine")
	_ = config.Set().Wake(1).ID("hey_jarvis")
	if got := activeWakeWords(addonFirst, 2); !slices.Equal(got, []string{"hey_jarvis"}) {
		t.Fatalf("fallback with no unused built-in: got %v, want [hey_jarvis]", got)
	}

	// Non-add-on invalid slot 0 with valid slot 1 (#11): preserve old behavior ([slot1], not [okay_nabu, slot1]).
	_ = config.Set().Wake(0).ID("removed_builtin")
	_ = config.Set().Wake(1).ID("hey_jarvis")
	if got := activeWakeWords(models, 2); !slices.Equal(got, []string{"hey_jarvis"}) {
		t.Fatalf("non-addon invalid slot 0: got %v, want [hey_jarvis]", got)
	}
}

// A stale add-on crossing (for example after a lost nearest-device claim) is never consumed by a
// different woke start in that slot, and DropWakeCrossing removes it cleanly.
func TestAddonWakeCrossingRequiresMatchingToken(t *testing.T) {
	r := newWakeRig(t, "")
	r.vs.ActiveWakeWords = []string{"addon_porcupine_jarvis"}
	words := []string{"addon_porcupine_jarvis"}
	r.words.Store(&words)

	wakePart := filledSamples(samplesIn(1500*time.Millisecond), 111)
	cmdPart := filledSamples(samplesIn(400*time.Millisecond), 333)
	r.ring = append(append([]int16(nil), wakePart...), cmdPart...)
	attachSampleRing(r, 1000)

	endSample := uint64(1000 + len(wakePart))
	endAt := r.at.Add(-400 * time.Millisecond)
	tok := r.wakeCrossedAddon(0, 0.9, 0.5, endAt, endSample, false)

	// A different woke start without this token (e.g. token=0) 10 ms later must not consume the
	// add-on crossing or slice from its endSample.
	if cr, ok := r.crossingEntryFor(0, endAt.Add(10*time.Millisecond), 0); ok || cr.addon {
		t.Fatalf("token=0 consumed add-on crossing: %+v", cr)
	}
	if cr, ok := r.crossingEntryFor(0, endAt.Add(10*time.Millisecond), tok+1); ok || cr.addon {
		t.Fatalf("wrong token consumed add-on crossing: %+v", cr)
	}

	// DropWakeCrossing removes it so even the original token no longer matches.
	r.dropWakeCrossing(0, tok)
	if cr, ok := r.crossingEntryFor(0, endAt, tok); ok {
		t.Fatalf("dropped crossing still matched: %+v", cr)
	}
}

// Selecting an add-on wake word records its Addon owner in state.json, and changing another slot
// from Home Assistant or the screen while an add-on is offline preserves the saved add-on choice
// instead of overwriting it with the fallback.
func TestOnSetActiveWakeWordsKeepsOfflineAddonSlot(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	wake.Lib().SetAddonWords([]wake.Model{{
		ID: "addon_w_alexa", Phrase: "Alexa (W)", Kind: wake.KindAddon, Addon: "w",
	}})
	t.Cleanup(func() { wake.Lib().SetAddonWords(nil) })

	v := &Voice{vs: &esphome.VoiceSatellite{}}
	v.OnWakeWord(func(ids []string) []string { return ids }, func() {})

	// Owner selects add-on word in slot 0 and built-in word in slot 1: owner "w" is saved next to ID.
	v.vs.OnSetActiveWakeWords([]string{"addon_w_alexa", "hey_jarvis"})
	if got := config.Get().Wake.Slot(0); got.ID != "addon_w_alexa" || got.Addon != "w" {
		t.Fatalf("saved slot 0 = %+v, want ID=addon_w_alexa Addon=w", got)
	}

	// Add-on goes offline; slot 0 is now showing fallback okay_nabu in Home Assistant.
	wake.Lib().SetAddonWords(nil)
	v.SetActiveWakeWords([]string{wake.DefaultModel, "hey_jarvis"})

	// Home Assistant changes slot 1 while slot 0 still echoes fallback okay_nabu -> slot 0 stays addon_w_alexa.
	v.vs.OnSetActiveWakeWords([]string{wake.DefaultModel, "hey_mycroft"})
	if got := config.Get().Wake.Slot(0); got.ID != "addon_w_alexa" || got.Addon != "w" {
		t.Fatalf("slot 0 overwritten by fallback during HA slot 1 change: %+v", got)
	}
	if got := config.Get().Wake.Slot(1); got.ID != "hey_mycroft" || got.Addon != "" {
		t.Fatalf("slot 1 not updated: %+v", got)
	}

	// Explicitly changing slot 0 to another word replaces the saved offline add-on.
	v.vs.OnSetActiveWakeWords([]string{"hey_jarvis", "hey_mycroft"})
	if got := config.Get().Wake.Slot(0); got.ID != "hey_jarvis" || got.Addon != "" {
		t.Fatalf("explicit slot 0 change did not replace offline add-on: %+v", got)
	}

	// Offline add-on in slot 1 (showing nothing in active slot 1): changing slot 0 on the screen
	// (ChooseWakeWord) preserves the saved offline add-on in slot 1.
	_ = config.Set().Wake(0).ID(wake.DefaultModel)
	_ = config.Set().Wake(1).Choice("addon_w_alexa", "w")
	v.SetActiveWakeWords([]string{wake.DefaultModel})
	v.ChooseWakeWord("hey_jarvis")
	if got := config.Get().Wake.Slot(0); got.ID != "hey_jarvis" || got.Addon != "" {
		t.Fatalf("screen change slot 0 = %+v, want hey_jarvis", got)
	}
	if got := config.Get().Wake.Slot(1); got.ID != "addon_w_alexa" || got.Addon != "w" {
		t.Fatalf("screen change wiped offline add-on in slot 1: %+v", got)
	}

	// If slot 2's saved add-on registers again before ActiveWakeWords catches up, ChooseWakeWord
	// must still preserve slot 2 (both active and saved) rather than erasing it.
	wake.Lib().SetAddonWords([]wake.Model{{
		ID: "addon_w_alexa", Phrase: "Alexa (W)", Kind: wake.KindAddon, Addon: "w",
	}})
	v.SetActiveWakeWords([]string{wake.DefaultModel})
	v.ChooseWakeWord("hey_mycroft")
	if got := v.ActiveWakeWords(); !slices.Equal(got, []string{"hey_mycroft", "addon_w_alexa"}) {
		t.Fatalf("ChooseWakeWord active = %v, want [hey_mycroft addon_w_alexa]", got)
	}
	if got := config.Get().Wake.Slot(1); got.ID != "addon_w_alexa" || got.Addon != "w" {
		t.Fatalf("ChooseWakeWord erased reconnected add-on in slot 1: %+v", got)
	}
}

// WithWakeSelectLock serializes OnSetActiveWakeWords against concurrent add-on reconciliation so
// a reconcile cannot read stale state.json between load() and the save and leave running slots
// out of sync with saved slots.
func TestWakeSelectLockPreventsReconcileDesync(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	_ = config.Set().Wake(0).ID(wake.DefaultModel)
	_ = config.Set().Wake(1).ID("")
	_ = config.Set().NoneChosen(false)

	v := &Voice{vs: &esphome.VoiceSatellite{}}
	v.SetActiveWakeWords([]string{wake.DefaultModel})

	inLoad := make(chan struct{})
	releaseLoad := make(chan struct{})
	v.OnWakeWord(func(ids []string) []string {
		close(inLoad)
		<-releaseLoad
		return ids
	}, func() {})

	selectDone := make(chan struct{})
	go func() {
		defer close(selectDone)
		v.vs.OnSetActiveWakeWords([]string{"hey_jarvis"})
	}()

	select {
	case <-inLoad:
	case <-time.After(2 * time.Second):
		t.Fatal("OnSetActiveWakeWords did not enter load")
	}

	reconcileRan := make(chan struct{})
	reconcileDone := make(chan struct{})
	go func() {
		defer close(reconcileDone)
		v.WithWakeSelectLock(func() {
			close(reconcileRan)
			saved := SavedWakeWords([]wake.Model{
				{ID: wake.DefaultModel, Phrase: "Okay Nabu", Kind: wake.KindMicroWakeWord},
				{ID: "hey_jarvis", Phrase: "Hey Jarvis", Kind: wake.KindMicroWakeWord},
			})
			v.SetActiveWakeWords(saved)
		})
	}()

	// Reconcile must stay blocked until OnSetActiveWakeWords finishes saving state.json.
	select {
	case <-reconcileRan:
		close(releaseLoad)
		t.Fatal("reconcile ran between load() and state.json save")
	case <-time.After(30 * time.Millisecond):
	}

	close(releaseLoad)
	<-selectDone
	<-reconcileDone

	if got := config.Get().Wake.Slot(0).ID; got != "hey_jarvis" {
		t.Fatalf("saved slot 0 = %q, want hey_jarvis", got)
	}
	if got := v.ActiveWakeWords(); !slices.Equal(got, []string{"hey_jarvis"}) {
		t.Fatalf("running ActiveWakeWords = %v, want [hey_jarvis] (desynced from saved)", got)
	}
}

// Home Assistant's wake word verifier does not have an add-on's model, so confirmFaint and
// mayConfirm skip KindAddon slots while still working for built-in slots.
func TestAddonWakeSkipsConfirmFaint(t *testing.T) {
	w := newWatcher(t, config.OnHA{Confirm: true})
	if err := config.Set().OnHA().ConfirmBelowScore(25); err != nil {
		t.Fatal(err)
	}

	addonWords := []string{"addon_porcupine:jarvis"}
	w.words.Store(&addonWords)
	if w.mayConfirm(0) {
		t.Fatal("mayConfirm returned true for KindAddon slot")
	}
	if w.confirmFaint(0, w.at, wakeClarity{dB: 5, measured: true}) {
		t.Fatal("confirmFaint sent KindAddon wake to Home Assistant")
	}
	if w.watch != nil || w.opened() != 0 {
		t.Fatalf("confirmFaint opened watch for KindAddon: watch=%+v runs=%d", w.watch, w.opened())
	}

	// Built-in wake word in slot 0 is still confirmed normally.
	builtinWords := []string{wake.DefaultModel}
	w.words.Store(&builtinWords)
	if !w.confirmFaint(0, w.at, wakeClarity{dB: 5, measured: true}) {
		t.Fatal("confirmFaint skipped built-in slot")
	}
}
