//go:build !dot

package display

import (
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// What Now Playing's volume control sets (#825): the Show's slider, opened from the speaker on the page
// or the strip, and the Spot's ring, opened from the speaker on its face. While the page follows another
// player that takes a volume (home.FollowVolumeNow), it is that player's, shown from its volume_level as
// Home Assistant says it; otherwise it is this device's own speaker, so the control is there either way.

// volumeTarget is the volume a control on Now Playing sets now: the followed player's (followed, with
// its name), or this device's; its level from 0 to 1, and whether it is muted.
type volumeTarget struct {
	followed bool
	name     string
	level    float64
	muted    bool
}

// The ways the target is read and set; tests put their own in.
var (
	followVolumeNow = func() (home.FollowedVolume, bool) { return home.Get().FollowVolumeNow() }
	setFollowVolume = func(level float64) bool { return home.Get().SetFollowVolume(level) }
	deviceVolume    = func() (step int, muted bool) { return media.Get().Volume(), media.Get().Muted() }
	// setDeviceVolume sets this device's level, unmuting it first when unmute says: somebody turning a
	// muted speaker up wants to hear it, as a volume press does (media.Player.Adjust).
	setDeviceVolume = func(step int, unmute bool) {
		if unmute {
			media.Get().Mute(false)
		}
		media.Get().Set(step)
	}
)

// nowPlayingVolume is the volume a control on Now Playing sets now.
func nowPlayingVolume() volumeTarget {
	if v, ok := followVolumeNow(); ok {
		return volumeTarget{followed: true, name: v.Name, level: v.Level, muted: v.Muted}
	}
	step, muted := deviceVolume()
	return volumeTarget{level: float64(step) / media.VolumeSteps, muted: muted}
}

// deviceStep is a level from 0 to 1 as this device's steps.
func deviceStep(level float64) int {
	return int(math.Round(min(max(level, 0), 1) * media.VolumeSteps))
}
