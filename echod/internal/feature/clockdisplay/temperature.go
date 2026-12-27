package clockdisplay

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/segclock"
	"github.com/HuskerMinion/techo5/echod/internal/lib/triggers"
)

// tempShow is how long the temperature outside stays on the readout after a question about the weather:
// half as long as a screen keeps its forecast up (feature/display's weatherShow), one number being read
// at a glance.
const tempShow = 15 * time.Second

// weatherAsked has the readout show the temperature from now, for tempShow. A timer's countdown stays
// over it, and so does the time when the temperature is not known.
func (d *Display) weatherAsked() {
	until := d.now().Add(tempShow)
	d.mu.Lock()
	d.tempUntil = until
	d.mu.Unlock()
	d.poke()
}

// tempText is a temperature as the readout shows it, from the weather's own text for it ("9.4°", "75°",
// "-3.2°"): whole degrees and the degree sign, put to the right ("9°", "75°", "-3°"). The readout has no
// decimal point. Empty for one that is not a number, or is too long for four digits.
func tempText(reading string) string {
	f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(reading), "°"), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return ""
	}
	// Adding zero turns the -0 that rounding gives into 0.
	text := strconv.FormatFloat(math.Round(f)+0, 'f', 0, 64) + "°"
	if segclock.Check(text) != nil {
		return ""
	}
	return text
}

// listenWeather hears each new thing said that asks about the weather (lib/triggers, the words a screen
// opens its forecast on), in the device's language. A question about a room's temperature is not one.
// The hook runs on the conversation's goroutine, so f must not block.
func listenWeather(f func()) func() {
	var last string
	return voice.Changed.Listen(func(s voice.State) {
		heard := s.Heard
		if heard == last {
			return
		}
		last = heard
		if heard != "" && triggers.AboutWeather(heard, config.Get().Screen.Language) {
			f()
		}
	})
}
