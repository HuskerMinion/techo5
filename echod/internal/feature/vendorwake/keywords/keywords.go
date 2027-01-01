// Package keywords decides which keyword model folders of the unit's own Amazon engine are copied: the
// same choice for a copy from the unit's own Fire OS (vendorwake.Adopt) and from an uploaded backup or
// update file (extract.Stage), so both copy exactly the same folders.
package keywords

import (
	"maps"
	"slices"
	"strings"
)

const (
	// Required is the locale whose Alexa set every copy takes when the source holds it. A unit sold outside
	// the US may not have it (a UK Echo Dot 4 holds en-GB alone); then another takes its place (Base).
	Required = "en-US"
	// Alexa is the folder of the Alexa set, always copied with the engine.
	Alexa = "ALEXA"
	// Stop is the follow-up word inside each set; it is never a folder of its own to copy.
	Stop = "STOP"
	// MaxWords bounds the words one copy takes besides Alexa.
	MaxWords = 16
	// MaxLocales bounds the languages a word is listed in.
	MaxLocales = 64
)

// Dir is one keyword model folder: local/models/keyword/<Locale>/<Word>.
type Dir struct {
	Locale, Word string
}

// Path is the folder relative to the Fire OS system root.
func (d Dir) Path() string { return "local/models/keyword/" + d.Locale + "/" + d.Word }

// ValidWord is whether a folder name can be a word: [A-Z0-9_], at most 32 bytes, not STOP and not one of
// the engine's internal pseudo-words (leading _).
func ValidWord(w string) bool {
	if w == "" || len(w) > 32 || w == Stop || w[0] == '_' {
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

// Words is words cleaned for a copy: valid, without Alexa (always copied) and repeats, at most MaxWords,
// in the order given. ok is false when one is not a word.
func Words(words []string) (out []string, ok bool) {
	seen := map[string]bool{}
	for _, raw := range words {
		w := strings.TrimSpace(raw)
		if w == "" {
			continue
		}
		if !ValidWord(w) {
			return nil, false
		}
		if w == Alexa || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	if len(out) > MaxWords {
		return nil, false
	}
	return out, true
}

// ValidLocale is whether a folder name can be a language: [A-Za-z0-9-], at most 32 bytes, no - at either end.
func ValidLocale(l string) bool {
	if l == "" || len(l) > 32 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// Order is the languages a word is looked for in, the first that has it being the one it is copied in: the
// requested ones in their order, US English, then the others held, English ones first.
func Order(requested, held []string) []string {
	var out []string
	add := func(l string) {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	for _, l := range requested {
		if l = strings.TrimSpace(l); l != "" && l != Required {
			add(l)
		}
	}
	add(Required)
	rest := slices.Sorted(slices.Values(held))
	for _, english := range []bool{true, false} {
		for _, l := range rest {
			if ValidLocale(l) && strings.HasPrefix(l, "en-") == english {
				add(l)
			}
		}
	}
	return out
}

// english is the English regions tried when US English is missing, the same order as vendorwake's languages.
var english = []string{"en-GB", "en-AU", "en-CA", "en-IN"}

// English is the best English locale of those has accepts: US English, then the other known regions, then
// any other en- one of held, sorted. Empty when there is none.
func English(held []string, has func(locale string) bool) string {
	for _, l := range append([]string{Required}, english...) {
		if has(l) {
			return l
		}
	}
	for _, l := range slices.Sorted(slices.Values(held)) {
		if strings.HasPrefix(l, "en-") && ValidLocale(l) && has(l) {
			return l
		}
	}
	return ""
}

// Base is the locale whose Alexa set a copy cannot do without: US English when the source holds it, else
// the first requested locale that does, else another English one, else any. Empty when the source holds no
// Alexa at all, so has no complete engine.
func Base(locales, held []string, has func(locale, word string) bool) string {
	alexa := func(l string) bool { return has(l, Alexa) }
	if alexa(Required) {
		return Required
	}
	for _, l := range locales {
		if l = strings.TrimSpace(l); l != "" && alexa(l) {
			return l
		}
	}
	if l := English(held, alexa); l != "" {
		return l
	}
	for _, l := range slices.Sorted(slices.Values(held)) {
		if ValidLocale(l) && alexa(l) {
			return l
		}
	}
	return ""
}

// Found is the words besides Alexa a source holds, and the languages it holds each in, in Order.
type Found map[string][]string

// Add notes that the source holds word in locale. Languages are added in Order.
func (f Found) Add(word, locale string) {
	if word != Alexa && ValidWord(word) && ValidLocale(locale) && len(f[word]) < MaxLocales && !slices.Contains(f[word], locale) {
		f[word] = append(f[word], locale)
	}
}

// Words is the words, sorted.
func (f Found) Words() []string { return slices.Sorted(maps.Keys(f)) }

// Pick is the folders a copy takes, given the requested locales in order of preference (en-US need not
// be among them), the locales the source holds, and has(locale, word), whether the source holds that folder:
//   - Alexa from Base (en-US wherever the source holds it), first, and from every requested locale that
//     has it. No Alexa folder at all when the source holds none: the caller reports that;
//   - each other word once (owner, 2026-12-18): from the first requested locale other than en-US that
//     has it, else from en-US, else from another language the source holds it in (Order), else not at all.
//
// words must already be cleaned by Words.
func Pick(words, locales, held []string, has func(locale, word string) bool) []Dir {
	var out []Dir
	seenLoc := map[string]bool{Required: true}
	if base := Base(locales, held, has); base != "" {
		seenLoc[base] = true
		out = append(out, Dir{base, Alexa})
	}
	var order []string
	for _, l := range locales {
		l = strings.TrimSpace(l)
		if l == "" || seenLoc[l] {
			continue
		}
		seenLoc[l] = true
		order = append(order, l)
	}
	for _, l := range order {
		if has(l, Alexa) {
			out = append(out, Dir{l, Alexa})
		}
	}
	for _, w := range words {
		for _, l := range Order(locales, held) {
			if has(l, w) {
				out = append(out, Dir{l, w})
				break
			}
		}
	}
	return out
}

// ModelLib is whether a library of /system/lib is one the engine opens by name when a model set asks for it.
// No library's DT_NEEDED names these, and which set asks for which isn't known, so a copy takes them all: about
// 1 MB (techo5-dot#127).
func ModelLib(name string) bool {
	return strings.HasPrefix(name, "libtvm_modelops") && strings.HasSuffix(name, ".so")
}
