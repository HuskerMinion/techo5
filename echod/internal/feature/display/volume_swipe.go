//go:build !dot

package display

import (
	"log/slog"
	"math"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// Swipe for volume: on by default; off, a swipe up or down on the clock, on the pages its swipes reach
// (now playing, the weather) and on the Bluetooth page leaves the volume alone, for a screen in reach
// of hands that keep brushing it (#243). A Show's edges keep their swipes: down from the top is still
// the settings, up from the bottom still the deck. The volume buttons, Home Assistant and the Spot's ring
// menu are untouched.

// volumeSwipeOn is whether a swipe up or down changes the volume now.
func volumeSwipeOn() bool { return !config.Get().Screen.NoVolumeSwipe }

// swipeVolume is a swipe's step of the volume, while Swipe for volume is on.
func swipeVolume(step int) {
	if volumeSwipeOn() {
		adjustVolume(step)
	}
}

// adjustVolume moves the speaker's level; a test stands in for it.
var adjustVolume = func(step int) { media.Get().Adjust(step) }

// Now Playing following another player (home/follow.go): a swipe up or down on the page is that
// player's volume, the level shown is its own, and the level Home Assistant says it moved to, from
// there or the speaker's app, is shown as this device's is when it moves (#825). Only on the page:
// the clock, the strip, the volume buttons and the Spot's ring menu are this device's speaker still.
// A followed player that takes no volume, or says none, leaves the swipe this device's, as before.

// pageSwipeVolume is a swipe's step of the volume on the clock or a page its swipes reach, while
// Swipe for volume is on: the followed player's on Now Playing showing one, this device's otherwise.
func (d *Display) pageSwipeVolume(step int) {
	if !volumeSwipeOn() {
		return
	}
	if d.nowPlayingUp() {
		if level, ok := followVolumeStep(step); ok {
			d.followedVolumeMoved(level)
			return
		}
	}
	adjustVolume(step)
}

// followVolumeStep moves the followed player's volume, reporting false when there is none to move; a
// test stands in for it.
var followVolumeStep = func(step int) (float64, bool) { return home.Get().FollowVolumeStep(step) }

// followedVolumeHeard is Home Assistant saying the followed player's level moved: shown while the page
// is up, as a level of this device's own moved from Home Assistant is.
func (d *Display) followedVolumeHeard(level float64) {
	if d.nowPlayingUp() {
		d.followedVolumeMoved(level)
	}
}

// followedVolumeMoved shows the followed player's level, 0 to 1, for a moment, as a percentage.
func (d *Display) followedVolumeMoved(level float64) {
	d.mu.Lock()
	d.volume, d.volAt, d.volFollowed = int(math.Round(level*100)), time.Now(), true
	d.mu.Unlock()
	d.wake()
}

// followedVolumeOf is the top of the level shown: a followed player's percentage, or this device's
// steps.
func followedVolumeOf(followed bool) int {
	if followed {
		return 100
	}
	return media.VolumeSteps
}

// volumeSwipeSwitch is the Home Assistant switch for the setting.
func volumeSwipeSwitch() *esphome.Switch {
	s := &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "screen_volume_swipe",
			Name:     "Swipe for volume",
			Icon:     "mdi:gesture-swipe-vertical",
			Category: esphome.CategoryConfig,
		},
	}
	s.OnCommand = func(on bool) { setVolumeSwipe(s, on) }
	return s
}

// setVolumeSwipe saves the setting and tells Home Assistant.
func setVolumeSwipe(s *esphome.Switch, on bool) {
	if err := config.Set().Screen().NoVolumeSwipe(!on); err != nil {
		slog.Error("saving a setting failed", "setting", s.ObjectID, "err", err)
		s.Set(!config.Get().Screen.NoVolumeSwipe)
		return
	}
	s.Set(on)
	slog.Info("setting changed", "setting", s.ObjectID, "using", on)
}
