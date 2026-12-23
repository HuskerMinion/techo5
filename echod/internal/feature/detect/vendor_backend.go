package detect

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// vendorWord is the wake word Model for Alexa on the unit's own Amazon engine.
func vendorWord() wake.Model { return vendorWordFor("ALEXA") }

// vendorWordFor is the wake word Model for one word of the unit's own Amazon engine (its Fire OS folder
// name, such as COMPUTER).
func vendorWordFor(word string) wake.Model {
	return wake.Model{ID: vendorwake.WordIDFor(word), Phrase: vendorwake.PhraseFor(word), Languages: []string{"en"}, Kind: wake.KindVendor}
}

// vendorWords is the wake word Models the unit's own Amazon engine offers for the device's language:
// every word its copy holds, and Alexa without one (vendorwake.OfferedWords).
func vendorWords() []wake.Model {
	var out []wake.Model
	locale := vendorLocale()
	for _, w := range vendorwake.OfferedWords(vendorwake.StoreDir, locale) {
		m := vendorWordFor(w)
		m.Phrase, m.NotSetUp = vendorwake.OfferedPhrase(vendorwake.StoreDir, locale, w)
		out = append(out, m)
	}
	return out
}

// vendorRunner is what the backend needs of a running vendor engine (vendorwake.Runner).
type vendorRunner interface {
	Feed(frame []int16)
	Ready() bool
	ActiveLocale() string
	Heard(word string) bool
	HeardStop(word string) bool
	WordFailed(word string) (string, bool)
	Failed() (string, bool)
	Stop()
	StopWithin(d time.Duration) bool
	Done() <-chan struct{}
}

// vendorLocale is the Pryon keyword model locale for the device's configured language and region:
// Screen.Language when set, falling back to Brain.Language (the direct pipeline's language, which
// is also editable on Dot setup pages), and en-US when neither is set. Home.Place.Country prefers
// the device's own region when the configured language has no explicit region subtag, and the
// adopted manifest's available_locales list narrows the choice to a model actually on this unit.
func vendorLocale() string {
	return vendorLocaleFrom(config.Get())
}

func vendorLocaleFrom(c config.Config) string {
	lang := strings.TrimSpace(c.Screen.Language)
	if lang == "" {
		lang = c.Brain.Language
	}
	return vendorwake.PreferredLocale(vendorwake.StoreDir, lang, c.Home.Place.Country)
}

// startVendor starts the unit's own Amazon engine for words (folder names) and a locale; a test
// replaces it.
var startVendor = func(words []string, locale string, after <-chan struct{}) vendorRunner {
	return vendorwake.Start(vendorwake.StoreDir, locale, words, after)
}

// vendorBackend runs the words of the unit's own Amazon engine (KindVendor), all in one engine: one
// helper with a model set per word, so two Amazon words cost one engine (owner, 2026-12-18). The engine
// says only whether it accepted a word, so the score is 1 on the frame that brings its acceptance and 0
// otherwise: it crosses any cutoff once, and the engine's hold, refractory, arbitration, stop word and
// clips work on it as on any other word. It never near-misses.
type vendorBackend struct {
	locale    string
	effective string
	models    map[string]wake.Model // the words loaded, by id
	words     map[string]string     // each loaded id's folder name
	runner    vendorRunner          // nil while no word is loaded
	scores    map[string]float64
	gone      []string
	stops     []string
}

func newVendorBackend() *vendorBackend {
	loc := vendorLocale()
	eff, _ := vendorwake.ResolveKnown(vendorwake.StoreDir, loc)
	return &vendorBackend{
		locale:    loc,
		effective: eff,
		models:    map[string]wake.Model{},
		words:     map[string]string{},
		scores:    map[string]float64{},
	}
}

// vendorEngineKey is the one key in vendorStops: one engine runs every word.
const vendorEngineKey = "engine"

// vendorStops is the last engine let go of until it has ended, so the next waits for it: kept outside
// the backend, so a backend built while an old one still closes (a word chosen right after a mute) waits
// too, and two helpers never share the sandbox's uid and memory cgroup.
var vendorStops = struct {
	mu sync.Mutex
	m  map[string]<-chan struct{}
}{m: map[string]<-chan struct{}{}}

