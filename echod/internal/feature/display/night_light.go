//go:build !dot

package display

import (
	"image/color"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// atNightChoice is one of the Screen at night choices: its name, and the settings it is.
type atNightChoice struct {
	label      string
	light, red bool // config Screen.NightLight and Screen.NightRed
	dark       bool // config Screen.NightDark: the Spot's Screen off
}

// atNightOptions are atNightChoices' names, as the screen and Home Assistant list them. The choices are
// each device's own: the Show's go dark, leave a night light or leave only the clock; the Spot's dim,
// leave only the clock or go dark.
var atNightOptions = func() []string {
	out := make([]string, len(atNightChoices))
	for i, c := range atNightChoices {
		out[i] = c.label
	}
	return out
}()

func atNightIndex() int {
	sc := config.Get().Screen
	for i, c := range atNightChoices {
		if c.light == sc.NightLight && c.red == (sc.NightLight && sc.NightRed) && c.dark == (!sc.NightLight && sc.NightDark) {
			return i
		}
	}
	return 0
}

// nightClockOn is whether the night is the red clock alone.
func nightClockOn() bool {
	sc := config.Get().Screen
	return sc.NightLight && sc.NightRed
}

var (
	// nightRed is the night clock's lit red: dim, so with the backlight at the night light's level it
	// reads across a dark room without lighting it.
	nightRed = color.RGBA{150, 14, 0, 255}
	// nightGhost is an LED segment that is not lit, faint, as on a real LED clock.
	nightGhost = color.RGBA{26, 3, 0, 255}
	// The flip clock is not red: charcoal cards, a shade lighter above the split than below it, the
	// hinges at their sides, and dim off-white digits.
	flipTop   = color.RGBA{36, 36, 35, 255}
	flipLower = color.RGBA{27, 27, 26, 255}
	flipHinge = color.RGBA{52, 52, 50, 255}
	flipInk   = color.RGBA{158, 152, 140, 255}
	flipSplit = color.RGBA{0, 0, 0, 255}
)

// clockInk is what the LED and flip clocks are drawn in: the night's colors, or a day clock style's
// taken from the theme (render_styles.go).
type clockInk struct {
	lit, ghost           color.RGBA // an LED segment on and off
	cardTop, cardLower   color.RGBA // a flip card above and below its split
	hinge, figure, split color.RGBA
}

// nightInk is the night clock's default ink (level 3).
var nightInk = clockInk{nightRed, nightGhost, flipTop, flipLower, flipHinge, flipInk, flipSplit}

// Night clock brightness scales the night clock's own pixel colors without changing the backlight.
// Level 3 is the default (1.0x), matching nightInk verbatim.
const (
	nightBrightnessMin     = 1
	nightBrightnessMax     = 5
	nightBrightnessDefault = 3
)

var (
	nightBrightnessFactors = [nightBrightnessMax]float64{0.6, 0.8, 1.0, 1.35, 1.7}
	nightBrightnessOptions = []string{"1", "2", "3", "4", "5"}
	nightInks              = func() [nightBrightnessMax]clockInk {
		var out [nightBrightnessMax]clockInk
		for i, f := range nightBrightnessFactors {
			out[i] = scaleClockInk(nightInk, f)
		}
		return out
	}()
)

func scaleNightChannel(v uint8, factor float64) uint8 {
	n := math.Round(float64(v) * factor)
	if n <= 0 {
		return 0
	}
	if n >= 255 {
		return 255
	}
	return uint8(n)
}

func scaleNightColor(c color.RGBA, factor float64) color.RGBA {
	if factor == 1.0 {
		return c
	}
	return color.RGBA{
		R: scaleNightChannel(c.R, factor),
		G: scaleNightChannel(c.G, factor),
		B: scaleNightChannel(c.B, factor),
		A: c.A,
	}
}

func scaleClockInk(base clockInk, factor float64) clockInk {
	if factor == 1.0 {
		return base
	}
	return clockInk{
		lit:       scaleNightColor(base.lit, factor),
		ghost:     scaleNightColor(base.ghost, factor),
		cardTop:   scaleNightColor(base.cardTop, factor),
		cardLower: scaleNightColor(base.cardLower, factor),
		hinge:     scaleNightColor(base.hinge, factor),
		figure:    scaleNightColor(base.figure, factor),
		split:     scaleNightColor(base.split, factor),
	}
}

// nightBrightnessLevel returns v if it is in 1..5, or the default level 3 otherwise.
func nightBrightnessLevel(v int) int {
	if v < nightBrightnessMin || v > nightBrightnessMax {
		return nightBrightnessDefault
	}
	return v
}

func nightBrightnessSet() int {
	return nightBrightnessLevel(config.Get().Screen.NightClockBrightness)
}

func nightBrightnessIndex() int { return nightBrightnessSet() - 1 }

func nightBrightnessLabel() string { return nightBrightnessOptions[nightBrightnessIndex()] }

func nightBrightnessPicker() (pickerView, bool) {
	return pickerView{title: tr("night_clock_digits"), opts: nightBrightnessOptions, cur: nightBrightnessIndex()}, true
}

// nightClockInk returns the precomputed night clock ink for level (1..5; unknown/missing reads as 3).
func nightClockInk(level int) clockInk {
	return nightInks[nightBrightnessLevel(level)-1]
}

// The night clock's styles, as they are stored (render_night.go draws them).
const (
	nightStylePlain = ""
	nightStyleLED   = "led"
	nightStyleFlip  = "flip"
)

// nightStyleOptions are the night clock's looks, as the screen and Home Assistant name them, in the order
// of nightStyles.
var (
	nightStyleOptions = []string{"Red", "Red LED", "Flip"}
	nightStyles       = []string{nightStylePlain, nightStyleLED, nightStyleFlip}
)

func nightStyleIndex() int {
	v := config.Get().Screen.NightClockStyle
	for i, s := range nightStyles {
		if s == v {
			return i
		}
	}
	return 0
}

func nightStyleLabel() string { return nightStyleOptions[nightStyleIndex()] }

func nightStylePicker() (pickerView, bool) {
	return pickerView{title: tr("night_clock"), opts: nightStyleOptions, cur: nightStyleIndex()}, true
}
