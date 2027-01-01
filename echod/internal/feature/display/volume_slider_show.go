//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The volume slider over Now Playing (#825): the speaker beside the page's forward button, or on the
// strip, opens it across the foot of the page. A tap along it, or a finger sliding along it, sets the
// level, shown as it moves; while the page follows another player that takes a volume it is that
// player's (volume_target.go), and its level follows what Home Assistant says. A tap anywhere off it, a
// swipe across (the back gesture), the page going, or volumeSliderIdle untouched puts it away.
//
// While it is up the touchscreen follows every moving finger (touch.SetFollow), as the dashboard's
// sliders have it, so a finger sliding along it is a Hold, Drags and a Release rather than a swipe.

// volumeSliderIdle is how long the slider stays up untouched: as long as the Spot's ring stays a jog
// wheel for a value, and a little more, since the Show's is opened to be looked at too.
var volumeSliderIdle = 5 * time.Second

// volumeDeviceEvery is the least time between two of this device's levels set while a finger slides:
// each is saved to the settings, and the level where the finger lifts is set whatever the time.
const volumeDeviceEvery = 250 * time.Millisecond

// volumeSlider is the slider's state: up (open, drawn on the last frame), when it was opened or last
// touched, whether follow mode was turned on for it, and a finger sliding along it (moving) at level.
// sentAt is when this device's level was last set from it. Under d.mu.
type volumeSlider struct {
	open   bool
	drawn  bool
	at     time.Time
	follow bool
	moving bool
	level  float64
	sentAt time.Time
}

// volumeSliderView is the slider's part of a scene.
type volumeSliderView struct {
	open   bool
	target volumeTarget
}

// openVolumeSlider puts the slider up.
func (d *Display) openVolumeSlider() {
	d.mu.Lock()
	turn := !d.vslider.open && !d.followWantedLocked()
	d.vslider = volumeSlider{open: true, at: time.Now(), follow: turn || d.vslider.follow}
	d.mu.Unlock()
	if turn {
		touch.Get().SetFollow(true)
	}
	d.wake()
	d.volumeSliderTimer()
}

// closeVolumeSlider puts it away, and follow mode back off if it turned it on.
func (d *Display) closeVolumeSlider() {
	d.mu.Lock()
	turn := d.closeVolumeSliderLocked()
	d.mu.Unlock()
	if turn {
		touch.Get().SetFollow(false)
	}
	d.wake()
}

// closeVolumeSliderLocked puts it away, reporting whether follow mode is to go back off. Called with
// d.mu held.
func (d *Display) closeVolumeSliderLocked() bool {
	turn := d.vslider.follow
	d.vslider = volumeSlider{}
	return turn && !d.followWantedLocked()
}

// volumeSliderTimer draws a frame once the slider has been idle long enough to go, so it goes then
// whether or not anything else is drawn meanwhile.
func (d *Display) volumeSliderTimer() {
	time.AfterFunc(volumeSliderIdle+50*time.Millisecond, d.wake)
}

// volumeSliderUp is whether the slider is up and on the screen: every finger is its then.
func (d *Display) volumeSliderUp() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.vslider.open && d.vslider.drawn
}

// volumeSliderScene puts the slider in a frame, or puts it away: it goes when the page or the strip it
// was opened on is not on the screen, when a turn starts, and after volumeSliderIdle untouched. t is the
// volume it sets. Called with d.mu held; it reports whether follow mode is to go back off.
func (d *Display) volumeSliderSceneLocked(s *scene, now time.Time, t volumeTarget) bool {
	v := &d.vslider
	if !v.open {
		return false
	}
	if !(s.nowPlaying || s.strip) || !pageIdle(s.phase) || s.showDrawer || s.showSheet ||
		(!v.moving && now.Sub(v.at) > volumeSliderIdle) {
		return d.closeVolumeSliderLocked()
	}
	v.drawn = true
	if v.moving {
		t.level = v.level // the finger's, ahead of the player saying so
	}
	s.volSlider = volumeSliderView{open: true, target: t}
	s.showVolume = false // the slider shows the level itself
	return false
}

// volumeSliderGesture is a finger while the slider is up: along it, the level; off it, away.
func (d *Display) volumeSliderGesture(g touch.Gesture) {
	if d.r == nil {
		d.closeVolumeSlider()
		return
	}
	d.mu.Lock()
	d.vslider.at = time.Now()
	moving, strip := d.vslider.moving, d.showingStrip
	d.mu.Unlock()
	panel, _ := d.r.volumeSliderRects(strip)
	at := image.Pt(g.X, g.Y)
	on := at.In(d.r.volumeSliderReach(strip))
	d.volumeSliderTimer()
	switch g.Kind {
	case touch.Tap:
		switch {
		case on:
			d.slideVolume(d.r.volumeSliderLevel(strip, g.X), true)
		case !at.In(panel):
			d.closeVolumeSlider()
		}
	case touch.Hold:
		switch {
		case on:
			level := d.r.volumeSliderLevel(strip, g.X)
			d.mu.Lock()
			d.vslider.moving, d.vslider.level = true, level
			d.mu.Unlock()
			d.slideVolume(level, false)
		case !at.In(panel):
			d.closeVolumeSlider() // a finger moving off it: put away, as a tap off it does
		}
	case touch.Drag:
		if moving {
			level := d.r.volumeSliderLevel(strip, g.X)
			d.mu.Lock()
			d.vslider.level = level
			d.mu.Unlock()
			d.slideVolume(level, false)
		}
	case touch.Release:
		if moving {
			level := d.r.volumeSliderLevel(strip, g.X)
			d.mu.Lock()
			d.vslider.moving = false
			d.mu.Unlock()
			d.slideVolume(level, true)
		}
	case touch.SwipeUp, touch.SwipeDown:
		// Only with follow mode off for it (something else had it on): the swipe's step, as on the page.
		step := 1.0 / media.VolumeSteps
		if g.Kind == touch.SwipeDown {
			step = -step
		}
		d.slideVolume(nowPlayingVolume().level+step, true)
	default:
		d.closeVolumeSlider()
	}
	d.wake()
}

