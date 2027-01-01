package vendorwake

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

// The words of the unit's own Amazon engine are the keyword folders its Fire OS holds (ALEXA, AMAZON,
// COMPUTER, ECHO, and on some Shows more), each a model set of its own with its own STOP. TECHO5 ships
// none of them: a word is offered only once a copy of it is in the store, taken from the unit's own Fire
// OS, its backup or the owner's update file (owner, 2026-12-18), except Alexa, which is always offered: a Dot
// copies it from its own Fire OS when chosen, and a unit that cannot says so in its name (OfferedPhrase).

// wordPrefix is wake.VendorPrefix; this package stays free of lib/wake (and TFLite) for vendorwake-exec.
const wordPrefix = "vendor_"

// WordIDFor is the wake word id of a word's folder name: "vendor_computer" for COMPUTER.
func WordIDFor(word string) string { return wordPrefix + strings.ToLower(word) }

// WordOf is the folder name of a vendor wake word id ("COMPUTER" for "vendor_computer"), and whether the
// id is one.
func WordOf(id string) (string, bool) {
	rest, ok := strings.CutPrefix(id, wordPrefix)
	if !ok || rest == "" {
		return "", false
	}
	w := strings.ToUpper(rest)
	if !validWord(w) {
		return "", false
	}
	return w, true
}

