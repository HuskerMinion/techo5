//go:build !dot

package display

import (
	"log/slog"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Skins: a whole look for the screen, over and above the theme: the Show's (skin_show.go), which the
// Panel app wears too, and the Spot's (skin_spot.go). The built-in skins are embedded JSON skin packs
// in skinpacks/, loaded at package init (skin_packs.go). A skin brings its own colors and often its
// own font, and may filter what reaches the panel or draw behind the home clock. While a skin is on,
// the theme and the font chosen are kept and come back when it is taken off. None until somebody
// chooses.

const (
	skinNone       = ""
	skinLCARS      = "lcars"
	skinEInk       = "eink"
	skinSynthwave  = "synthwave"
	skinHAL        = "hal9000"
	skinC64        = "c64"
	skinBASIC      = "techo5basic"
	skinControl    = "controlroom"
	skinPrairie    = "prairie"
	skinPlain      = "bigplain"
	skinEarthrise  = "earthrise"
	skinFieldNotes = "fieldnotes"
)

// skinChoice is one option in the screen skin select: the label shown, the id saved in config, and
// the font the skin draws in (empty to keep the screen's chosen font).
type skinChoice struct {
	label, value string
	font         string
}

// skinsGone are the one-color skins taken out in v1.6.9, hard to read on some screens, and the
// readable skin a screen that wore one wears now.
var skinsGone = map[string]string{
	"pipboy": skinControl, "amber": skinControl, "matrix": skinControl,
	"blueprint": skinPrairie, "gameboy": skinPlain,
}

func skinOptions() []string { return skinOptionsIn(skinList()) }

// skinOptionsIn is list's labels.
func skinOptionsIn(list []skinChoice) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = s.label
	}
	return out
}

// skinChosen is the skin in force, from one reading of the list: an add-on's skins can come and go
// between two readings (refreshAddonSkins), so an index found in one is never used in another.
func skinChosen() skinChoice {
	list := skinList()
	return list[skinIndexIn(list)]
}

// skinIndexIn is the skin in force's place in list; a value no choice has, or any skin on a screen
// that has none, reads as None.
func skinIndexIn(list []skinChoice) int {
	if !hasSkins {
		return 0
	}
	v := config.Get().Screen.Skin
	if skinPreview != "" {
		v = skinPreview
	}
	if to, ok := skinsGone[v]; ok {
		v = to
	}
	for i, s := range list {
		if s.value == v {
			return i
		}
	}
	return 0
}

// skinKeeps is the sub-line of a setting the skin in force sets aside (themeRows, fontRow): it can
// still be changed, and is what the screen wears once the skin is off.
const skinKeeps = "Kept for when the skin is off"

// skinPreview is a skin the preview tests draw every screen in, whatever the config says (PREVIEW_SKIN);
// empty in the daemon.
var skinPreview string

// skin is the skin in force.
func skin() string { return skinChosen().value }

// drawnFont is the font the screen draws in: the skin's, or the one chosen.
func drawnFont() string {
	if f := skinChosen().font; f != "" {
		return f
	}
	return screenFont()
}

// setSkin saves the choice c and shows it in Home Assistant.
func setSkin(s *esphome.Select, c skinChoice) {
	if err := config.Set().Screen().Skin(c.value); err != nil {
		slog.Error("saving the skin failed", "err", err)
		return
	}
	skinKeptDrop()
	if s != nil {
		s.Set(c.label)
	}
}

// setSkinAt saves the choice at i of the list as it is now (the settings sheet's picker, drawn from
// it a frame ago).
func setSkinAt(s *esphome.Select, i int) {
	if list := skinList(); i >= 0 && i < len(list) {
		setSkin(s, list[i])
	}
}

// setSkinNamed saves the choice labeled label, found in one reading of the list (an add-on's skins
// can change it between two), and whether there was one.
func setSkinNamed(s *esphome.Select, label string) bool {
	for _, c := range skinList() {
		if c.label == label {
			setSkin(s, c)
			return true
		}
	}
	return false
}

// skinKeptDrop lets go what was kept for the skin that was in force, or for an add-on's pack that
// has changed: the frosted backdrop and the pack's pictures.
func skinKeptDrop() {
	frostDrop()
	skinPicturesDrop()
}

// skinSelect is the Home Assistant setting; wake redraws the screen in the new skin.
func skinSelect(wake func()) *esphome.Select {
	s := &esphome.Select{
		Base: esphome.Base{
			ObjectID: "screen_skin",
			Name:     "Screen skin",
			Icon:     "mdi:palette-swatch-variant",
			Category: esphome.CategoryConfig,
		},
		Options: skinOptions(),
	}
	s.OnCommand = func(v string) {
		if setSkinNamed(s, v) {
			wake()
		}
	}
	return s
}
