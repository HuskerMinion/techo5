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
	nearOverEcho func() bool
	talkBack     func() bool
	ringing      func() bool
	takes        func() bool
	callWake     func() bool
	stopHang     func() bool
	commands     func() int
	wakeCrossed  func(slot int, score, cutoff float64, endAt time.Time, endSample uint64, tail bool)
	trigger      func(slot int, at time.Time, hold bool, gate func(open func()))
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
	if g.callWake == nil {
		g.callWake = func() bool { return config.Get().Home.CallWake }
	}
	if g.stopHang == nil {
		g.stopHang = func() bool { return config.Get().Wake.Hangup.StopWord() }
	}
	if g.commands == nil {
		g.commands = d.commandsListening
	}
	if g.wakeCrossed == nil {
		g.wakeCrossed = func(slot int, score, cutoff float64, endAt time.Time, endSample uint64, tail bool) {
			voice.Get().WakeCrossedAddon(slot, score, cutoff, endAt, endSample, tail)
		}
	}
	if g.trigger == nil {
		g.trigger = func(slot int, at time.Time, hold bool, gate func(open func())) {
			if !hold {
				nearest.Get().Woke(slot)
				return
			}
			nearest.Get().WokeGated(slot, at, gate)
		}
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
	now := time.Now()
	if d.addonGates != nil && d.addonGates.now != nil {
		now = d.addonGates.now()
	}
	d.addonMu.Lock()
	d.addonSettleUntil = now.Add(forDur)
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

// AddonSlotOf returns the 1-based slot (1 or 2) running globalID, or (0, false) if not selected.
func (d *Detect) AddonSlotOf(globalID string) (int, bool) {
	d.addonMu.Lock()
	defer d.addonMu.Unlock()
	for i, m := range d.addonSlots {
		if m != nil && m.ID == globalID {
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
	d.reconcileAddonWords(
		func() []string { return voice.SavedWakeWords(d.library().AssistantModels()) },
		turn.ActiveWakeWords,
		turn.SetActiveWakeWords,
	)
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
		if !ok || next.Tail != cur.Tail || next.Phrase != cur.Phrase {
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
		if m != nil && m.ID == globalID {
			slotIdx = i
			model = *m
			break
		}
	}
	settleUntil := d.addonSettleUntil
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
	if now.Before(settleUntil) {
		return 0, "wake words are settling after unmute"
	}
	if !lastHit.IsZero() && now.Sub(lastHit) < Refractory {
		return 0, "wake word slot is in refractory period"
	}
	if g.listening() {
		return 0, "a voice turn is already listening"
	}

	st := g.phoneState()
	var talking, near bool
	if st.Phase != phone.Idle {
		talking = g.farEnd()
		near = g.nearOverEcho()
	}
	h := heard{
		phase:    st.Phase,
		talkBack: g.talkBack(),
		ringing:  g.ringing(),
		stopHang: g.stopHang(),
		callWake: g.callWake(),
		farEnd:   talking && !near,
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

	margin := score - cutoff
	if cutoff == 0 {
		margin = score
	}
	hold := g.commands() > 0
	gate, ok := d.contest.wakeHeard(margin, hold)
	if !ok {
		return 0, "a command word was heard more surely"
	}

	// Atomically verify the slot still holds globalID and stamp refractory so concurrent reports
	// cannot both slip through inside the 800 ms refractory window.
	d.addonMu.Lock()
	still := d.addonSlots[slotIdx] != nil && d.addonSlots[slotIdx].ID == globalID
	if still && !d.addonRefractory[slotIdx].IsZero() && now.Sub(d.addonRefractory[slotIdx]) < Refractory {
		d.addonMu.Unlock()
		return 0, "wake word slot is in refractory period"
	}
	if still {
		d.addonRefractory[slotIdx] = now
	}
	d.addonMu.Unlock()
	if !still {
		return 0, "wake word is not selected in any slot"
	}

	slog.Info("wake detected", "addon", addonID, "slot", slotIdx+1, "id", globalID,
		"score", score, "cutoff", cutoff, "tail", model.Tail)
	if d.direction != nil {
		d.direction.set()
	}
	if d.score != nil {
		d.score.Set(float32(score))
	}
	g.wakeCrossed(slotIdx, score, cutoff, endAt, endSample, model.Tail)
	g.trigger(slotIdx, endAt, hold, gate)
	return slotIdx + 1, ""
}
