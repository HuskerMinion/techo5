package wake

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

// Library is the models a device has and the ones Home Assistant is offering it.
//
// Everything offered can be advertised without being downloaded: the published collections run to
// hundreds of words, and a device does not need the ones nobody chose. A model arrives when it is
// selected, which is the one moment somebody is waiting for it.
//
// The two halves are kept apart because they change for different reasons. Ours changes when a
// selection downloads something or a purge deletes it. Theirs changes only when Home Assistant says
// so, and has to be remembered: the offer carries the URL and the selection that acts on it carries
// only the id, so they arrive in separate messages and this is where they meet.
type Library struct {
	dir string

	// Changed fires after the list of models is read again (Reload): a word added, removed or fetched.
	// Listeners must not block.
	Changed hook.Hook[struct{}]

	// ours is cached because reading it parses every model to work out which engine runs it.
	muOurs sync.Mutex
	ours   []Model

	muOffers sync.Mutex
	offers   map[string]esphome.ExternalWakeWord

	// muAddons guards live wake words registered in memory by running wake1 add-ons. They are never
	// written to disk and are kept separate from ours so stop/hangup/command selectors, cache purge,
	// and the uploaded-model card only see disk models.
	muAddons sync.Mutex
	addons   []Model

	// muVendor guards the wake words the unit's own Amazon engine offers (SetVendorWords): in memory
	// only, like the add-ons', and offered for the assistant slots only.
	muVendor sync.Mutex
	vendor   []Model

	// muOwn keeps two models sent from the setup page at once from both counting the same room, and a
	// removal from deleting a model a selection is about to load (own.go).
	muOwn sync.Mutex
	// selecting is the ids the latest selection asked for (Ensure), then the ones it loaded (Loaded).
	// Guarded by muOwn.
	selecting []string

	// version counts the times the list of models was found changed (Reload, and a Reread that found
	// something), so a caller can tell whether what it looked at before is still what is here.
	version atomic.Uint64

	// swap is how detection swaps a model a slot runs for one sent from the setup page (SetSwap).
	swap atomic.Pointer[Swapper]

	// failed is the hash each id last failed to download as, under muOffers. A model that cannot be
	// fetched is not tried again on every connect, only once Home Assistant offers a different one.
	failed map[string]string
}

// adoptTimeout bounds a download, since it happens while Home Assistant waits for a selection to be
// confirmed.
const adoptTimeout = 20 * time.Second

// There is one set of models on one disk, so there is one library. Everything that asks what the device
// can hear — the answer to Home Assistant, detection, the cache diagnostics — has to agree, and passing
// an instance between them is how they end up not agreeing.
var (
	once sync.Once
	lib  *Library
)

// Lib is the device's library, built on first use.
func Lib() *Library {
	once.Do(func() { lib = NewLibrary(layout.ModelDir) })
	return lib
}

// NewLibrary is for a library somewhere other than the device's own directory, which in practice means
// a test.
func NewLibrary(dir string) *Library {
	l := &Library{dir: dir, offers: map[string]esphome.ExternalWakeWord{}, failed: map[string]string{}}
	sweepUploads(dir)
	l.Reload()
	return l
}

// Dir is where models are kept.
func (l *Library) Dir() string { return l.dir }

