//go:build spot

package display

import (
	"image/color"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// Now Playing's volume on the round face (#825): the speaker beside the picture turns the ring into a
// jog wheel for it, as the dial's Volume does for this device's (modeMusicVolume). While the face
// follows another player that takes a volume it is that player's, named and shown as a percentage of
// its volume_level as Home Assistant says it; otherwise this device's, in its steps. A tap, or jogIdle
// untouched, goes back to the face.

// The speaker, right of the picture, level with its middle: clear of the ring at the rim and of the
// time above.
const speakerX, speakerY, speakerR = center + 118.0, 200.0, 22.0

// onSpeaker reports whether a tap at x, y is on the speaker.
func onSpeaker(x, y int) bool {
	dx, dy := float64(x)-speakerX, float64(y)-speakerY
	return dx*dx+dy*dy <= (speakerR+8)*(speakerR+8)
}

// musicVolumeBy turns Now Playing's volume by steps of this device's range: the followed player's, or
// this device's own (unmuted by the turn up, as a volume press does).
func musicVolumeBy(steps int) {
	if _, ok := followVolumeStep(steps); ok {
		return
	}
	adjustVolume(steps)
}

// musicVolumeShown is the level the ring shows for t, and its top: a followed player's percentage, or
// this device's steps.
func musicVolumeShown(t volumeTarget) (level, top int) {
	if t.followed {
		return int(math.Round(t.level * 100)), 100
	}
	return deviceStep(t.level), media.VolumeSteps
}

// speakerMark is a small loudspeaker with two waves, centered at x, y.
func (r *roundRenderer) speakerMark(x, y float64, c color.RGBA) {
	r.line(x-11, y, x-6, y, 8, c)
	r.triangle(x-8, y, x+1, y-10, x+1, y+10, c)
	r.ringAt(x+2, y, 7, 9, 0.3*math.Pi, 0.7*math.Pi, c)
	r.ringAt(x+2, y, 12, 14, 0.3*math.Pi, 0.7*math.Pi, c)
}
