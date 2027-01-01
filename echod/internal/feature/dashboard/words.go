//go:build !dot

package dashboard

import (
	"strings"
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// A tile's words are in the screen's language (#1093): Home Assistant's own for the state where it gave
// them (haLook, in the same language), else the device's, the words Tessera's tiles say
// (locale.State), else the state as Home Assistant sends it, made readable (title).

// screenLanguage is the screen's Language setting, kept here so a page rebuilt on every change of
// state reads it without the config's lock: empty is English.
var screenLanguage atomic.Pointer[string]

func init() {
	config.OnScreenLanguage(func(lang string) { screenLanguage.Store(&lang) })
}

func screenLang() string {
	if p := screenLanguage.Load(); p != nil {
		return *p
	}
	return ""
}

// say is a catalog word in the screen's language (locale.Text, English where it has none).
func say(key string) string { return locale.Text(screenLang(), key) }

// stateWord is e's state in words in the screen's language: Home Assistant's, the device's, or the
// state itself made readable. A select's option or a line of text is never taken for a word of a state
// spelled the same ("dry", "away"), as on Tessera.
func stateWord(e hass.LiveEntity, domain, class string, ha *haLook) string {
	if w, ok := ha.word(e, domain, class); ok {
		return w
	}
	switch domain {
	case "select", "input_select", "input_text", "text":
	default:
		if w, ok := locale.State(screenLang(), domain, e.State); ok {
			return w
		}
	}
	return title(e.State)
}

// onOff is a light's, a switch's or a fan's state as on or off: anything but on is off.
func onOff(e hass.LiveEntity, domain, class string, ha *haLook) string {
	if e.State != "on" {
		e.State = "off"
	}
	return stateWord(e, domain, class, ha)
}

// onOffWords are the words the entity id's tile says for on and off, as onOff has them.
func onOffWords(id string, states map[string]hass.LiveEntity, ha *haLook) (on, off string) {
	e, ok := states[id]
	if !ok {
		e = hass.LiveEntity{ID: id}
	}
	domain, _, _ := strings.Cut(id, ".")
	class, _ := e.Attrs["device_class"].(string)
	e.State = "on"
	on = onOff(e, domain, class, ha)
	e.State = "off"
	return on, onOff(e, domain, class, ha)
}

// gone is an unavailable or unknown entity's state, as its grayed tile says it.
func gone(state string) string {
	if state == "unknown" {
		return say("ui_unknown")
	}
	return say("tessera_unavailable")
}

// climateWord is one of a thermostat's modes, as its tile says it: Home Assistant's word, the
// thermostat sheet's (locale.Climate), or the mode made readable.
func climateWord(e hass.LiveEntity, mode string, ha *haLook) string {
	e.State = mode
	if w, ok := ha.word(e, "climate", ""); ok {
		return w
	}
	if w, ok := locale.Climate(screenLang(), mode); ok {
		return w
	}
	return title(mode)
}