// slideVolume sets what the slider sets to level: the followed player's (home sends it a few times a
// second at the most, and the last always), or this device's, set at most every volumeDeviceEvery while
// a finger slides and always as it lifts (final).
func (d *Display) slideVolume(level float64, final bool) {
	level = min(max(level, 0), 1)
	if setFollowVolume(level) {
		return
	}
	step := deviceStep(level)
	cur, muted := deviceVolume()
	d.mu.Lock()
	due := final || time.Since(d.vslider.sentAt) >= volumeDeviceEvery
	if due && step != cur {
		d.vslider.sentAt = time.Now()
	}
	d.mu.Unlock()
	if due && step != cur {
		setDeviceVolume(step, muted && step > cur)
	}
}

// volumeSliderRects are the slider's card, across the foot of the page over its buttons, and its
// track. The card stops short of the modern page's bar, which stays where it is; over the strip it is
// as wide as the strip, which it covers.
func (r *renderer) volumeSliderRects(strip bool) (panel, track image.Rectangle) {
	panel = image.Rect(r.margin, r.h-r.s(136), r.w-r.margin, r.h-r.s(14))
	if strip {
		b := r.stripRect()
		panel.Min.X, panel.Max.X, panel.Max.Y = b.Min.X, b.Max.X, b.Max.Y
	}
	y := panel.Min.Y + r.s(84)
	track = image.Rect(panel.Min.X+r.s(40), y-r.s(7), panel.Max.X-r.s(40), y+r.s(7))
	return panel, track
}

// volumeSliderReach is what a finger on the track hits: the lower part of the card, end to end.
func (r *renderer) volumeSliderReach(strip bool) image.Rectangle {
	panel, track := r.volumeSliderRects(strip)
	return image.Rect(panel.Min.X, track.Min.Y-r.s(30), panel.Max.X, panel.Max.Y)
}

// volumeSliderLevel is the level a finger at x is over, the ends past the track's ends.
func (r *renderer) volumeSliderLevel(strip bool, x int) float64 {
	_, track := r.volumeSliderRects(strip)
	if track.Dx() <= 0 {
		return 0
	}
	f := float64(x-track.Min.X) / float64(track.Dx())
	return float64(int(min(max(f, 0), 1)*100+0.5)) / 100
}

// volumeSlider draws the slider: the speaker and whose volume it is (the followed player's name, or
// Volume), the level as a percentage, and the track with its knob. On the modern page it takes that
// page's own colors, as its buttons do.
func (r *renderer) volumeSlider(s scene) {
	t := s.volSlider.target
	panel, track := r.volumeSliderRects(s.strip)
	card, edge, rail, lit, knob, ink, accent := shift(walnut, 6), ember, ember, amber, cream, cream, amber
	if s.modernMusic {
		card, rail = color.RGBA{24, 31, 40, 255}, color.RGBA{44, 56, 70, 255}
		edge, ink = rail, color.RGBA{242, 246, 250, 255}
		lit, accent, knob = color.RGBA{163, 226, 211, 255}, color.RGBA{163, 226, 211, 255}, ink
	}
	rad := float64(r.s(16))
	r.card(panel, rad, card)
	r.roundStroke(panel, r.cardRadius(panel, rad), 2, edge)

	icon := "volume-high"
	if t.muted {
		icon = "volume-off"
	}
	head := image.Rect(track.Min.X, panel.Min.Y+r.s(12), track.Min.X+r.s(36), panel.Min.Y+r.s(48))
	r.mdiIconIn(icon, head, 32, accent)
	name := tr("volume")
	if t.followed {
		name = t.name
	}
	pct := fmt.Sprintf("%d%%", int(t.level*100+0.5))
	x := head.Max.X + r.s(12)
	room := track.Max.X - r.width(r.body, pct) - r.s(24) - x
	base := head.Min.Y + head.Dy()/2 + r.s(12)
	r.text(r.body, r.clipTo(r.body, name, room), x, base, ink)
	r.text(r.body, pct, track.Max.X-r.width(r.body, pct), base, ink)

	r.roundFill(track, float64(track.Dy())/2, rail, rail)
	fill := int(float64(track.Dx()) * min(max(t.level, 0), 1))
	if fill > 0 {
		on := image.Rect(track.Min.X, track.Min.Y, track.Min.X+fill, track.Max.Y)
		r.roundFill(on, float64(on.Dy())/2, lit, lit)
	}
	r.disc(track.Min.X+fill, (track.Min.Y+track.Max.Y)/2, r.s(18), knob)
}

// The ways the slider sets the target; tests put their own in.
var (
	setFollowVolume = func(level float64) bool { return home.Get().SetFollowVolume(level) }
	// setDeviceVolume sets this device's level, unmuting it first when unmute says: somebody turning a
	// muted speaker up wants to hear it, as a volume press does (media.Player.Adjust).
	setDeviceVolume = func(step int, unmute bool) {
		if unmute {
			media.Get().Mute(false)
		}
		media.Get().Set(step)
	}
)