// PhraseFor is how a word is shown: "Computer (Amazon's engine)", "Hey Disney (Amazon's engine)".
func PhraseFor(word string) string {
	parts := strings.Split(strings.ToLower(word), "_")
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ") + " (Amazon's engine)"
}

// validWord is whether a folder name can be a word (keywords.ValidWord).
func validWord(w string) bool { return keywords.ValidWord(w) }

// HeldWords is the words besides Alexa the store's copy holds (by its manifest), sorted.
func HeldWords(store string) []string {
	if store == "" {
		return nil
	}
	return storeWords(filepath.Join(filepath.Clean(store), DirName))
}

// A model set can wake on more than its own folder's word: the Alexa set of the Echo Shows also wakes on
// HEY_DISNEY, sharing its STOP model. Such a word is offered whenever its set is held (owner, 2026-12-18:
// "offer if it exists"), from the set's own rules, and runs in that set: no folder or files of its own.

// maxOpConfig bounds the read of a set's op.cfg.json (Amazon's are under 1 KiB).
const maxOpConfig = 64 << 10

// SetWords is the words besides its own folder's that the set of folder wakes on in the store, for the
// locale: the names its op.cfg.json lets wake it from sleep, sorted. STOP is never one.
func SetWords(store, locale, folder string) []string {
	if store == "" || !isValidWantLocale(locale) || !validWord(folder) {
		return nil
	}
	dir := filepath.Join(filepath.Clean(store), DirName, "system", "local", "models", "keyword", locale, folder)
	for _, name := range []string{filepath.Join("BDPGeneratedFiles", "op.cfg.json"), "op.cfg.json"} {
		if words, ok := readSetWords(filepath.Join(dir, name), folder); ok {
			return words
		}
	}
	return nil
}

func readSetWords(path, folder string) ([]string, bool) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxOpConfig+1))
	if err != nil || len(data) > maxOpConfig {
		return nil, false
	}
	var cfg struct {
		Sleep struct {
			Rules []struct {
				Name string `json:"name"`
			} `json:"rules"`
		} `json:"sleep"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return nil, false
	}
	var out []string
	for _, r := range cfg.Sleep.Rules {
		if r.Name != folder && validWord(r.Name) && !slices.Contains(out, r.Name) {
			out = append(out, r.Name)
		}
	}
	slices.Sort(out)
	return out, true
}

// WordFolder is the folder of the set a word runs in, for the locale: its own when the store holds
// one, else the first held set (by name) that wakes on it; empty when none.
func WordFolder(store, locale, word string) string {
	if WordAdopted(store, locale, word) {
		return word
	}
	if !validWord(word) {
		return ""
	}
	for _, f := range adoptedFolders(store, locale) {
		if slices.Contains(SetWords(store, locale, f), word) {
			return f
		}
	}
	return ""
}

// WordAdopted is whether the store holds the word's own model set (its folder) for the locale.
func WordAdopted(store, locale, word string) bool {
	if store == "" || !validWord(word) {
		return false
	}
	m, err := sandbox.WordManifest(locale, word)
	if err != nil {
		return false
	}
	st, err := os.Lstat(filepath.Join(store, DirName, filepath.FromSlash(strings.TrimPrefix(m, "/"))))
	return err == nil && st.Mode().IsRegular()
}

// AdoptedWords lists the words the store's sets for the locale wake on, their folders' and those inside
// them (SetWords), sorted.
func AdoptedWords(store, locale string) []string {
	folders := adoptedFolders(store, locale)
	out := slices.Clone(folders)
	for _, f := range folders {
		for _, w := range SetWords(store, locale, f) {
			if !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	slices.Sort(out)
	return out
}

// adoptedFolders lists the folders whose model set the store holds for the locale, sorted.
func adoptedFolders(store, locale string) []string {
	if store == "" || !isValidWantLocale(locale) {
		return nil
	}
	dir := filepath.Join(filepath.Clean(store), DirName, "system", "local", "models", "keyword", locale)
	st, err := os.Lstat(dir)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if w := e.Name(); validWord(w) && WordAdopted(store, locale, w) {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return out
}

// heldElsewhere is the first locale, in keywords.Order, that has a set in the store waking on the word. A word
// added from another device's file can be in a language this unit's own Fire OS has nothing for (techo5-dot#127),
// and a copy from a Fire OS without US English holds Alexa in another language alone (keywords.Base).
func heldElsewhere(store, word string) string {
	for _, loc := range keywords.Order(nil, heldLocales(store)) {
		if WordFolder(store, loc, word) != "" {
			return loc
		}
	}
	return ""
}

// heldLocales lists the locales the store holds keyword folders for, sorted.
func heldLocales(store string) []string {
	if store == "" {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(filepath.Clean(store), DirName, "system", "local", "models", "keyword"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries { // ReadDir sorts
		if e.IsDir() && isValidWantLocale(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// WordLocale is the locale a word's model set is taken from: the active one when the store holds the
// word there, else en-US (owner, 2026-12-18: each word once, in the device's language when the source
// has it, US English otherwise; Spanish and French have no Computer), else any language it is held in. Empty when none has it.
func WordLocale(store, active, word string) string {
	if active != "" && WordFolder(store, active, word) != "" {
		return active
	}
	if WordFolder(store, Locale, word) != "" {
		return Locale
	}
	return heldElsewhere(store, word)
}

// OfferedWords is the words the store offers for the device's locale: those held for it, those held
// for en-US only, and those held in another language alone. Alexa is offered before any copy too (OfferedPhrase says when it still needs one).
func OfferedWords(store, locale string) []string {
	words := AdoptedWords(store, Locale)
	if locale != "" && locale != Locale {
		for _, w := range AdoptedWords(store, locale) {
			if !slices.Contains(words, w) {
				words = append(words, w)
			}
		}
	}
	for _, loc := range heldLocales(store) {
		for _, w := range AdoptedWords(store, loc) {
			if !slices.Contains(words, w) {
				words = append(words, w)
			}
		}
	}
	if !slices.Contains(words, wordKeyword) {
		words = append(words, wordKeyword)
	}
	slices.Sort(words)
	return words
}

// OfferedPhrase is how the wake word choice shows an offered word, and whether it is not set up: no copy
// of it in the store, and no Fire OS to copy it from, so the owner has to bring a file (the setup page).
func OfferedPhrase(store, locale, word string) (phrase string, notSetUp bool) {
	phrase = PhraseFor(word)
	if WordLocale(store, locale, word) != "" || OwnFireOS() {
		return phrase, false
	}
	return strings.TrimSuffix(phrase, "'s engine)") + ", not set up)", true
}
