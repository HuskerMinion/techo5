//go:build !dot && !spot

package display

import (
	"log/slog"
	"math"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
)

// Video brightness: a screen kept low, as a clock in a kitchen is, is too dark to watch something on. While
// a video is on it the screen is lit at least this much, day and night, and goes back when the video ends.
// Somebody who sets it asks for it: it comes after the night's own rule for a video (relightMode), and wins.

// watching is whether a video is on the screen, by its phase (a question about one is not). A variable for
// tests.
var watching = func() bool {
	st := video.Get().State()
	return st.Active() && st.Phase != video.Asking
}

// videoLight is the backlight for a target worked out without the video: no less than pct, the setting,
// while one is on.
func videoLight(target float64, on bool, pct int) float64 {
	if !on || pct <= 0 {
		return target
	}
	return math.Max(target, float64(min(pct, 100))*screen.BacklightMax/100)
}

// videoRaises is whether the screen is to be lit for a video: one is on, and the setting is not 0.
func videoRaises() bool { return config.Get().Screen.VideoBrightness > 0 && watching() }

// videoLightChanged is whether a video has come or gone since the backlight's level was last worked out. It
// only compares: relightMode, which lights the screen, is what sets videoRaised, so a video that ends
// before the next settle tick is still seen to have gone.
func (d *Display) videoLightChanged() bool {
	raise := videoRaises()
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.on && raise != d.videoRaised
}

func videoBrightnessNumber(d *Display) *esphome.Number {
	n := &esphome.Number{
		Base: esphome.Base{
			ObjectID: "screen_video_brightness",
			Name:     "Video brightness",
			Icon:     "mdi:brightness-6",
			Category: esphome.CategoryConfig,
		},
		Min: 0, Max: 100, Step: 5, Unit: "%",
		Mode: esphome.NumberBox,
	}
	n.OnCommand = func(v float32) { d.setVideoBrightness(int(math.Round(float64(v)))) }
	return n
}

// setVideoBrightness saves the setting, tells Home Assistant and relights, for a video that is on.
func (d *Display) setVideoBrightness(pct int) {
	if err := config.Set().Screen().VideoBrightness(pct); err != nil {
		slog.Error("saving a setting failed", "setting", "screen_video_brightness", "err", err)
	} else {
		slog.Info("setting changed", "setting", "screen_video_brightness", "using", config.Get().Screen.VideoBrightness)
	}
	d.videoLightNum.Set(float32(config.Get().Screen.VideoBrightness))
	if watching() {
		d.relightNow()
	}
}
