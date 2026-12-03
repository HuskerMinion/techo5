//go:build !dot

package display

import (
	"log/slog"
	"slices"
	"strings"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
)

// What a voice turn looks like on the screen: Classic, the title and the words, or a picture moving
// with the voice being heard and the answer being spoken: the wave, the bars, VU meters, the orb,
// HAL 9000's eye or a face (turn_draw.go, turn_visual.go, turn_face.go). Or a cue: the page stays as
// it was and the turn is a light along its edge, with the words as captions over the page's foot if
// asked for (turn_cue.go); or Rainbow, a glow of colors round the whole edge with the words on a card
// of glass (render_rainbow.go).
// Classic until somebody chooses.

// turnStyle is a choice, with what the config keeps for it.
type turnStyle struct {
	label string
	value string
}

// turnStyles are the choices; Classic is kept as nothing. Rainbow only where the screen offers it.
var turnStyles = offered([]turnStyle{
	{"Classic", ""},
	{"Wave", "wave"},
	{"Bars", "equalizer"},
	{"VU meters", "vu"},
	{"Orb", "orb"},
	{"HAL 9000", "hal"},
	{"Face", "face"},
	{"Cue light", "cue"},
	{"Cue and captions", "captions"},
	{"Rainbow", "rainbow"},
})

// offered is styles without those this screen does not offer.
func offered(styles []turnStyle) []turnStyle {
	out := styles[:0]
	for _, t := range styles {
		if t.value != "rainbow" || hasRainbow {
			out = append(out, t)
		}
	}
	return out
}

// allTurnStyles is the choices: the built-in ones, then each installed add-on's look by its name
// (addon_turn.go), "(add-on)" after a name a built-in one has.
func allTurnStyles() []turnStyle { return allTurnStylesWith(addonTurnStyles()) }

func allTurnStylesWith(addonStyles []addonhost.TurnStyle) []turnStyle {
	out := append([]turnStyle(nil), turnStyles...)
	for _, a := range addonStyles {
		label := a.Name
		if slices.ContainsFunc(out, func(t turnStyle) bool { return strings.EqualFold(t.label, label) }) {
			label += " (add-on)"
		}
		out = append(out, turnStyle{label: label, value: addonStylePrefix + a.ID})
	}
	return out
}

func turnStyleLabels(styles []turnStyle) []string {
	out := make([]string, len(styles))
	for i, t := range styles {
		out[i] = t.label
	}
	return out
}

func turnStyleOptions() []string { return turnStyleLabels(allTurnStyles()) }

// turnStyleIndexIn is the saved choice's place in styles; a value no choice has (an add-on since
// removed) reads as Classic.
func turnStyleIndexIn(styles []turnStyle) int {
	v := config.Get().Screen.TurnStyle
	for i, t := range styles {
		if t.value == v {
			return i
		}
	}
	return 0
}

// turnStyleIndex is the saved choice's place in allTurnStyles.
func turnStyleIndex() int { return turnStyleIndexIn(allTurnStyles()) }

// currentTurnStyleIn is the saved choice in styles, Classic when no choice has its value.
func currentTurnStyleIn(styles []turnStyle) turnStyle { return styles[turnStyleIndexIn(styles)] }

// currentTurnStyle is the saved choice, Classic when no choice has its value.
func currentTurnStyle() turnStyle { return currentTurnStyleIn(allTurnStyles()) }

// turnStyleValue is the saved choice's value, as the pictures read it: an add-on's look whose pack is
// not ready to draw (addonTurnReady) reads as Classic, so the turn is drawn as Classic meanwhile.
func turnStyleValue() string {
	v := currentTurnStyle().value
	if _, ok := addonStyleID(v); ok && !addonTurnReady(v) {
		return ""
	}
	return v
}

// setTurnStyleFrom saves the choice at i in styles and shows it in Home Assistant.
func setTurnStyleFrom(s *esphome.Select, styles []turnStyle, i int) {
	if i < 0 || i >= len(styles) {
		return
	}
	if err := config.Set().Screen().TurnStyle(styles[i].value); err != nil {
		slog.Error("saving the turn screen failed", "err", err)
		return
	}
	if s != nil {
		s.Set(styles[i].label)
	}
}

// setTurnStyle saves the choice at i and shows it in Home Assistant.
func setTurnStyle(s *esphome.Select, i int) { setTurnStyleFrom(s, allTurnStyles(), i) }
