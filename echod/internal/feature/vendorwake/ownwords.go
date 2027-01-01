package vendorwake

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// On a Dot the words come from the unit's own Fire OS (owner, 2026-12-18: the same tick list as the
// Shows): each copy from it records the words that Fire OS holds besides Alexa, for the setup page to
// offer, and the owner's ticked words are copied by running the adopt script again with them.

// FoundWordsName is the file inside DirName listing the words the unit's own Fire OS holds besides Alexa,
// as the last copy from it found them.
const FoundWordsName = "found-words"

// maxFoundWordsBytes bounds the read of FoundWordsName.
const maxFoundWordsBytes = 32 << 10

type foundWordsRecord struct {
	Build string         `json:"build"` // the Fire OS build the list is of: a later copy from another build replaces it
	Found keywords.Found `json:"found"` // nil in a list from before it held languages, which missed words
}

// RecordFoundWords saves the words a copy from the unit's own Fire OS found besides Alexa, with their
// languages, for the build the store's manifest names.
func RecordFoundWords(store string, found keywords.Found) error {
	m, ok := readManifestMeta(store)
	if !ok {
		return errors.New("no copy of Amazon's engine to record the words of")
	}
	data, err := json.Marshal(foundWordsRecord{Build: m.BuildID, Found: cleanFound(found)})
	if err != nil {
		return err
	}
	if len(data) >= maxFoundWordsBytes {
		return errors.New("too many words to record")
	}
	return writeStoreFile(filepath.Clean(store), FoundWordsName, append(data, '\n'))
}

// OwnFoundWords is the words the unit's own Fire OS holds besides Alexa, as the last copy from it found
// them, and whether a list for the store's copy exists (false before any copy, or after one from
// another build).
func OwnFoundWords(store string) (keywords.Found, bool) {
	m, ok := readManifestMeta(store)
	if !ok {
		return nil, false
	}
	raw, err := readRegularNoFollow(filepath.Join(filepath.Clean(store), DirName, FoundWordsName), maxFoundWordsBytes)
	if err != nil {
		return nil, false
	}
	var rec foundWordsRecord
	if json.Unmarshal(raw, &rec) != nil || rec.Build != m.BuildID || rec.Found == nil {
		return nil, false
	}
	return cleanFound(rec.Found), true
}

// cleanFound is found with only what can be a word in a language.
func cleanFound(found keywords.Found) keywords.Found {
	out := keywords.Found{}
	for w, locales := range found {
		for _, l := range locales {
			out.Add(w, l)
		}
	}
	return out
}

// HasEngineCopy is whether the store holds a copy of Amazon's engine (its manifest lists libpryon.so):
// words from another Echo model's file can then be added to it.
func HasEngineCopy(store string) bool {
	m, ok := readManifestMeta(store)
	if !ok {
		return false
	}
	pryon, _ := manifestBinaryHashes(m.Files)
	return pryon != ""
}

// slotVolumesName is the store file a Dot 4 or 5 converted to TECHO5 only keeps: its Fire OS system
// volume became TECHO5's second slot, so there is no Fire OS left to copy from (the adopt script exits 5).
// Naming system_b alone, it leaves Fire OS in system_a.
const slotVolumesName = "slot-volumes"

// noFireOS remembers that the adopt script found no Fire OS on this unit (exit 5), until a restart.
var noFireOS atomic.Bool

// OwnFireOS is whether this unit can copy Amazon's engine from a Fire OS of its own: an image with the
// adopt script (the Dots) on a unit that still has its Fire OS.
func OwnFireOS() bool {
	if !hasAdoptScript() || noFireOS.Load() {
		return false
	}
	b, err := os.ReadFile(filepath.Join(filepath.Clean(StoreDir), slotVolumesName))
	return errors.Is(err, os.ErrNotExist) || strings.TrimSpace(string(b)) == "system_b"
}

// AdoptOwn copies Amazon's engine from the unit's own Fire OS with words besides Alexa (each once, as
// keywords.Pick chooses; the words the store holds are kept), keeping the locales the store holds. With
// no words it copies the engine and Alexa and records the words that Fire OS holds (OwnFoundWords).
func AdoptOwn(ctx context.Context, store string, words []string) error {
	if !OwnFireOS() {
		return errors.New("this unit has no Fire OS of its own to copy from")
	}
	words, ok := keywords.Words(words)
	if !ok {
		return errors.New("a word asked for is not one")
	}
	var locales []string
	for _, l := range AdoptedLocales(store) {
		if l != Locale {
			locales = append(locales, l)
		}
	}
	if len(locales) == 0 {
		locales = []string{Locale}
	}
	if err := runAdoptScriptWords(ctx, locales, words); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(filepath.Clean(store), DirName, ManifestName)); err != nil {
		//lint:ignore ST1005 the owner reads it; Amazon is a name
		return errors.New("Amazon's engine was not copied")
	}
	return nil
}
