package addonhost

import (
	"cmp"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/detect"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Add-on wake words ("wake1", docs/addon-wake-plan.md): tracks wake words registered in memory by
// running add-ons, publishes them into wake.Library, reconciles slots with detect, notifies each
// add-on via wake.active when its own slots change, and coalesces Home Assistant reconnects so
// burst registrations trigger at most one reconnect.
//
// Nothing is written to flash for registration, disconnect, crash, or disable. state.json is only
// touched when an add-on is removed or updated to drop wake.detect, and only if a saved slot still
// points to one of that add-on's wake word IDs.

const wakeReconnectCoalesce = 500 * time.Millisecond

// wakeReconnectFloor is the minimum interval between add-on-driven Home Assistant reconnects;
// a variable so tests can shorten it.
var wakeReconnectFloor = 60 * time.Second

type wakeDevice struct {
	lib           *wake.Library
	reconcile     func()
	activeSlots   func() [wakeword.Slots]*wake.Model
	slotOf        func(addonID, globalID string) (int, bool)
	report        func(addonID, globalID string, score, cutoff float64, endAt time.Time, endSample uint64) (int, string)
	stop          func(addonID, globalID string, endSample uint64) (int, string)
	setOnChanged  func(func())
	reconnect     func()
	savedSlots    func() []config.WakeWord
	clearSlotID   func(slot int) error
	reconnectWait time.Duration
}

type wakeEntry struct {
	localID   string
	globalID  string
	phrase    string
	languages []string
	tail      bool
}

type hostWake struct {
	h   *Host
	dev wakeDevice

	mu            sync.Mutex
	byAddon       map[string]map[string]wakeEntry // addonID -> localID -> entry
	lastActive    map[string][]addonapi.WakeActiveWord
	lastModels    []wake.Model
	reconn        *time.Timer
	reconnGen     uint64
	lastReconnect time.Time
	notifyPending bool
	notifyRunning bool
}

// startWake wires add-on wake word detection (wake1) on devices with microphones.
func (h *Host) startWake() {
	if !layout.HasMicrophone() {
		return
	}
	dev := wakeDevice{
		lib:       wake.Lib(),
		reconcile: func() { detect.Get().ReconcileAddonWords() },
		activeSlots: func() [wakeword.Slots]*wake.Model {
			return detect.Get().AddonActiveSlots()
		},
		slotOf: func(addonID, globalID string) (int, bool) {
			return detect.Get().AddonSlotOf(addonID, globalID)
		},
		report: func(addonID, globalID string, score, cutoff float64, endAt time.Time, endSample uint64) (int, string) {
			return detect.Get().ReportAddonWake(addonID, globalID, score, cutoff, endAt, endSample)
		},
		stop: func(addonID, globalID string, endSample uint64) (int, string) {
			return detect.Get().ReportAddonStop(addonID, globalID, endSample)
		},
		setOnChanged: func(fn func()) { detect.Get().SetSlotsChanged(fn) },
		reconnect:    func() { wakeword.ReconnectWhenIdle() },
		savedSlots: func() []config.WakeWord {
			return config.Get().Wake.Words
		},
		clearSlotID: func(slot int) error {
			return config.Set().Wake(slot).ID("")
		},
		reconnectWait: wakeReconnectCoalesce,
	}
	h.startWakeWith(dev)
}

func (h *Host) startWakeWith(dev wakeDevice) {
	if dev.reconnectWait <= 0 {
		dev.reconnectWait = wakeReconnectCoalesce
	}
	w := &hostWake{
		h:          h,
		dev:        dev,
		byAddon:    map[string]map[string]wakeEntry{},
		lastActive: map[string][]addonapi.WakeActiveWord{},
	}
	h.wake = w
	if dev.setOnChanged != nil {
		dev.setOnChanged(func() { w.notifyActive() })
	}
	h.srv.SetWake(w)
}

func (w *hostWake) addonDisplayName(addonID string) string {
	if w.h != nil && w.h.names != nil {
		if name := strings.TrimSpace(addonapi.StripHidden(w.h.names()[addonID])); name != "" {
			return name
		}
	}
	return addonID
}

// Register adds or updates one wake word owned by addonID.
func (w *hostWake) Register(addonID string, req addonapi.WakeRegister) (addonapi.WakeRegisterResult, error) {
	globalID := addonapi.WakeWordID(addonID, req.ID)
	phrase := fmt.Sprintf("%s (%s)", req.Phrase, w.addonDisplayName(addonID))

	// Check case-folded collision against disk models and saved-slot ownership outside w.mu.
	if w.dev.lib != nil {
		for _, m := range w.dev.lib.Ours() {
			if strings.EqualFold(m.Phrase, phrase) {
				return addonapi.WakeRegisterResult{}, addonapi.Errorf(addonapi.CodeBadRequest,
					"wake word phrase %q is already in use", phrase)
			}
		}
	}
	if w.dev.savedSlots != nil {
		for _, sw := range w.dev.savedSlots() {
			if sw.ID == globalID && sw.Addon != "" && sw.Addon != addonID {
				return addonapi.WakeRegisterResult{}, addonapi.Errorf(addonapi.CodeBadRequest,
					"that wake word id is taken by another add-on")
			}
		}
	}

	w.mu.Lock()
	own := w.byAddon[addonID]
	_, updating := own[req.ID]
	if !updating {
		if len(own) >= addonapi.MaxWakeWordsPerAddon {
			w.mu.Unlock()
			return addonapi.WakeRegisterResult{}, addonapi.Errorf(addonapi.CodeBusy,
				"at most %d wake words per add-on", addonapi.MaxWakeWordsPerAddon)
		}
		total := 0
		for _, m := range w.byAddon {
			total += len(m)
		}
		if total >= addonapi.MaxWakeWordsTotal {
			w.mu.Unlock()
			return addonapi.WakeRegisterResult{}, addonapi.Errorf(addonapi.CodeBusy,
				"at most %d add-on wake words across all add-ons", addonapi.MaxWakeWordsTotal)
		}
	}

	// Refuse duplicate global IDs (possible if two add-on IDs differ only in '-' vs '_') and
	// case-folded duplicate phrases across all registered add-on wake words.
	for otherAddon, words := range w.byAddon {
		for otherLocal, e := range words {
			if otherAddon == addonID && otherLocal == req.ID {
				continue
			}
			if e.globalID == globalID {
				w.mu.Unlock()
				return addonapi.WakeRegisterResult{}, addonapi.Errorf(addonapi.CodeBadRequest,
					"that wake word id is taken by another add-on")
			}
			if strings.EqualFold(e.phrase, phrase) {
				w.mu.Unlock()
				return addonapi.WakeRegisterResult{}, addonapi.Errorf(addonapi.CodeBadRequest,
					"wake word phrase %q is already registered", phrase)
			}
		}
	}

	if own == nil {
		own = map[string]wakeEntry{}
		w.byAddon[addonID] = own
	}
	own[req.ID] = wakeEntry{
		localID:   req.ID,
		globalID:  globalID,
		phrase:    phrase,
		languages: slices.Clone(req.Languages),
		tail:      req.Tail,
	}
	models := w.snapshotModelsLocked()
	changed := w.modelsChangedLocked(models)
	w.mu.Unlock()

	w.apply(models, changed)

	var slot int
	var active bool
	if w.dev.slotOf != nil {
		slot, active = w.dev.slotOf(addonID, globalID)
	}
	return addonapi.WakeRegisterResult{
		ID:         req.ID,
		WakeWordID: globalID,
		Phrase:     phrase,
		Active:     active,
		Slot:       slot,
	}, nil
}

// Unregister removes one wake word owned by addonID and falls back any slot using it.
func (w *hostWake) Unregister(addonID, localID string) error {
	w.mu.Lock()
	own := w.byAddon[addonID]
	if _, ok := own[localID]; !ok {
		w.mu.Unlock()
		return addonapi.Errorf(addonapi.CodeNotFound, "wake word %q is not registered", localID)
	}
	delete(own, localID)
	if len(own) == 0 {
		delete(w.byAddon, addonID)
	}
	models := w.snapshotModelsLocked()
	changed := w.modelsChangedLocked(models)
	w.mu.Unlock()

	w.apply(models, changed)
	return nil
}

// Status returns all wake words registered by addonID, sorted by local ID, with active slot info.
func (w *hostWake) Status(addonID string) addonapi.WakeStatus {
	w.mu.Lock()
	own := w.byAddon[addonID]
	entries := make([]wakeEntry, 0, len(own))
	for _, e := range own {
		entries = append(entries, e)
	}
	w.mu.Unlock()

	slices.SortFunc(entries, func(a, b wakeEntry) int { return cmp.Compare(a.localID, b.localID) })
	out := addonapi.WakeStatus{Words: make([]addonapi.WakeWordStatus, 0, len(entries))}
	for _, e := range entries {
		var slot int
		var active bool
		if w.dev.slotOf != nil {
			slot, active = w.dev.slotOf(addonID, e.globalID)
		}
		out.Words = append(out.Words, addonapi.WakeWordStatus{
			ID:         e.localID,
			WakeWordID: e.globalID,
			Phrase:     e.phrase,
			Active:     active,
			Slot:       slot,
		})
	}
	return out
}

// Report forwards a validated wake.report to detect.ReportAddonWake, or one with stop to
// detect.ReportAddonStop.
func (w *hostWake) Report(addonID string, r serve.WakeReport) (addonapi.WakeReportResult, error) {
	w.mu.Lock()
	e, ok := w.byAddon[addonID][r.LocalID]
	w.mu.Unlock()
	if !ok {
		return addonapi.WakeReportResult{}, addonapi.Errorf(addonapi.CodeNotFound,
			"wake word %q is not registered", r.LocalID)
	}
	var slot int
	var busyReason string
	switch {
	case r.Stop && w.dev.stop != nil:
		slot, busyReason = w.dev.stop(addonID, e.globalID, r.EndSample)
	case !r.Stop && w.dev.report != nil:
		slot, busyReason = w.dev.report(addonID, e.globalID, r.Score, r.Cutoff, r.EndAt, r.EndSample)
	default:
		return addonapi.WakeReportResult{}, addonapi.Errorf(addonapi.CodeUnavailable,
			"wake word reporting is not wired")
	}
	if slot == 0 {
		return addonapi.WakeReportResult{}, addonapi.Errorf(addonapi.CodeBusy, "%s", busyReason)
	}
	return addonapi.WakeReportResult{Accepted: true, Slot: slot}, nil
}

// Drop removes every wake word owned by addonID when it disconnects, stops, or crashes, falling
// back active slots in memory without touching state.json.
func (w *hostWake) Drop(addonID string) {
	w.mu.Lock()
	had := len(w.byAddon[addonID]) > 0
	delete(w.byAddon, addonID)
	delete(w.lastActive, addonID)
	if !had {
		w.mu.Unlock()
		return
	}
	models := w.snapshotModelsLocked()
	changed := w.modelsChangedLocked(models)
	w.mu.Unlock()

	w.apply(models, changed)
}

func (w *hostWake) snapshotModelsLocked() []wake.Model {
	var out []wake.Model
	for addonID, words := range w.byAddon {
		for _, e := range words {
			out = append(out, wake.Model{
				ID:        e.globalID,
				Phrase:    e.phrase,
				Kind:      wake.KindAddon,
				Addon:     addonID,
				Languages: slices.Clone(e.languages),
				Tail:      e.tail,
			})
		}
	}
	slices.SortFunc(out, func(a, b wake.Model) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// modelsChangedLocked reports whether what Home Assistant is offered (id, phrase, add-on and
// languages) changed. Tail is never advertised, so changing it alone must not drop the connection.
func (w *hostWake) modelsChangedLocked(next []wake.Model) bool {
	if len(w.lastModels) != len(next) {
		w.lastModels = cloneWakeModels(next)
		return true
	}
	for i := range next {
		a, b := w.lastModels[i], next[i]
		if a.ID != b.ID || a.Phrase != b.Phrase || a.Addon != b.Addon || !slices.Equal(a.Languages, b.Languages) {
			w.lastModels = cloneWakeModels(next)
			return true
		}
	}
	return false
}

func cloneWakeModels(in []wake.Model) []wake.Model {
	if len(in) == 0 {
		return nil
	}
	out := make([]wake.Model, len(in))
	for i, m := range in {
		m.Languages = slices.Clone(m.Languages)
		out[i] = m
	}
	return out
}

func (w *hostWake) apply(models []wake.Model, advertisedChanged bool) {
	if w.dev.lib != nil {
		w.dev.lib.SetAddonWords(models)
	}
	if w.dev.reconcile != nil {
		w.dev.reconcile()
	}
	w.notifyActive()
	if advertisedChanged {
		w.scheduleReconnect()
	}
}

// notifyActive schedules wake.active delivery outside the caller's locks (such as serve's wakeMu
// and detect's loading lock) and serializes snapshots on one worker so concurrent changes cannot
// overtake each other and leave lastActive stale.
func (w *hostWake) notifyActive() {
	if w.dev.activeSlots == nil {
		return
	}
	w.mu.Lock()
	w.notifyPending = true
	if w.notifyRunning {
		w.mu.Unlock()
		return
	}
	w.notifyRunning = true
	w.mu.Unlock()
	safe.Go("wake1 active notify", w.drainNotify)
}

func (w *hostWake) drainNotify() {
	done := false
	defer func() {
		if !done {
			w.mu.Lock()
			w.notifyRunning = false
			w.mu.Unlock()
		}
	}()
	for {
		w.mu.Lock()
		if !w.notifyPending {
			w.notifyRunning = false
			done = true
			w.mu.Unlock()
			return
		}
		w.notifyPending = false
		w.mu.Unlock()

		w.emitActiveOnce()
	}
}

// emitActiveOnce compares current active add-on slots against lastActive and sends wake.active to
// every add-on whose active slot set changed. Always called from drainNotify, one pass at a time.
func (w *hostWake) emitActiveOnce() {
	if w.dev.activeSlots == nil {
		return
	}
	slots := w.dev.activeSlots()

	type pendingEmit struct {
		addonID string
		words   []addonapi.WakeActiveWord
	}
	var emits []pendingEmit

	w.mu.Lock()
	// Consider every add-on that either currently has registered words or previously received a
	// non-empty wake.active event (so unregistering its last active word notifies it with []).
	addonIDs := map[string]bool{}
	for id := range w.byAddon {
		addonIDs[id] = true
	}
	for id, prev := range w.lastActive {
		if len(prev) > 0 {
			addonIDs[id] = true
		}
	}
	for addonID := range addonIDs {
		var cur []addonapi.WakeActiveWord
		words := w.byAddon[addonID]
		for slotIdx, m := range slots {
			if m == nil || m.Kind != wake.KindAddon || m.Addon != addonID {
				continue
			}
			for _, e := range words {
				if e.globalID == m.ID {
					cur = append(cur, addonapi.WakeActiveWord{ID: e.localID, Slot: slotIdx + 1})
					break
				}
			}
		}
		prev, hadPrev := w.lastActive[addonID]
		if !hadPrev && len(cur) == 0 {
			continue
		}
		if slices.Equal(prev, cur) {
			continue
		}
		if len(cur) == 0 {
			delete(w.lastActive, addonID)
		} else {
			w.lastActive[addonID] = slices.Clone(cur)
		}
		emits = append(emits, pendingEmit{addonID: addonID, words: cur})
	}
	w.mu.Unlock()

	if w.h == nil || w.h.srv == nil {
		return
	}
	for _, e := range emits {
		w.h.srv.WakeActive(e.addonID, e.words)
	}
}

func (w *hostWake) scheduleReconnect() {
	if w.dev.reconnect == nil {
		return
	}
	w.mu.Lock()
	now := time.Now()
	floor := wakeReconnectFloor
	if !w.lastReconnect.IsZero() && floor > 0 {
		if end := w.lastReconnect.Add(floor); now.Before(end) {
			// A change inside the floor window schedules one trailing reconnect at the window's
			// end; further changes inside the window do not schedule more.
			if w.reconn != nil {
				w.mu.Unlock()
				return
			}
			wait := max(w.dev.reconnectWait, end.Sub(now))
			w.reconnGen++
			gen := w.reconnGen
			w.reconn = time.AfterFunc(wait, func() { w.fireReconnect(gen) })
			w.mu.Unlock()
			return
		}
	}
	if w.reconn != nil {
		w.reconn.Stop()
	}
	w.reconnGen++
	gen := w.reconnGen
	wait := w.dev.reconnectWait
	w.reconn = time.AfterFunc(wait, func() { w.fireReconnect(gen) })
	w.mu.Unlock()
}

func (w *hostWake) fireReconnect(gen uint64) {
	w.mu.Lock()
	if w.reconnGen != gen {
		w.mu.Unlock()
		return
	}
	w.reconn = nil
	w.lastReconnect = time.Now()
	w.mu.Unlock()
	safe.Go("wake1 reconnect", w.dev.reconnect)
}

// wakeClearSaved removes any saved state.json wake word slots owned by addonID (used only when
// the add-on is removed or updated without wake.detect). Matches by the recorded Addon owner
// rather than by ID prefix so an add-on like "custom" can never clear "custom-wake"'s slot. Writes
// nothing if no slot matches.
func (h *Host) wakeClearSaved(addonID string) {
	w := h.wake
	if w == nil || w.dev.savedSlots == nil || w.dev.clearSlotID == nil {
		return
	}
	saved := w.dev.savedSlots()
	cleared := false
	for slot, sw := range saved {
		if sw.Addon != "" && sw.Addon == addonID {
			if err := w.dev.clearSlotID(slot); err != nil {
				slog.Warn("addonhost: clearing removed add-on wake word failed", "addon", addonID, "slot", slot+1, "err", err)
				continue
			}
			cleared = true
		}
	}
	if cleared {
		if w.dev.reconcile != nil {
			w.dev.reconcile()
		}
		w.scheduleReconnect()
	}
}
