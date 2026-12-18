package vendorwake

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

// The words of the unit's own Amazon engine are the keyword folders its Fire OS holds (ALEXA, AMAZON,
// COMPUTER, ECHO, and on some Shows more), each a model set of its own with its own STOP. TECHO5 ships
// none of them: a word is offered only once a copy of it is in the store, taken from the unit's own Fire
// OS, its backup or the owner's update file (owner, 2026-12-18), except Alexa on the Dots, which the Dot
// copies from its own Fire OS when chosen (Offerable).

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

// validWord is whether a folder name can be a word: what the helper's KW lines carry ([A-Z0-9_], at most
// 32), not STOP (each word's own follow-up) and not the engine's internal pseudo-words (leading _).
func validWord(w string) bool {
	if w == "" || len(w) > 32 || w == stopKeyword || w[0] == '_' {
		return false
	}
	for i := 0; i < len(w); i++ {
		c := w[i]
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// WordAdopted is whether the store holds the word's model set for the locale.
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

// AdoptedWords lists the words whose model set the store holds for the locale, sorted.
func AdoptedWords(store, locale string) []string {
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

// WordLocale is the locale a word's model set is taken from: the active one when the store holds the
// word there, else en-US (owner, 2026-12-18: each word once, in the device's language when the source
// has it, US English otherwise; Spanish and French have no Computer). Empty when neither has it.
func WordLocale(store, active, word string) string {
	if active != "" && WordAdopted(store, active, word) {
		return active
	}
	if WordAdopted(store, Locale, word) {
		return Locale
	}
	return ""
}

// OfferedWords is the words the store offers for the device's locale: those held for it, and those held
// for en-US only. On a Dot (with the adopt script) Alexa is offered before any copy, as before.
func OfferedWords(store, locale string) []string {
	words := AdoptedWords(store, Locale)
	if locale != "" && locale != Locale {
		for _, w := range AdoptedWords(store, locale) {
			if !slices.Contains(words, w) {
				words = append(words, w)
			}
		}
	}
	if hasAdoptScript() && !slices.Contains(words, wordKeyword) {
		words = append(words, wordKeyword)
	}
	slices.Sort(words)
	return words
}
