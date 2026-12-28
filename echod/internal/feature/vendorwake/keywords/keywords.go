// Package keywords decides which keyword model folders of the unit's own Amazon engine are copied: the
// same choice for a copy from the unit's own Fire OS (vendorwake.Adopt) and from an uploaded backup or
// update file (extract.Stage), so both copy exactly the same folders.
package keywords

import "strings"

const (
	// Required is the locale whose Alexa set every copy must hold: it proves the engine is complete.
	Required = "en-US"
	// Alexa is the folder of the Alexa set, always copied with the engine.
	Alexa = "ALEXA"
	// Stop is the follow-up word inside each set; it is never a folder of its own to copy.
	Stop = "STOP"
	// MaxWords bounds the words one copy takes besides Alexa.
	MaxWords = 16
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

// Pick is the folders a copy takes, given the requested locales in order of preference (en-US need not
// be among them) and has(locale, word), whether the source holds that folder:
//   - Alexa from en-US (required; the caller reports its absence) and from every requested locale that
//     has it, as before;
//   - each other word once (owner, 2026-12-18): from the first requested locale other than en-US that
//     has it, else from en-US, else not at all.
//
// words must already be cleaned by Words.
func Pick(words, locales []string, has func(locale, word string) bool) []Dir {
	var out []Dir
	seenLoc := map[string]bool{Required: true}
	out = append(out, Dir{Required, Alexa})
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
		picked := false
		for _, l := range order {
			if has(l, w) {
				out = append(out, Dir{l, w})
				picked = true
				break
			}
		}
		if !picked && has(Required, w) {
			out = append(out, Dir{Required, w})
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
