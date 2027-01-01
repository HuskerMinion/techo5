package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// fakeWakeRefractory is the per-slot refractory window enforced by the fake daemon, matching
// detect.Refractory on a real device.
const fakeWakeRefractory = 800 * time.Millisecond

type fakeWakeWord struct {
	id         string
	wakeWordID string
	phrase     string
	languages  []string
	tail       bool
}

// fakeWake implements serve.Wake for techo5-addon-fake so authors can test wake.register,
// wake.unregister, wake.status, wake.active (driven by the keyboard's select/unselect commands),
// and wake.report against live mic.sock frames without a device.
type fakeWake struct {
	d *fake

	mu         sync.Mutex
	words      map[string]fakeWakeWord
	slots      [2]string // local ID in slot 1 (index 0) and slot 2 (index 1)
	refractory [2]time.Time
	// lastWake is the last accepted wake, which one wake.report with stop may follow.
	lastWake    string
	lastWakeEnd uint64
}

func newFakeWake(d *fake) *fakeWake {
	return &fakeWake{d: d, words: map[string]fakeWakeWord{}}
}

func (w *fakeWake) Register(addonID string, req addonapi.WakeRegister) (addonapi.WakeRegisterResult, error) {
	globalID := addonapi.WakeWordID(addonID, req.ID)
	phrase := fmt.Sprintf("%s (%s)", req.Phrase, w.d.name)

	w.mu.Lock()
	_, updating := w.words[req.ID]
	if !updating && len(w.words) >= addonapi.MaxWakeWordsPerAddon {
		w.mu.Unlock()
		return addonapi.WakeRegisterResult{}, addonapi.Errorf(addonapi.CodeBusy,
			"at most %d wake words per add-on", addonapi.MaxWakeWordsPerAddon)
	}
	for id, other := range w.words {
		if id != req.ID && strings.EqualFold(other.phrase, phrase) {
			w.mu.Unlock()
			return addonapi.WakeRegisterResult{}, addonapi.Errorf(addonapi.CodeBadRequest,
				"wake word phrase %q is already registered", phrase)
		}
	}
	w.words[req.ID] = fakeWakeWord{
		id:         req.ID,
		wakeWordID: globalID,
		phrase:     phrase,
		languages:  slices.Clone(req.Languages),
		tail:       req.Tail,
	}
	slot := w.slotOfLocked(req.ID)
	w.mu.Unlock()

	w.d.say("wake registered %s as %s (%q, tail=%v)", req.ID, globalID, phrase, req.Tail)
	return addonapi.WakeRegisterResult{
		ID:         req.ID,
		WakeWordID: globalID,
		Phrase:     phrase,
		Active:     slot > 0,
		Slot:       slot,
	}, nil
}

func (w *fakeWake) Unregister(addonID, localID string) error {
	w.mu.Lock()
	if _, ok := w.words[localID]; !ok {
		w.mu.Unlock()
		return addonapi.Errorf(addonapi.CodeNotFound, "wake word %q is not registered", localID)
	}
	delete(w.words, localID)
	changed := false
	for i := range w.slots {
		if w.slots[i] == localID {
			w.slots[i] = ""
			changed = true
		}
	}
	active := w.activeLocked()
	w.mu.Unlock()

	w.d.say("wake unregistered %s", localID)
	if changed {
		w.d.srv.WakeActive(addonID, active)
	}
	return nil
}

func (w *fakeWake) Status(string) addonapi.WakeStatus {
	w.mu.Lock()
	entries := make([]fakeWakeWord, 0, len(w.words))
	for _, e := range w.words {
		entries = append(entries, e)
	}
	slots := w.slots
	w.mu.Unlock()

	slices.SortFunc(entries, func(a, b fakeWakeWord) int { return cmp.Compare(a.id, b.id) })
	out := addonapi.WakeStatus{Words: make([]addonapi.WakeWordStatus, 0, len(entries))}
	for _, e := range entries {
		slot := 0
		for i, id := range slots {
			if id == e.id {
				slot = i + 1
				break
			}
		}
		out.Words = append(out.Words, addonapi.WakeWordStatus{
			ID:         e.id,
			WakeWordID: e.wakeWordID,
			Phrase:     e.phrase,
			Active:     slot > 0,
			Slot:       slot,
		})
	}
	return out
}

