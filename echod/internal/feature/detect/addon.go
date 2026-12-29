package detect

import (
	"log/slog"
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/nearest"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
	"github.com/HuskerMinion/techo5/echod/internal/feature/talkback"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// addonContestMargin is the contest margin used for add-on wake word detections when competing
// against a local command word. An add-on's own score and cutoff are untrusted and on an arbitrary
// scale, so zero margin ensures a real built-in command word crossing above its cutoff always wins
// over an add-on wake word while add-on wakes still proceed when no command word crossed.
const addonContestMargin = 0

// addonStopWindow is how long after the end of an add-on's accepted wake its engine's "stop" may
// end, as a sample count at 16 kHz (2 s): "Alexa, stop" said as one phrase, as a stock Echo takes it.
const addonStopWindow = 2 * mic.Rate

// vendorStopGrace bounds how long after Detect accepted a vendor wake word its follow-up STOP may
// arrive in wall time: vendorwake.Runner already enforces the exact 2 s sample window on the
// helper's stream, and this leaves room for helper buffering and scheduling while keeping an old
// wake from pairing with a later STOP whose own wake was suppressed.
const vendorStopGrace = 4 * time.Second

// stopOverlap is how close TECHO5's own stop word and an add-on's "<word>, stop" are taken as one
// "stop" heard by both: the second does not interrupt again, which would end a ring and then pause
// the music under it.
const stopOverlap = time.Second

// addonNow is the add-on gates' clock, the real one outside tests.
func (d *Detect) addonNow() time.Time {
	if d.addonGates != nil && d.addonGates.now != nil {
		return d.addonGates.now()
	}
	return time.Now()
}

// ownStop records TECHO5's own stop word interrupting, and reports whether it should: not within
// stopOverlap after an add-on's stop already did.
func (d *Detect) ownStop() bool {
	now := d.addonNow()
	d.addonMu.Lock()
	defer d.addonMu.Unlock()
	if !d.addonStopAt.IsZero() && now.Sub(d.addonStopAt) < stopOverlap {
		return false
	}
	d.ownStopAt = now
	return true
}

// addonWake is an add-on's last accepted wake, which one stop of the same word may follow.
type addonWake struct {
	globalID  string
	endSample uint64
}

// addonWakeGates holds the device checks and side effects for ReportAddonWake so unit tests can
// drive every gate without touching global singletons. Nil fields fall back to the real features.
type addonWakeGates struct {
	now          func() time.Time
	muted        func() bool
	softwareCut  func() bool
	listening    func() bool
	turnOpen     func() bool
	canAnswer    func(slot int) bool
	phoneState   func() phone.State
	farEnd       func() bool
	farAudible   func() bool
	nearOverEcho func() bool
	talkBack     func() bool
	ringing      func() bool
	takes        func() bool
	stopHang     func() bool
	commands     func() int
	wakeCrossed  func(slot int, score, cutoff float64, endAt time.Time, endSample uint64, tail bool) uint64
	trigger      func(slot int, at time.Time, token uint64, hold bool, gate func(open func()))
	sounding     func() bool
	interrupt    func()
}

func (d *Detect) gates() addonWakeGates {
	var g addonWakeGates
	if d.addonGates != nil {
		g = *d.addonGates
	}
	if g.now == nil {
		g.now = time.Now
	}
	if g.muted == nil {
		g.muted = func() bool {
			on, err := mute.Get().Muted()
			return err != nil || on
		}
	}
	if g.softwareCut == nil {
		g.softwareCut = privacy.SoftwareCut
	}
	if g.listening == nil {
		g.listening = func() bool { return voice.Get().Listening() }
	}
	if g.turnOpen == nil {
		g.turnOpen = func() bool { return voice.Get().Busy() }
	}
	if g.canAnswer == nil {
		g.canAnswer = func(slot int) bool { return voice.Get().CanAnswer(slot) }
	}
	if g.phoneState == nil {
		g.phoneState = func() phone.State { return phone.Get().State() }
	}
	if g.farEnd == nil {
		g.farEnd = func() bool { return phone.Get().FarEndTalking() }
	}
	if g.farAudible == nil {
		g.farAudible = func() bool { return phone.Get().FarEndAudible() }
	}
	if g.nearOverEcho == nil {
		g.nearOverEcho = func() bool { return mic.Get().NearOverEchoInfo().Near }
	}
	if g.talkBack == nil {
		g.talkBack = func() bool { return talkback.Get().Busy() }
	}
	if g.ringing == nil {
		g.ringing = ring.IsSounding
	}
	if g.takes == nil {
		g.takes = func() bool { return takes.Get().Holding() }
	}
	if g.stopHang == nil {
		g.stopHang = func() bool { return config.Get().Wake.Hangup.StopWord() }
	}
	if g.commands == nil {
		g.commands = d.commandsListening
	}
	if g.wakeCrossed == nil {
		g.wakeCrossed = func(slot int, score, cutoff float64, endAt time.Time, endSample uint64, tail bool) uint64 {
			return voice.Get().WakeCrossedAddon(slot, score, cutoff, endAt, endSample, tail)
		}
	}
	if g.trigger == nil {
		g.trigger = func(slot int, at time.Time, token uint64, hold bool, gate func(open func())) {
			nearest.Get().WokeAddon(slot, at, token, hold, gate)
		}
	}
	if g.sounding == nil {
		g.sounding = func() bool { return voice.Get().Sounding() }
	}
	if g.interrupt == nil {
		g.interrupt = func() { voice.Get().Interrupt() }
	}
	return g
}

// SetSlotsChanged registers a callback fired after wake word slots finish loading so addonhost can
// emit wake.active events to add-ons whose words were selected or deselected.
func (d *Detect) SetSlotsChanged(fn func()) {
	d.addonMu.Lock()
	d.onSlotsChanged = fn
	d.addonMu.Unlock()
}

// setAddonSettle records the post-unmute settle window for add-on wake reports so they ignore
// unmute sounds on the same schedule as TECHO5's own detector.
func (d *Detect) setAddonSettle(forDur time.Duration) {
	now := d.addonNow()
	d.addonMu.Lock()
	d.addonSettleUntil = now.Add(forDur)
	clear(d.vendorLastWake)
	d.addonMu.Unlock()
}

// AddonActiveSlots returns a snapshot of the add-on wake word models currently active in slots 0..1.
func (d *Detect) AddonActiveSlots() [wakeword.Slots]*wake.Model {
	d.addonMu.Lock()
	defer d.addonMu.Unlock()
	var out [wakeword.Slots]*wake.Model
	for i, m := range d.addonSlots {
		if m != nil {
			cp := *m
			out[i] = &cp
		}
	}
	return out
}

// AddonSlotOf returns the 1-based slot (1 or 2) running globalID owned by addonID, or (0, false)
// if not selected.
func (d *Detect) AddonSlotOf(addonID, globalID string) (int, bool) {
	d.addonMu.Lock()
	defer d.addonMu.Unlock()
	for i, m := range d.addonSlots {
		if m != nil && m.ID == globalID && m.Addon == addonID {
			return i + 1, true
		}
	}
	return 0, false
}

// ReconcileAddonWords reloads wake word slots from the saved selection against the current live
// assistant models (disk + add-ons) without writing state.json. When an add-on registers a word
// that was already saved, that slot switches from its fallback word to the add-on word; when an
// add-on disconnects, stops, or unregisters an active word, its slot immediately falls back so the
// device is never left deaf.
func (d *Detect) ReconcileAddonWords() {
	turn := voice.Get()
	turn.WithWakeSelectLock(func() {
		d.reconcileAddonWords(
			func() []string { return voice.SavedWakeWords(d.library().AssistantModels()) },
			turn.ActiveWakeWords,
			turn.SetActiveWakeWords,
		)
	})
}

func (d *Detect) reconcileAddonWords(saved, running func() []string, setActive func([]string)) {
	d.loading.Lock()
	defer d.loading.Unlock()

	want := saved()
	now := running()
	if slices.Equal(want, now) && !d.addonSlotMetadataChanged(want) {
		return
	}
	// Clear any cached refusal so newly registered add-on words are always tried.
	d.refused = nil
	accepted := d.loadFrom(want, d.library().OnDisk)
	setActive(accepted)
}

// addonSlotMetadataChanged reports whether any currently active add-on slot has updated metadata
// (such as Tail or Phrase) in the library, even though the active slot IDs did not change.
func (d *Detect) addonSlotMetadataChanged(want []string) bool {
	models := d.library().AddonModels()
	d.addonMu.Lock()
	defer d.addonMu.Unlock()
	for slot, cur := range d.addonSlots {
		if cur == nil {
			continue
		}
		if slot >= len(want) || want[slot] != cur.ID {
			return true
		}
		next, ok := wake.Find(models, cur.ID)
		if !ok || next.Addon != cur.Addon || next.Tail != cur.Tail || next.Phrase != cur.Phrase {
			return true
		}
	}
	return false
}

// ReportAddonWake validates device state for an add-on wake word report and, when accepted, enters
// TECHO5's normal wake word path (direction, score, wake crossing, command-word contest, and
// nearest-device arbitration). It returns the 1-based slot on accept, or (0, reason) when busy.
func (d *Detect) ReportAddonWake(addonID, globalID string, score, cutoff float64, endAt time.Time, endSample uint64) (int, string) {
	g := d.gates()
	now := g.now()

	d.addonMu.Lock()
	slotIdx := -1
	var model wake.Model
	for i, m := range d.addonSlots {
		if m != nil && m.ID == globalID && m.Addon == addonID {
			slotIdx = i
			model = *m
			break
		}
	}
	settleUntil := d.addonSettleUntil
	prevEnd, hadPrevEnd := d.addonLastEnd[addonID]
	var lastHit time.Time
	if slotIdx >= 0 {
		lastHit = d.addonRefractory[slotIdx]
	}
	d.addonMu.Unlock()

	if slotIdx < 0 {
		return 0, "wake word is not selected in any slot"
	}
	if g.muted() || g.softwareCut() {
		return 0, "microphones are muted"
	}
	if !settleUntil.IsZero() && (now.Before(settleUntil) || endAt.IsZero() || endAt.Before(settleUntil)) {
		return 0, "wake words are settling after unmute"
	}
	if !lastHit.IsZero() && now.Sub(lastHit) < Refractory {
		return 0, "wake word slot is in refractory period"
	}
	if hadPrevEnd && endSample <= prevEnd {
		return 0, "wake word frame has already been reported"
	}
	if g.listening() {
		return 0, "a voice turn is already listening"
	}

	st := g.phoneState()
	var talking, audible, near bool
	if st.Phase != phone.Idle {
		talking = g.farEnd()
		audible = g.farAudible()
		near = g.nearOverEcho()
	}
	h := heard{
		phase:    st.Phase,
		talkBack: g.talkBack(),
		ringing:  g.ringing(),
		stopHang: g.stopHang(),
		// An add-on word never wakes during a call, whatever Wake word during calls says
		// (docs/addon-wake-plan.md): the 20 ms frame drain is not the only thing holding that.
		callWake: false,
		farEnd:   phone.FarEndBlocks(talking, audible, near),
		turnOpen: g.turnOpen(),
		waiting:  st.Waiting,
		takes:    g.takes(),
	}
	if routeFor(slotIdx, h) != routeTurn {
		return 0, "device is busy on a call, camera talk-back, or recording"
	}
	if !g.canAnswer(slotIdx) {
		return 0, "device cannot answer a voice turn right now"
	}

	// Atomically verify the slot still holds (addonID, globalID), stamp refractory, and advance the
	// per-add-on EndSample watermark before entering the command-word contest so a losing concurrent
	// report cannot leave a held wake in contest or replay an accepted sample across slots.
	d.addonMu.Lock()
	// An add-on never opens a turn it answers itself. The settings refuse the pair, but the slot's word and
	// who answers it change one after the other, and a report may come in between.
	own := config.Get().Wake.Slot(slotIdx).Talk == addonID
	still := !own && d.addonSlots[slotIdx] != nil && d.addonSlots[slotIdx].ID == globalID && d.addonSlots[slotIdx].Addon == addonID
	prevHit := d.addonRefractory[slotIdx]
	prevEnd, hadPrevEnd = d.addonLastEnd[addonID]
	if still && !prevHit.IsZero() && now.Sub(prevHit) < Refractory {
		d.addonMu.Unlock()
		return 0, "wake word slot is in refractory period"
	}
	if still && hadPrevEnd && endSample <= prevEnd {
		d.addonMu.Unlock()
		return 0, "wake word frame has already been reported"
	}
	if still {
		d.addonRefractory[slotIdx] = now
		if d.addonLastEnd == nil {
			d.addonLastEnd = map[string]uint64{}
		}
		d.addonLastEnd[addonID] = endSample
	}
	d.addonMu.Unlock()
	if own {
		return 0, "this add-on answers the wake word itself"
	}
	if !still {
		return 0, "wake word is not selected in any slot"
	}

	hold := g.commands() > 0
	gate, ok := d.contest.wakeHeard(addonContestMargin, hold)
	if !ok {
		d.addonMu.Lock()
		if d.addonRefractory[slotIdx].Equal(now) {
			d.addonRefractory[slotIdx] = prevHit
		}
		if d.addonLastEnd[addonID] == endSample {
			if hadPrevEnd {
				d.addonLastEnd[addonID] = prevEnd
			} else {
				delete(d.addonLastEnd, addonID)
			}
		}
		d.addonMu.Unlock()
		return 0, "a command word was heard more surely"
	}

	slog.Info("wake detected", "addon", addonID, "slot", slotIdx+1, "id", globalID,
		"score", score, "cutoff", cutoff, "tail", model.Tail)
	if d.direction != nil {
		d.direction.set()
	}
	if d.score != nil {
		d.score.Set(float32(score))
	}
	d.addonMu.Lock()
	if d.addonLastWake == nil {
		d.addonLastWake = map[string]addonWake{}
	}
	d.addonLastWake[addonID] = addonWake{globalID: globalID, endSample: endSample}
	d.addonMu.Unlock()
	token := g.wakeCrossed(slotIdx, score, cutoff, endAt, endSample, model.Tail)
	// Pass now (not endAt, which can be up to 4 s old) into nearest-device arbitration so window,
	// repeat suppression (kept = 3 s), and waited timing are anchored to when the claim is made.
	g.trigger(slotIdx, now, token, hold, gate)
	return slotIdx + 1, ""
}

// stopAfterWake runs the shared "<word>, stop" gates (mute, call/talk-back/takes, sounding, and
// overlap with TECHO5's own stop word) and calls voice.Interrupt when accepted. consume runs under
// addonMu only once every gate passes and reports whether the preceding wake is still open for
// this stop.
func (d *Detect) stopAfterWake(consume func() bool, logAccept func()) (bool, string) {
	g := d.gates()
	if g.muted() || g.softwareCut() {
		return false, "microphones are muted"
	}
	st := g.phoneState()
	h := heard{
		phase:    st.Phase,
		talkBack: g.talkBack(),
		ringing:  g.ringing(),
		stopHang: g.stopHang(),
		turnOpen: g.turnOpen(),
		waiting:  st.Waiting,
		takes:    g.takes(),
	}
	if routeFor(StopSlot, h) != routeInterrupt {
		return false, "device is busy on a call, camera talk-back, or recording"
	}
	if !g.sounding() {
		return false, "nothing is sounding to stop"
	}

	// One stop per wake: taken only if no other report replaced or used the wake meanwhile.
	// One "stop" heard by TECHO5's stop word too interrupts once: the wake is used up either way.
	now := g.now()
	d.addonMu.Lock()
	ok := consume()
	already := !d.ownStopAt.IsZero() && now.Sub(d.ownStopAt) < stopOverlap
	if ok && !already {
		d.addonStopAt = now
	}
	d.addonMu.Unlock()
	if !ok {
		return false, "stop follows no accepted wake of this word"
	}
	if already {
		return false, "the stop word already stopped it"
	}

	if logAccept != nil {
		logAccept()
	}
	g.interrupt()
	return true, ""
}

// ReportAddonStop takes an add-on's "<word>, stop" (wake.report with stop): the "stop" its engine
// heard right after a wake of its own word, which TECHO5 then handles as its own stop word, through
// voice.Interrupt. It is not a stop word of the add-on's: the Stop word stays TECHO5's
// (docs/addon-wake-plan.md, section 8), and this only ever follows a wake TECHO5 accepted on this
// device: taken for its word before nearest-device arbitration and the hold gate, so a wake this
// device then loses still lets its stop through, as TECHO5's own stop word is not arbitrated either.
//
// It is refused unless the word is still selected, its last wake from this add-on was this word and
// accepted, the stop ends after that wake and within addonStopWindow of it, the microphones are on,
// the stop word would interrupt (not in a call or a camera talk-back, nor in takes unless a ring
// sounds) and something sounds.
// With nothing sounding "stop" is an ordinary word ("Alexa, stop the timer") and is left to the
// turn. One wake is followed by one stop at most. It returns the 1-based slot on accept, or
// (0, reason).
func (d *Detect) ReportAddonStop(addonID, globalID string, endSample uint64) (int, string) {
	d.addonMu.Lock()
	slotIdx := -1
	for i, m := range d.addonSlots {
		if m != nil && m.ID == globalID && m.Addon == addonID {
			slotIdx = i
			break
		}
	}
	last, hadWake := d.addonLastWake[addonID]
	d.addonMu.Unlock()

	if slotIdx < 0 {
		return 0, "wake word is not selected in any slot"
	}
	if !hadWake || last.globalID != globalID {
		return 0, "stop follows no accepted wake of this word"
	}
	if endSample <= last.endSample || endSample-last.endSample > addonStopWindow {
		return 0, "stop is not within 2 s after the wake word"
	}

	ok, reason := d.stopAfterWake(func() bool {
		cur, ok := d.addonLastWake[addonID]
		if !ok || cur != last {
			return false
		}
		delete(d.addonLastWake, addonID)
		return true
	}, func() {
		slog.Info("stop after an add-on wake word", "addon", addonID, "slot", slotIdx+1, "id", globalID)
	})
	if !ok {
		return 0, reason
	}
	return slotIdx + 1, ""
}

func (d *Detect) vendorSlotOf(id string) int {
	if d.engine == nil {
		return -1
	}
	for slot := range wakeword.Slots {
		if m, ok := d.engine.Loaded(slot); ok && m.Kind == wake.KindVendor && m.ID == id {
			return slot
		}
	}
	return -1
}

// noteVendorWake records an accepted vendor wake word so a follow-up STOP from the same engine
// can interrupt through stopAfterWake.
func (d *Detect) noteVendorWake(id string) {
	now := d.addonNow()
	d.addonMu.Lock()
	if d.vendorLastWake == nil {
		d.vendorLastWake = map[string]time.Time{}
	}
	d.vendorLastWake[id] = now
	d.addonMu.Unlock()
}

// reportVendorStop handles a follow-up STOP reported by the built-in vendor engine right after an
// accepted wake word, reusing stopAfterWake (the same gates, overlap suppression, and
// voice.Interrupt path as ReportAddonStop).
func (d *Detect) reportVendorStop(id string) (int, string) {
	slotIdx := d.vendorSlotOf(id)
	if slotIdx < 0 {
		return 0, "wake word is not selected in any slot"
	}

	now := d.addonNow()
	d.addonMu.Lock()
	wakeAt, hadWake := d.vendorLastWake[id]
	d.addonMu.Unlock()
	elapsed := now.Sub(wakeAt)
	if !hadWake || elapsed < 0 || elapsed > vendorStopGrace {
		return 0, "stop follows no accepted wake of this word"
	}

	ok, reason := d.stopAfterWake(func() bool {
		cur, ok := d.vendorLastWake[id]
		if !ok || !cur.Equal(wakeAt) {
			return false
		}
		delete(d.vendorLastWake, id)
		return true
	}, func() {
		slog.Info("stop after a vendor wake word", "slot", slotIdx+1, "id", id)
	})
	if !ok {
		return 0, reason
	}
	return slotIdx + 1, ""
}