func putVendorStop(id string, done <-chan struct{}) {
	vendorStops.mu.Lock()
	vendorStops.m[id] = done
	vendorStops.mu.Unlock()
}

func takeVendorStop(id string) <-chan struct{} {
	vendorStops.mu.Lock()
	defer vendorStops.mu.Unlock()
	after := vendorStops.m[id]
	delete(vendorStops.m, id)
	return after
}

// wordList is the loaded words' folder names, sorted (so the helper's sets keep one order).
func (b *vendorBackend) wordList() []string {
	out := make([]string, 0, len(b.words))
	for _, w := range b.words {
		out = append(out, w)
	}
	slices.Sort(out)
	return out
}

// restart lets the running engine go, off the audio path, and starts one for the loaded words once it
// has ended; with no word loaded none is started.
func (b *vendorBackend) restart() {
	if b.runner != nil {
		putVendorStop(vendorEngineKey, b.runner.Done())
		go b.runner.Stop()
		b.runner = nil
	}
	clear(b.scores)
	if len(b.words) == 0 {
		return
	}
	b.runner = startVendor(b.wordList(), b.locale, takeVendorStop(vendorEngineKey))
}

func (b *vendorBackend) load(m wake.Model) error {
	if _, ok := b.models[m.ID]; ok {
		return nil
	}
	word, ok := vendorwake.WordOf(m.ID)
	if !ok {
		return fmt.Errorf("%q is not a word of Amazon's engine", m.ID)
	}
	if eff, ok := vendorwake.ResolveKnown(vendorwake.StoreDir, b.locale); ok {
		b.effective = eff
	} else {
		b.effective = ""
	}
	b.models[m.ID] = m
	b.words[m.ID] = word
	b.restart()
	return nil
}

// unload lets a word go; the engine starts again for the words left. A word chosen again while the last
// engine still tidies up finds the copy busy, which the new Runner waits out (vendorwake's busy retry).
func (b *vendorBackend) unload(id string) {
	if _, ok := b.models[id]; !ok {
		return
	}
	delete(b.models, id)
	delete(b.words, id)
	b.restart()
}

// setLocale restarts the engine under locale (re-adopting that locale if needed) when the effective
// keyword model set changes. Switching between requested locales that are already known to resolve to
// the same active model set (for example, de-DE -> fr-FR on an en-US-only unit) updates the remembered
// locale without restarting the helper. The replacement Runner waits on the previous Runner's Done via
// vendorStops so two helpers never share the sandbox uid or memory cgroup.
func (b *vendorBackend) setLocale(locale string) bool {
	locale = strings.TrimSpace(locale)
	if locale == "" {
		locale = vendorwake.Locale
	}
	nextEff, nextKnown := vendorwake.ResolveKnown(vendorwake.StoreDir, locale)
	if locale == b.locale {
		if nextKnown {
			b.effective = nextEff
		}
		return false
	}
	if b.runner == nil {
		b.locale = locale
		if nextKnown {
			b.effective = nextEff
		} else {
			b.effective = ""
		}
		return false
	}
	if nextKnown && b.runningEffectiveLocale(nextEff) {
		b.locale = locale
		b.effective = nextEff
		return false
	}
	b.locale = locale
	if nextKnown {
		b.effective = nextEff
	} else {
		b.effective = ""
	}
	b.restart()
	return true
}

// runningEffectiveLocale reports whether the running engine is already known to be running eff, so
// switching to another requested locale that also resolves to eff does not restart the engine.
func (b *vendorBackend) runningEffectiveLocale(eff string) bool {
	if eff == "" || b.runner == nil {
		return false
	}
	if active := b.runner.ActiveLocale(); active != "" {
		return active == eff
	}
	return b.effective == eff
}