func (w *fakeWake) Report(_ string, r serve.WakeReport) (addonapi.WakeReportResult, error) {
	w.d.mu.Lock()
	muted := w.d.state.Muted
	listening := w.d.voice.State == addonapi.VoiceListening
	w.d.mu.Unlock()

	w.mu.Lock()
	e, ok := w.words[r.LocalID]
	if !ok {
		w.mu.Unlock()
		return addonapi.WakeReportResult{}, addonapi.Errorf(addonapi.CodeNotFound, "wake word %q is not registered", r.LocalID)
	}
	slot := w.slotOfLocked(r.LocalID)
	if slot == 0 {
		w.mu.Unlock()
		return addonapi.WakeReportResult{}, addonapi.Errorf(addonapi.CodeBusy, "wake word is not selected in any slot")
	}
	if muted {
		w.mu.Unlock()
		return addonapi.WakeReportResult{}, addonapi.Errorf(addonapi.CodeBusy, "microphones are muted")
	}
	if r.Stop {
		window := uint64(addonapi.WakeStopWindow / time.Second * addonapi.MicSampleRate)
		if w.lastWake != r.LocalID || r.EndSample <= w.lastWakeEnd || r.EndSample-w.lastWakeEnd > window {
			w.mu.Unlock()
			return addonapi.WakeReportResult{}, addonapi.Errorf(addonapi.CodeBusy, "stop is not within 2 s after an accepted wake of this word")
		}
		w.lastWake = ""
		w.mu.Unlock()
		w.d.say("stop reported %s (%s, slot %d, seq=%d, offset=%d, end_sample=%d)",
			r.LocalID, e.wakeWordID, slot, r.Seq, r.Offset, r.EndSample)
		return addonapi.WakeReportResult{Accepted: true, Slot: slot}, nil
	}
	if listening {
		w.mu.Unlock()
		return addonapi.WakeReportResult{}, addonapi.Errorf(addonapi.CodeBusy, "a voice turn is already listening")
	}
	now := r.ReportedAt
	if now.IsZero() {
		now = time.Now()
	}
	if last := w.refractory[slot-1]; !last.IsZero() && now.Sub(last) < fakeWakeRefractory {
		w.mu.Unlock()
		return addonapi.WakeReportResult{}, addonapi.Errorf(addonapi.CodeBusy, "wake word slot is in refractory period")
	}
	w.refractory[slot-1] = now
	w.lastWake, w.lastWakeEnd = r.LocalID, r.EndSample
	w.mu.Unlock()

	w.d.say("wake reported %s (%s, slot %d, seq=%d, offset=%d, end_sample=%d, score=%.2f, cutoff=%.2f)",
		r.LocalID, e.wakeWordID, slot, r.Seq, r.Offset, r.EndSample, r.Score, r.Cutoff)
	return addonapi.WakeReportResult{Accepted: true, Slot: slot}, nil
}

func (w *fakeWake) Drop(string) {
	w.mu.Lock()
	had := len(w.words)
	clear(w.words)
	w.slots = [2]string{}
	w.mu.Unlock()
	if had > 0 {
		w.d.say("wake words dropped (%d)", had)
	}
}

func (w *fakeWake) slotOfLocked(localID string) int {
	for i, id := range w.slots {
		if id == localID {
			return i + 1
		}
	}
	return 0
}

func (w *fakeWake) activeLocked() []addonapi.WakeActiveWord {
	out := []addonapi.WakeActiveWord{}
	for i, id := range w.slots {
		if id != "" {
			out = append(out, addonapi.WakeActiveWord{ID: id, Slot: i + 1})
		}
	}
	return out
}

// keys handles the keyboard's select and unselect commands.
func (w *fakeWake) keys(verb, rest string) {
	switch verb {
	case "select":
		fields := strings.Fields(rest)
		if len(fields) < 1 || len(fields) > 2 {
			w.d.say("select takes ID [1|2]")
			return
		}
		id := fields[0]
		slot := 1
		if len(fields) == 2 {
			switch fields[1] {
			case "1":
				slot = 1
			case "2":
				slot = 2
			default:
				w.d.say("wake word slot must be 1 or 2")
				return
			}
		}
		w.mu.Lock()
		if _, ok := w.words[id]; !ok {
			w.mu.Unlock()
			w.d.say("wake word %q is not registered", id)
			return
		}
		for i := range w.slots {
			if w.slots[i] == id {
				w.slots[i] = ""
			}
		}
		w.slots[slot-1] = id
		active := w.activeLocked()
		w.mu.Unlock()
		w.d.srv.WakeActive(w.d.id, active)
		w.d.say("wake slot %d selected: %s", slot, id)

	case "unselect":
		arg := strings.TrimSpace(rest)
		w.mu.Lock()
		switch arg {
		case "":
			w.slots = [2]string{}
		case "1":
			w.slots[0] = ""
		case "2":
			w.slots[1] = ""
		default:
			found := false
			for i := range w.slots {
				if w.slots[i] == arg {
					w.slots[i] = ""
					found = true
				}
			}
			if !found {
				w.mu.Unlock()
				w.d.say("wake word %q is not selected", arg)
				return
			}
		}
		active := w.activeLocked()
		w.mu.Unlock()
		w.d.srv.WakeActive(w.d.id, active)
		w.d.say("wake unselected (%d active)", len(active))
	}
}
