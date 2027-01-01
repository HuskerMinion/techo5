//go:build !dot

package display

import (
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// screenLanguage is the screen's Language setting, kept here so every page drawn reads it without
// taking the config's lock or cloning the config each frame (see clock24 and noAMPM).
var screenLanguage atomic.Pointer[string]

func init() {
	config.OnScreenLanguage(storeScreenLang)
}

func storeScreenLang(lang string) {
	s := lang
	screenLanguage.Store(&s)
}

// screenLang is the screen's Language setting, which the clock's day and date, the forecast and the
// weather's words are written in (lib/locale): empty, for every language, is English.
func screenLang() string {
	if p := screenLanguage.Load(); p != nil {
		return *p
	}
	return ""
}

// upper is s in capitals as the screen's language writes them (locale.Upper).
func upper(s string) string { return locale.Upper(screenLang(), s) }