// SetVendorLocale switches any loaded Amazon wake-word engine to locale (re-adopting when needed).
// Slots running a vendor word wait to score again until the replacement helper reports READY.
func (e *Engine) SetVendorLocale(locale string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.backends[wake.KindVendor].(*vendorBackend)
	if !ok {
		return
	}
	if !b.setLocale(locale) {
		return
	}
	slog.Info("vendor wake locale changed; restarting engine", "locale", b.locale)
	for i := range e.slots {
		if e.slots[i].loaded && e.slots[i].model.Kind == wake.KindVendor {
			e.slots[i] = slot{model: e.slots[i].model, loaded: true}
		}
	}
}

func (b *vendorBackend) feed(frame []int16) (map[string]float64, bool) {
	r := b.runner
	if r == nil {
		return b.scores, true
	}
	if why, failed := r.Failed(); failed {
		for id := range b.models {
			slog.Error("vendor wake word unloaded", "id", id, "reason", why)
			vendorWhy.Store(id, why)
			b.gone = append(b.gone, id)
		}
		clear(b.models)
		clear(b.words)
		b.restart()
		return b.scores, true
	}
	// A word the unit has no copy of is let go of alone; the engine starts again for the rest.
	var lost bool
	for id, w := range b.words {
		if why, failed := r.WordFailed(w); failed {
			slog.Error("vendor wake word unloaded", "id", id, "reason", why)
			vendorWhy.Store(id, why)
			delete(b.models, id)
			delete(b.words, id)
			b.gone = append(b.gone, id)
			lost = true
		}
	}
	if lost {
		b.restart()
		return b.scores, true
	}
	r.Feed(frame)
	if !r.Ready() {
		// Not scored until its helper is up: the slot is not "ready" while Amazon's engine is still
		// being copied or started.
		clear(b.scores)
		return b.scores, true
	}
	for id, w := range b.words {
		if r.Heard(w) {
			b.scores[id] = 1
			continue
		}
		b.scores[id] = 0
		// Wait for a frame after Heard before taking a follow-up STOP so the wake's
		// OnDetect is dispatched first if both arrive in the same tick.
		if r.HeardStop(w) {
			b.stops = append(b.stops, id)
		}
	}
	return b.scores, true
}

// endedAt is when the word last heard for id ended, or the zero time when the engine did not say.
func (b *vendorBackend) endedAt(id string) time.Time {
	if r, ok := b.runner.(interface{ EndedAt(word string) time.Time }); ok {
		return r.EndedAt(b.words[id])
	}
	return time.Time{}
}

func (b *vendorBackend) stopped() []string {
	out := b.stops
	b.stops = nil
	return out
}

func (b *vendorBackend) failed() []string {
	out := b.gone
	b.gone = nil
	return out
}

// close stops the engine and waits a moment for it, so the helper does not outlive the daemon's stop:
// the sandbox's parent-death signal ends it if it is still going when it exits.
func (b *vendorBackend) close() {
	b.stops = nil
	clear(b.models)
	clear(b.words)
	clear(b.scores)
	if r := b.runner; r != nil {
		b.runner = nil
		putVendorStop(vendorEngineKey, r.Done()) // a backend built before this one has ended waits for it
		if !r.StopWithin(closeWait) {
			slog.Warn("vendor wake engine still stopping at close")
		}
	}
	// Engines let go of earlier (a word changed, or given up on) may still be tidying up: a copy from Fire
	// OS ends by unmounting it, so the daemon waits for them too, within the same bound.
	vendorStops.mu.Lock()
	waiting := maps.Clone(vendorStops.m)
	vendorStops.mu.Unlock()
	deadline := time.NewTimer(closeWait)
	defer deadline.Stop()
	for id, done := range waiting {
		select {
		case <-done:
		case <-deadline.C:
			slog.Warn("vendor wake engine still stopping at close", "id", id)
			return
		}
	}
}

// closeWait bounds close's wait for the engines.
const closeWait = 5 * time.Second

// vendorWhy is why each vendor word was last given up on, for the problem shown to the owner
// (dropped.go): the engine's own reason, not a model failing on live audio.
var vendorWhy sync.Map

// vendorDropReason takes the reason a vendor word was given up on, if it was.
func vendorDropReason(id string) (string, bool) {
	v, ok := vendorWhy.LoadAndDelete(id)
	if !ok {
		return "", false
	}
	return v.(string), true
}
