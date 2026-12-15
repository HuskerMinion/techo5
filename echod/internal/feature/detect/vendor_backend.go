package detect

import (
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// vendorWord is the wake word Model for the unit's own Amazon engine.
func vendorWord() wake.Model {
	return wake.Model{ID: vendorwake.WordID, Phrase: vendorwake.WordPhrase, Languages: []string{"en"}, Kind: wake.KindVendor}
}

// vendorRunner is what the backend needs of a running vendor engine (vendorwake.Runner).
type vendorRunner interface {
	Feed(frame []int16)
	Ready() bool
	ActiveLocale() string
	Heard() bool
	HeardStop() bool
	Failed() (string, bool)
	Stop()
	StopWithin(d time.Duration) bool
	Done() <-chan struct{}
}

// vendorStoreDir is vendorwake.StoreDir, a variable for tests.
var vendorStoreDir = vendorwake.StoreDir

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
	return vendorwake.PreferredLocale(vendorStoreDir, lang, c.Home.Place.Country)
}

// startVendor starts the unit's own Amazon engine for a word and locale; a test replaces it.
var startVendor = func(_ wake.Model, locale string, after <-chan struct{}) vendorRunner {
	return vendorwake.Start(vendorStoreDir, locale, after)
}

// vendorBackend runs the words of the unit's own Amazon engine (KindVendor). The engine says only
// whether it accepted the word, so the score is 1 on the frame that brings its acceptance and 0
// otherwise: it crosses any cutoff once, and the engine's hold, refractory, arbitration, stop word and
// clips work on it as on any other word. It never near-misses.
type vendorBackend struct {
	locale    string
	effective string
	models    map[string]wake.Model
	runners   map[string]vendorRunner
	scores    map[string]float64
	gone      []string
	stops     []string
}

func newVendorBackend() *vendorBackend {
	loc := vendorLocale()
	eff, _ := vendorwake.ResolveKnown(vendorStoreDir, loc)
	return &vendorBackend{
		locale:    loc,
		effective: eff,
		models:    map[string]wake.Model{},
		runners:   map[string]vendorRunner{},
		scores:    map[string]float64{},
	}
}

// vendorStops is each let-go word's last engine until it has ended, so the word chosen again waits for
// it: kept outside the backend, so a backend built while an old one still closes (a word chosen right
// after a mute) waits too, and two helpers never share the sandbox's uid and memory cgroup.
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

func (b *vendorBackend) load(m wake.Model) error {
	if _, ok := b.runners[m.ID]; ok {
		return nil
	}
	if eff, ok := vendorwake.ResolveKnown(vendorStoreDir, b.locale); ok {
		b.effective = eff
	} else {
		b.effective = ""
	}
	b.models[m.ID] = m
	b.runners[m.ID] = startVendor(m, b.locale, takeVendorStop(m.ID))
	return nil
}

// unload stops an engine off the audio path. A word chosen again while the last one still tidies up
// finds the copy busy, which the new Runner waits out (vendorwake's busy retry).
func (b *vendorBackend) unload(id string) {
	delete(b.models, id)
	if r, ok := b.runners[id]; ok {
		delete(b.runners, id)
		delete(b.scores, id)
		putVendorStop(id, r.Done())
		go r.Stop()
	}
}

// setLocale restarts running vendor engines under locale (re-adopting that locale if needed) when
// the effective keyword model set changes. Switching between requested locales that are already
// known to resolve to the same active model set (for example, de-DE -> fr-FR on an en-US-only unit)
// updates the remembered locale without restarting the helper. Each replacement Runner waits on the
// previous Runner's Done via vendorStops so two helpers never share the sandbox uid or memory cgroup.
func (b *vendorBackend) setLocale(locale string) bool {
	locale = strings.TrimSpace(locale)
	if locale == "" {
		locale = vendorwake.Locale
	}
	nextEff, nextKnown := vendorwake.ResolveKnown(vendorStoreDir, locale)
	if locale == b.locale {
		if nextKnown {
			b.effective = nextEff
		}
		return false
	}
	if len(b.runners) == 0 {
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
	for id, r := range b.runners {
		delete(b.scores, id)
		putVendorStop(id, r.Done())
		go r.Stop()
		b.runners[id] = startVendor(b.models[id], locale, takeVendorStop(id))
	}
	return true
}

// runningEffectiveLocale reports whether every loaded runner is already known to be running eff, so
// switching to another requested locale that also resolves to eff does not restart the engine.
func (b *vendorBackend) runningEffectiveLocale(eff string) bool {
	if eff == "" || len(b.runners) == 0 {
		return false
	}
	for _, r := range b.runners {
		if active := r.ActiveLocale(); active != "" {
			if active != eff {
				return false
			}
			continue
		}
		if b.effective != eff {
			return false
		}
	}
	return true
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
	for id, r := range b.runners {
		if why, failed := r.Failed(); failed {
			slog.Error("vendor wake word unloaded", "id", id, "reason", why)
			vendorWhy.Store(id, why)
			b.unload(id)
			b.gone = append(b.gone, id)
			continue
		}
		r.Feed(frame)
		if !r.Ready() {
			// Not scored until its helper is up: the slot is not "ready" while Amazon's engine is still
			// being copied or started.
			delete(b.scores, id)
			continue
		}
		if r.Heard() {
			b.scores[id] = 1
		} else {
			b.scores[id] = 0
			// Wait for a frame after Heard before taking a follow-up STOP so the wake's
			// OnDetect is dispatched first if both arrive in the same tick.
			if r.HeardStop() {
				b.stops = append(b.stops, id)
			}
		}
	}
	return b.scores, true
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

// close stops every engine and waits a moment for them, so helpers do not outlive the daemon's stop:
// the sandbox's parent-death signal ends any that are still going when it exits.
func (b *vendorBackend) close() {
	b.stops = nil
	var wg sync.WaitGroup
	for id, r := range b.runners {
		delete(b.models, id)
		delete(b.runners, id)
		delete(b.scores, id)
		putVendorStop(id, r.Done()) // a backend built before this one has ended waits for it
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !r.StopWithin(closeWait) {
				slog.Warn("vendor wake engine still stopping at close", "id", id)
			}
		}()
	}
	wg.Wait()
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