// Ours is what the device has, leaving out a retired image word unless this device already has it
// chosen: a device using one keeps it until somebody picks another, and no other device is offered it.
func (l *Library) Ours() []Model {
	l.muOurs.Lock()
	ours := l.ours
	l.muOurs.Unlock()

	var wakeCfg config.Wake
	var haveCfg bool
	out := make([]Model, 0, len(ours))
	for _, m := range ours {
		if m.Retired {
			if !haveCfg {
				wakeCfg, haveCfg = config.Get().Wake, true
			}
			if !wakeCfg.Uses(m.ID) {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

// Reload re-reads the directory, and is called wherever what is on disk changes.
func (l *Library) Reload() {
	models, err := Installed(l.dir)
	if err != nil {
		slog.Error("listing wake words failed", "dir", l.dir, "err", err)
		return
	}

	l.muOurs.Lock()
	l.ours = models
	l.muOurs.Unlock()
	l.version.Add(1)
	l.Changed.Emit(struct{}{})
}

// Version changes whenever the list of models does. A model fetched again under the same id counts:
// the file is new even though the list reads the same.
func (l *Library) Version() uint64 { return l.version.Load() }

// Reread is Reload for a look that usually finds nothing new: it tells listeners only when the models
// on disk are not the ones it had (#657). Home Assistant's question about what the device can hear is
// answered from it, so a list read at a bad moment - empty while the disk was not ready, after an update
// - is not what the device goes on saying until it is restarted.
func (l *Library) Reread() {
	models, err := Installed(l.dir)
	if err != nil {
		slog.Error("listing wake words failed", "dir", l.dir, "err", err)
		return
	}

	l.muOurs.Lock()
	same := slices.EqualFunc(models, l.ours, func(a, b Model) bool { return a.ID == b.ID && a.Phrase == b.Phrase })
	l.ours = models
	l.muOurs.Unlock()
	if !same {
		l.version.Add(1)
		slog.Info("wake words on disk changed since they were last read", "ours", len(models))
		l.Changed.Emit(struct{}{})
	}
}

// SetAddonWords replaces the live list of add-on wake words held in memory. The list is stored in
// global id order; when it changes, Version advances and Changed fires.
func (l *Library) SetAddonWords(words []Model) {
	next := make([]Model, 0, len(words))
	for _, w := range words {
		w.Kind = KindAddon
		w.Languages = slices.Clone(w.Languages)
		next = append(next, w)
	}
	slices.SortFunc(next, func(a, b Model) int { return strings.Compare(a.ID, b.ID) })

	l.muAddons.Lock()
	same := slices.EqualFunc(next, l.addons, func(a, b Model) bool {
		return a.ID == b.ID && a.Phrase == b.Phrase && a.Addon == b.Addon && a.Tail == b.Tail &&
			slices.Equal(a.Languages, b.Languages)
	})
	l.addons = next
	l.muAddons.Unlock()

	if !same {
		l.version.Add(1)
		l.Changed.Emit(struct{}{})
	}
}

// AddonModels returns a copy of the wake words currently registered by running add-ons.
func (l *Library) AddonModels() []Model {
	l.muAddons.Lock()
	defer l.muAddons.Unlock()
	if len(l.addons) == 0 {
		return nil
	}
	out := make([]Model, len(l.addons))
	for i, w := range l.addons {
		w.Languages = slices.Clone(w.Languages)
		out[i] = w
	}
	return out
}

// SetVendorWords replaces the wake words the unit's own Amazon engine offers (vendorwake). Each is
// KindVendor; when the list changes, Version advances and Changed fires.
func (l *Library) SetVendorWords(words []Model) {
	next := make([]Model, 0, len(words))
	for _, w := range words {
		w.Kind = KindVendor
		w.Languages = slices.Clone(w.Languages)
		next = append(next, w)
	}
	slices.SortFunc(next, func(a, b Model) int { return strings.Compare(a.ID, b.ID) })

	l.muVendor.Lock()
	same := slices.EqualFunc(next, l.vendor, func(a, b Model) bool {
		return a.ID == b.ID && a.Phrase == b.Phrase && slices.Equal(a.Languages, b.Languages)
	})
	l.vendor = next
	l.muVendor.Unlock()

	if !same {
		l.version.Add(1)
		l.Changed.Emit(struct{}{})
	}
}

// VendorModels returns a copy of the wake words the unit's own Amazon engine offers.
func (l *Library) VendorModels() []Model {
	l.muVendor.Lock()
	defer l.muVendor.Unlock()
	if len(l.vendor) == 0 {
		return nil
	}
	out := make([]Model, len(l.vendor))
	for i, w := range l.vendor {
		w.Languages = slices.Clone(w.Languages)
		out[i] = w
	}
	return out
}

// AssistantModels returns every wake word available for the assistant slots (Wake word 1 and 2):
// disk models from Ours, then the unit's own Amazon engine's words, then live add-on wake words, each
// only where its id does not collide with one before it.
func (l *Library) AssistantModels() []Model {
	ours := l.Ours()
	vendor := l.VendorModels()
	addons := l.AddonModels()
	if len(addons) == 0 && len(vendor) == 0 {
		return ours
	}
	seen := make(map[string]bool, len(ours))
	for _, m := range ours {
		seen[m.ID] = true
	}
	out := make([]Model, 0, len(ours)+len(vendor)+len(addons))
	out = append(out, ours...)
	for _, m := range vendor {
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	for _, m := range addons {
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	return out
}

// Offered records what Home Assistant is hosting, replacing what it offered before. Offers using
// the addon_ prefix are ignored so custom_wake_words can never collide with add-on wake words.
func (l *Library) Offered(offers []esphome.ExternalWakeWord) {
	next := make(map[string]esphome.ExternalWakeWord, len(offers))
	for _, o := range offers {
		if reservedID(o.ID) {
			continue
		}
		next[o.ID] = o
	}

	l.muOffers.Lock()
	defer l.muOffers.Unlock()
	l.offers = next
}

// Advertise is everything the device can offer: what it has, live add-on wake words, plus what Home
// Assistant is hosting. It also reports how many offers were left out.
//
// A phrase appears once. Home Assistant keys its wake word selects by phrase rather than by id, so two
// entries saying "Glados" collapse to whichever came last, and if the survivor is not the one that is
// active the select shows nothing. Ours are laid down first, then the unit's own Amazon engine's words,
// then add-on words (neither ever shadows a disk word), and then offers from Home Assistant.
//
// Being left out only affects what Home Assistant displays. Every offer keeps its URL in the map above,
// because Home Assistant selects by id and can ask for one it was never shown.
func (l *Library) Advertise() ([]esphome.WakeWord, int) {
	ours := l.Ours()
	vendor := l.VendorModels()
	addons := l.AddonModels()

	words := make([]esphome.WakeWord, 0, len(ours)+len(vendor)+len(addons))
	taken := make(map[string]bool, len(ours)+len(vendor)+len(addons))
	seenID := make(map[string]bool, len(ours)+len(vendor)+len(addons))
	for _, m := range ours {
		words = append(words, esphome.WakeWord{ID: m.ID, Phrase: m.Phrase, TrainedLanguages: m.Languages})
		taken[m.Phrase] = true
		seenID[m.ID] = true
	}
	for _, m := range append(vendor, addons...) {
		if seenID[m.ID] || taken[m.Phrase] {
			continue
		}
		seenID[m.ID] = true
		taken[m.Phrase] = true
		words = append(words, esphome.WakeWord{ID: m.ID, Phrase: m.Phrase, TrainedLanguages: m.Languages})
	}

	var shadowed int
	for _, o := range l.sorted() {
		if reservedID(o.ID) {
			continue
		}
		if taken[o.Phrase] {
			shadowed++
			continue
		}
		taken[o.Phrase] = true
		words = append(words, esphome.WakeWord{ID: o.ID, Phrase: o.Phrase, TrainedLanguages: o.TrainedLanguages})
	}
	return words, shadowed
}

// sorted is what Home Assistant offered, in id order, so which of two entries sharing a phrase gets
// advertised does not change from one request to the next.
func (l *Library) sorted() []esphome.ExternalWakeWord {
	l.muOffers.Lock()
	defer l.muOffers.Unlock()

	out := make([]esphome.ExternalWakeWord, 0, len(l.offers))
	for _, o := range l.offers {
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b esphome.ExternalWakeWord) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Purge deletes the models no slot is listening for and reports how many went and what that freed.
func (l *Library) Purge(inUse []string) (int, int64) {
	gone, freed := Purge(l.dir, inUse)
	if gone > 0 {
		l.Reload()
	}
	return gone, freed
}

// Ensure downloads any of these that are offered and not already here, and reports everything the
// device has afterwards (including live add-on wake words), which is what a selection is resolved against.
func (l *Library) Ensure(ids []string) []Model {
	l.asking(ids)

	var fetched bool
	for _, id := range ids {
		if id == "" || reservedID(id) {
			continue
		}
		o := l.offer(id)
		// One adopted before Adopt marked what it fetched is adopted again, which marks it. One the image
		// carries (or a retired one this device still uses) is never marked, so a copy of it in
		// custom_wake_words has nothing to adopt (image.go).
		if o.URL == "" || (Have(l.dir, o) && (l.adopted(id) || activeFromImage(id, o.Hash))) || l.uploaded(id) {
			continue
		}
		l.fetch(o)
		fetched = true
	}

	if fetched {
		l.Reload()
	}
	return l.AssistantModels()
}

// OnDisk is Ensure without the downloads: what the device has now (including live add-on wake
// words), for a load that cannot wait for one. Home Assistant waits on the answer that restoring the
// saved selection comes before, and gives up after five seconds, while a download is allowed twenty.
// A word offered with a new model loads as it is on disk, and Stale finds it for a refresh to fetch
// afterwards.
func (l *Library) OnDisk(ids []string) []Model {
	l.asking(ids)
	return l.AssistantModels()
}

// asking says what a selection asks for, before anything is resolved: a removal from the setup page
// after this sees the selection, and one before it has already gone from what the selection finds.
func (l *Library) asking(ids []string) {
	l.muOwn.Lock()
	l.selecting = slices.Clone(ids)
	l.muOwn.Unlock()
}

// Stale is the ids a slot is running from an old download: Home Assistant now offers a different model
// under the same id. A selection is the only thing that downloads, and Home Assistant sends none when
// its files change, so without this a new model sat unused until somebody chose another word and back.
func (l *Library) Stale() []string {
	l.muOwn.Lock()
	running := slices.Clone(l.selecting)
	l.muOwn.Unlock()

	var stale []string
	for _, id := range running {
		o := l.offer(id)
		if id == "" || o.URL == "" {
			continue
		}
		// One that is not here yet is the selection's to fetch, one sent from the setup page stays, and
		// one that already failed as this hash waits for a new one.
		// One adopted before Adopt marked what it fetched counts too: adopting it again marks it, and
		// loading it again puts it on the exact front end. Not one the image carries, which stays where it
		// is however many times Home Assistant offers the same file.
		if m, ok := Find(l.Ours(), id); !ok || m.Uploaded || (Have(l.dir, o) && (m.FromHomeAssistant || activeFromImage(id, o.Hash))) || l.failedAs(id) == o.Hash {
			continue
		}
		stale = append(stale, id)
	}
	return stale
}

// Refetch downloads these again and reports the ones that now match what is offered. A download that
// fails leaves the old model where it was.
func (l *Library) Refetch(ids []string) []string {
	var fresh []string
	for _, id := range ids {
		o := l.offer(id)
		if o.URL == "" {
			continue
		}
		l.fetch(o)
		if Have(l.dir, o) {
			fresh = append(fresh, id)
		}
	}
	if len(fresh) > 0 {
		l.Reload()
	}
	return fresh
}

func (l *Library) failedAs(id string) string {
	l.muOffers.Lock()
	defer l.muOffers.Unlock()
	return l.failed[id]
}

// Loaded is the selection over: ids is what the engine took of what Ensure was asked for. A model it
// refused is in no slot, so it is free to be removed or replaced from the setup page again; it used to
// count as in use until the next selection.
func (l *Library) Loaded(ids []string) {
	l.muOwn.Lock()
	l.selecting = slices.Clone(ids)
	l.muOwn.Unlock()
}

// uploaded is whether the model with this id was sent from the setup page. Home Assistant offering one
// under the same id does not get to replace it: the owner sent it, and there is no getting it back.
func (l *Library) uploaded(id string) bool {
	m, ok := Find(l.Ours(), id)
	return ok && m.Uploaded
}

// adopted is whether the model with this id is marked as Home Assistant's (Adopt).
func (l *Library) adopted(id string) bool {
	m, ok := Find(l.Ours(), id)
	return ok && m.FromHomeAssistant
}

func (l *Library) offer(id string) esphome.ExternalWakeWord {
	l.muOffers.Lock()
	defer l.muOffers.Unlock()
	return l.offers[id]
}

func (l *Library) fetch(o esphome.ExternalWakeWord) {
	ctx, cancel := context.WithTimeout(context.Background(), adoptTimeout)
	defer cancel()

	m, err := Adopt(ctx, l.dir, o)
	l.muOffers.Lock()
	if err != nil {
		l.failed[o.ID] = o.Hash
	} else {
		delete(l.failed, o.ID)
	}
	l.muOffers.Unlock()
	if err != nil {
		slog.Error("adopting a wake word failed", "id", o.ID, "err", err)
		return
	}
	slog.Info("wake word adopted", "id", m.ID, "phrase", m.Phrase, "engine", m.Kind)
}
