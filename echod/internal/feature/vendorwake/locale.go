package vendorwake

import (
	"slices"
	"sort"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// languageRegions maps bare ISO 639-1 language codes to Pryon keyword model locales in preference
// order when no region subtag is configured. The first entry is the language's default region; the
// rest are same-language regional variants to try when the default is absent on the unit (for
// example, Echo 2nd gen carries es-MX and es-US without es-ES, and Echo Input carries en-*, es-*,
// fr-*, hi-IN, and ar-SA). Every language offered by TECHO5's Screen.Language setting is listed.
var languageRegions = map[string][]string{
	"ar": {"ar-SA"},
	"ca": {"ca-ES"},
	"de": {"de-DE", "de-AT", "de-CH"},
	"en": {"en-US", "en-GB", "en-AU", "en-CA", "en-IN"},
	"es": {"es-ES", "es-US", "es-MX"},
	"fr": {"fr-FR", "fr-CA"},
	"gl": {"gl-ES"},
	"hi": {"hi-IN"},
	"it": {"it-IT"},
	"ja": {"ja-JP"},
	"nl": {"nl-NL", "nl-BE"},
	"pl": {"pl-PL"},
	"pt": {"pt-BR", "pt-PT"},
	"ro": {"ro-RO"},
	"ru": {"ru-RU"},
	"tr": {"tr-TR"},
}

// LocaleFor turns a configured device language (such as "fr", "de", "en-GB", "fr_CA", or
// "ca-valencia") into the primary Pryon keyword model locale to try adopting (such as "fr-FR",
// "de-DE", "en-GB", "fr-CA", or "ca-ES").
//
// If lang carries a two-letter region subtag, that region is kept (normalized to xx-YY). Otherwise
// the language's default region is used. Empty, unknown, or malformed inputs return Locale (en-US).
// Every returned value is safe as a single directory name and matches the adopt scripts' --locales
// check.
func LocaleFor(lang string) string {
	return LocaleForRegion(lang, "")
}

// LocaleForRegion is LocaleFor with an optional two-letter ISO region code (such as the device's
// Home.Place.Country). When lang has no explicit region subtag and primary-region is a known
// variant for that language, that variant is preferred over the language's default region.
func LocaleForRegion(lang, region string) string {
	return CandidateLocales(lang, region)[0]
}

// CandidateLocales returns the ordered, deduplicated Pryon keyword model locales to try for lang
// and an optional two-letter device region (such as Home.Place.Country).
//
// Explicit region subtags in lang come first, followed by the device's own region when it is a
// known variant for the language, followed by the language's default and other known regional
// variants. Because Locale (en-US) is always present on every Pryon unit, the list stops at Locale
// once reached so plain English never requests unused English regional models.
func CandidateLocales(lang, region string) []string {
	primary, explicitRegion, ok := parseLang(lang)
	if !ok {
		return []string{Locale}
	}

	known := languageRegions[primary]
	if explicitRegion == "" && len(known) == 0 {
		return []string{Locale}
	}

	var out []string
	add := func(loc string) bool {
		if loc == "" || slices.Contains(out, loc) {
			return false
		}
		out = append(out, loc)
		return loc == Locale
	}

	if explicitRegion != "" {
		if add(primary + "-" + explicitRegion) {
			return out
		}
	}
	// The device's country picks among a language's regions, except for English: en-US is what every
	// unit has and what "Alexa" has always loaded, and a country alone (GB, AU, CA, IN) must not swap
	// the model and rewrite the store under someone who never asked; an explicit en-GB above still does.
	if reg := normalizeRegion(region); reg != "" && primary != "en" {
		cand := primary + "-" + reg
		if slices.Contains(known, cand) {
			if add(cand) {
				return out
			}
		}
	}
	for _, loc := range known {
		if add(loc) {
			return out
		}
	}
	if len(out) == 0 {
		return []string{Locale}
	}
	return out
}

// SelectLocale chooses the best Pryon keyword model locale for lang and an optional two-letter
// device region from the locales actually present on the unit (for example, the adopted manifest's
// AvailableLocales or the store's adopted models).
//
// Preference order:
//  1. Explicit region subtag in lang, if present in available.
//  2. The device's own region paired with lang's primary language, if present in available.
//  3. The language's default and other known regional variants, in order, if present in available.
//  4. Any other locale in available with the same primary language, in sorted order.
//  5. Locale (en-US) when the unit carries no model for that language; on a unit that has models but not
//     that one (a UK Echo Dot 4), another English one, else the first it has.
func SelectLocale(lang, region string, available []string) string {
	primary, explicitRegion, ok := parseLang(lang)

	availSet := make(map[string]bool, len(available))
	var sortedAvail []string
	for _, raw := range available {
		loc := strings.TrimSpace(raw)
		if !isValidWantLocale(loc) || availSet[loc] {
			continue
		}
		availSet[loc] = true
		sortedAvail = append(sortedAvail, loc)
	}
	sort.Strings(sortedAvail)
	if !ok {
		return fallbackLocale(sortedAvail)
	}

	if explicitRegion != "" {
		if cand := primary + "-" + explicitRegion; availSet[cand] {
			return cand
		}
	}
	if reg := normalizeRegion(region); reg != "" && primary != "en" { // see CandidateLocales
		if cand := primary + "-" + reg; availSet[cand] {
			return cand
		}
	}
	for _, cand := range languageRegions[primary] {
		if availSet[cand] {
			return cand
		}
	}
	for _, cand := range sortedAvail {
		if localePrimary(cand) == primary {
			return cand
		}
	}
	return fallbackLocale(sortedAvail)
}

// fallbackLocale is the locale to run when none of available (sorted) is in the device's language: en-US
// where it is there or nothing is known, else another English one, else the first.
func fallbackLocale(available []string) string {
	if len(available) == 0 {
		return Locale
	}
	if l := keywords.English(available, func(l string) bool { return slices.Contains(available, l) }); l != "" {
		return l
	}
	return available[0]
}

// PreferredLocale picks the best Pryon locale for lang and an optional two-letter device region,
// using the unit's adopted manifest AvailableLocales when present and falling back to
// LocaleForRegion before Fire OS has been inventoried.
func PreferredLocale(store, lang, region string) string {
	if avail, ok := manifestAvailableLocales(store); ok {
		return SelectLocale(lang, region, avail)
	}
	return LocaleForRegion(lang, region)
}

func parseLang(lang string) (primary, explicitRegion string, ok bool) {
	s := strings.TrimSpace(lang)
	if s == "" {
		return "en", "", true
	}
	s = strings.ReplaceAll(s, "_", "-")
	parts := strings.Split(s, "-")
	primary = strings.ToLower(parts[0])
	if len(primary) < 2 || len(primary) > 3 || !isASCIILetters(primary) {
		return "", "", false
	}
	for _, sub := range parts[1:] {
		if len(sub) < 2 || len(sub) > 8 || !isASCIIAlnum(sub) {
			return "", "", false
		}
	}
	if len(parts) >= 2 && isRegionSubtag(parts[1]) {
		return primary, strings.ToUpper(parts[1]), true
	}
	if len(parts) >= 3 && isScriptSubtag(parts[1]) && isRegionSubtag(parts[2]) {
		return primary, strings.ToUpper(parts[2]), true
	}
	return primary, "", true
}

func normalizeRegion(region string) string {
	r := strings.TrimSpace(region)
	if !isRegionSubtag(r) {
		return ""
	}
	return strings.ToUpper(r)
}

func localePrimary(loc string) string {
	p, _, _ := strings.Cut(loc, "-")
	return strings.ToLower(p)
}

func isRegionSubtag(s string) bool { return len(s) == 2 && isASCIILetters(s) }
func isScriptSubtag(s string) bool { return len(s) == 4 && isASCIILetters(s) }

func isASCIILetters(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return len(s) > 0
}

func isASCIIAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return len(s) > 0
}
