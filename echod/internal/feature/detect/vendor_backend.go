package detect

import (
	"log/slog"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// vendorRunner is what the backend needs of a running vendor engine (vendorwake.Runner).
type vendorRunner interface {
	Feed(frame []int16)
	Heard() bool
	Failed() (string, bool)
	Stop()
	StopWithin(d time.Duration) bool
}

// startVendor starts the unit's own Amazon engine for a word; a test replaces it.
var startVendor = func(wake.Model) vendorRunner {
	return vendorwake.Start(vendorwake.StoreDir, vendorwake.Locale)
}

// vendorBackend runs the words of the unit's own Amazon engine (KindVendor). The engine says only
// whether it accepted the word, so the score is 1 on the frame that brings its acceptance and 0
// otherwise: it crosses any cutoff once, and the engine's hold, refractory, arbitration, stop word and
// clips work on it as on any other word. It never near-misses.
type vendorBackend struct {
	runners map[string]vendorRunner
	scores  map[string]float64
	gone    []string
}

func newVendorBackend() *vendorBackend {
	return &vendorBackend{runners: map[string]vendorRunner{}, scores: map[string]float64{}}
}

func (b *vendorBackend) load(m wake.Model) error {
	if _, ok := b.runners[m.ID]; ok {
		return nil
	}
	b.runners[m.ID] = startVendor(m)
	return nil
}

// unload stops an engine off the audio path. A word chosen again while the last one still tidies up
// finds the copy busy, which the new Runner waits out (vendorwake's busy retry).
func (b *vendorBackend) unload(id string) {
	if r, ok := b.runners[id]; ok {
		delete(b.runners, id)
		delete(b.scores, id)
		go r.Stop()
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
		if r.Heard() {
			b.scores[id] = 1
		} else {
			b.scores[id] = 0
		}
	}
	return b.scores, true
}

func (b *vendorBackend) failed() []string {
	out := b.gone
	b.gone = nil
	return out
}

// close stops every engine and waits a moment for them, so helpers do not outlive the daemon's stop:
// the sandbox's parent-death signal ends any that are still going when it exits.
func (b *vendorBackend) close() {
	var wg sync.WaitGroup
	for id, r := range b.runners {
		delete(b.runners, id)
		delete(b.scores, id)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !r.StopWithin(closeWait) {
				slog.Warn("vendor wake engine still stopping at close", "id", id)
			}
		}()
	}
	wg.Wait()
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
