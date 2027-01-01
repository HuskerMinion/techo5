//go:build !dot

package display

import (
	"log/slog"
	"slices"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/lib/triggers"
)

// What the screen listens for, for both screens: the Show's pages and the Spot's faces react to the
// same sentences, so the words live in lib/triggers once rather than in each. Which language's words
// are used is the Screen language setting; unset, every language is matched. The same setting is the
// language the clock's dates and the weather are written in (lib/locale), English when unset.

// The Screen language row's choices: Match all first, which is what a device comes up in, and then the
// languages first run offers (firstrun.Languages), each in its own words.
var langOptions, langCodes = langChoices()

func langChoices() (options, codes []string) {
	options, codes = []string{"Match all"}, []string{triggers.MatchAll}
	for _, l := range firstrun.Languages {
		options, codes = append(options, l.Name), append(codes, l.Code)
	}
	return options, codes
}

// langLabels are the choices as the screen shows them: the same names, except the first, which says
// what it does in the screen's own language. Home Assistant keeps langOptions' English, which is the
// value it stores.
func langLabels() []string {
	out := slices.Clone(langOptions)
	out[0] = tr("ui_match_all_languages")
	return out
}

func langIndex() int {
	cur := screenLang()
	for i, c := range langCodes {
		if c == cur {
			return i
		}
	}
	return 0
}

func setScreenLang(s *esphome.Select, lang string) {
	storeScreenLang(lang)
	if s != nil {
		s.Set(langOptions[langIndex()])
	}
}

// langSelect is Home Assistant's side of the same setting; the screen's row and this one show each
// other's changes, since both read the config.
func langSelect() *esphome.Select {
	s := &esphome.Select{
		Base: esphome.Base{
			ObjectID: "screen_language",
			Name:     "Screen language",
			Icon:     "mdi:translate",
			Category: esphome.CategoryConfig,
		},
		Options: langOptions,
	}
	s.OnCommand = func(v string) {
		for i, o := range langOptions {
			if o == v {
				if err := config.Set().Screen().Language(langCodes[i]); err != nil {
					slog.Error("saving the screen language failed", "err", err)
					return
				}
				setScreenLang(s, langCodes[i])
				return
			}
		}
	}
	s.Set(langOptions[langIndex()])
	return s
}

// aboutWeather is whether what was heard asked about the weather.
func aboutWeather(heard string) bool {
	return triggers.AboutWeather(heard, screenLang())
}

// aboutRadar is whether what was heard asked for the rain map rather than the forecast.
func aboutRadar(heard string) bool {
	return triggers.AboutRadar(heard, screenLang())
}

// aboutGoingHome is whether what was heard asked for the clock back.
func aboutGoingHome(heard string) bool {
	return triggers.AboutGoingHome(heard, screenLang())
}
