//go:build !dot && !spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// sliderTargets stands in for what the slider sets: a followed player (when followed is set) whose
// level is *level, and this device at step, muted or not. What is set either way is kept.
type sliderTargets struct {
	followed bool
	level    float64
	step     int
	muted    bool
	sentTo   []float64 // followed levels set
	steps    []int     // this device's steps set
	unmuted  []bool    // with each step, whether it was unmuted first
}

func stubSliderTargets(t *testing.T, st *sliderTargets) {
	t.Helper()
	wasNow, wasSet, wasDev, wasSetDev := followVolumeNow, setFollowVolume, deviceVolume, setDeviceVolume
	followVolumeNow = func() (home.FollowedVolume, bool) {
		return home.FollowedVolume{Name: "Kitchen", Level: st.level}, st.followed
	}
	setFollowVolume = func(level float64) bool {
		if !st.followed {
			return false
		}
		st.sentTo = append(st.sentTo, level)
		st.level = level
		return true
	}
	deviceVolume = func() (int, bool) { return st.step, st.muted }
	setDeviceVolume = func(step int, unmute bool) {
		st.steps, st.unmuted = append(st.steps, step), append(st.unmuted, unmute)
		st.step = step
		if unmute {
			st.muted = false
		}
	}
	t.Cleanup(func() {
		followVolumeNow, setFollowVolume, deviceVolume, setDeviceVolume = wasNow, wasSet, wasDev, wasSetDev
	})
}

// sliderDisplay is the Now Playing page up, idle, with the slider's targets stood in for.
func sliderDisplay(t *testing.T, st *sliderTargets) *Display {
	t.Helper()
	d, _ := volumeSwipeDisplay(t)
	stubSliderTargets(t, st)
	d.showingPlaying = true
	t.Cleanup(func() { touch.Get().SetFollow(false) })
	return d
}

// drawSlider is a frame's part for the slider: put in the scene, or put away.
func drawSlider(d *Display, now time.Time) scene {
	s := scene{phase: "idle", nowPlaying: d.showingPlaying, strip: d.showingStrip}
	d.mu.Lock()
	d.volumeSliderSceneLocked(&s, now, nowPlayingVolume())
	d.mu.Unlock()
	return s
}

// trackAt is a point on the slider's track at level.
func trackAt(d *Display, level float64) touch.Gesture {
	_, track := d.r.volumeSliderRects(false)
	return touch.Gesture{X: track.Min.X + int(level*float64(track.Dx())), Y: (track.Min.Y + track.Max.Y) / 2}
}

func gestureAs(g touch.Gesture, k touch.Kind) touch.Gesture { g.Kind = k; return g }

// A tap on the speaker beside forward opens the slider over the page, and while the page follows a
// player that takes a volume the slider is that player's: named for it, at its level, and a finger
// sliding along it sets it as it goes, the level where it lifts last (#825).
func TestTheSpeakerOpensASliderForTheFollowedPlayer(t *testing.T) {
	st := &sliderTargets{followed: true, level: 0.3}
	d := sliderDisplay(t, st)
	b := d.r.volumeButton(false, "")
	d.gesture(touch.Gesture{Kind: touch.Tap, X: b.Min.X + b.Dx()/2, Y: b.Min.Y + b.Dy()/2})
	if !d.vslider.open {
		t.Fatal("a tap on the speaker did not open the slider")
	}
	s := drawSlider(d, time.Now())
	if !s.volSlider.open || !s.volSlider.target.followed || s.volSlider.target.name != "Kitchen" || s.volSlider.target.level != 0.3 {
		t.Fatalf("slider %+v, want the Kitchen's at 0.3", s.volSlider)
	}

	d.gesture(gestureAs(trackAt(d, 0.4), touch.Hold))
	d.gesture(gestureAs(trackAt(d, 0.5), touch.Drag))
	if s := drawSlider(d, time.Now()); s.volSlider.target.level != 0.5 {
		t.Errorf("under the finger the slider shows %v, want 0.5", s.volSlider.target.level)
	}
	d.gesture(gestureAs(trackAt(d, 0.62), touch.Drag))
	d.gesture(gestureAs(trackAt(d, 0.7), touch.Release))
	if n := len(st.sentTo); n != 4 || st.sentTo[n-1] != 0.7 {
		t.Errorf("levels set %v, want four ending at the lift's 0.7", st.sentTo)
	}
	if len(st.steps) != 0 {
		t.Errorf("this device's volume was set too: %v", st.steps)
	}

	// The player's level moving in Home Assistant, or in its app, is what the slider shows.
	st.level = 0.25
	if s := drawSlider(d, time.Now()); s.volSlider.target.level != 0.25 {
		t.Errorf("the slider shows %v after the player went to 0.25", s.volSlider.target.level)
	}
	// A tap along it sets the level there.
	d.gesture(gestureAs(trackAt(d, 0.9), touch.Tap))
	if st.sentTo[len(st.sentTo)-1] != 0.9 || !d.vslider.open {
		t.Errorf("a tap on the track set %v (open %v), want 0.9 and still open", st.sentTo, d.vslider.open)
	}
}

// The slider goes on a tap off it, on a swipe across (the back gesture), on a finger moving off it,
// when the page goes, and after volumeSliderIdle untouched (#825).
func TestTheVolumeSliderGoes(t *testing.T) {
	st := &sliderTargets{followed: true, level: 0.3}
	d := sliderDisplay(t, st)
	open := func() {
		d.openVolumeSlider()
		drawSlider(d, time.Now())
		if !d.volumeSliderUp() {
			t.Fatalf("the slider is not up: %+v", d.vslider)
		}
	}
	for _, g := range []touch.Gesture{
		{Kind: touch.Tap, X: 480, Y: 40},
		{Kind: touch.SwipeRight, X: 480, Y: 400},
		{Kind: touch.Hold, X: 480, Y: 60},
	} {
		open()
		d.gesture(g)
		if d.vslider.open {
			t.Errorf("still open after %v", g)
		}
	}
	if len(st.sentTo) != 0 {
		t.Errorf("putting it away set %v", st.sentTo)
	}

	open()
	if s := drawSlider(d, time.Now().Add(volumeSliderIdle+time.Second)); s.volSlider.open || d.vslider.open {
		t.Error("still open after it was left alone")
	}
	open()
	d.showingPlaying = false
	if s := drawSlider(d, time.Now()); s.volSlider.open || d.vslider.open {
		t.Error("still open with the page gone")
	}
	d.showingPlaying = true
	open()
	d.mu.Lock()
	following := d.followWantedLocked()
	d.mu.Unlock()
	if !following {
		t.Error("the touchscreen is not following fingers for the slider")
	}
}

// With nothing followed, or a followed player that takes no volume, the slider is this device's own
// volume, in its steps; moved up on a muted speaker, it unmutes it, and moved down it leaves it muted
// (#825). The strip's speaker opens it too.
func TestTheVolumeSliderIsThisDevicesOtherwise(t *testing.T) {
	st := &sliderTargets{step: 9, muted: true}
	d := sliderDisplay(t, st)
	d.showingPlaying, d.showingStrip = false, true
	b := d.r.stripVolume(false)
	d.gesture(touch.Gesture{Kind: touch.Tap, X: b.Min.X + b.Dx()/2, Y: b.Min.Y + b.Dy()/2})
	if !d.vslider.open {
		t.Fatal("a tap on the strip's speaker did not open the slider")
	}
	if s := drawSlider(d, time.Now()); s.volSlider.target.followed || s.volSlider.target.level != 0.3 || !s.volSlider.target.muted {
		t.Fatalf("slider %+v, want this device's 9 of 30, muted", s.volSlider.target)
	}
	_, track := d.r.volumeSliderRects(true)
	at := func(level float64, k touch.Kind) touch.Gesture {
		return touch.Gesture{Kind: k, X: track.Min.X + int(level*float64(track.Dx())), Y: (track.Min.Y + track.Max.Y) / 2}
	}
	d.gesture(at(0.2, touch.Tap))
	if len(st.steps) != 1 || st.steps[0] != 6 || st.unmuted[0] || !st.muted {
		t.Errorf("down to 6: steps %v unmuted %v muted %v, want 6, still muted", st.steps, st.unmuted, st.muted)
	}
	d.gesture(at(0.5, touch.Tap))
	if len(st.steps) != 2 || st.steps[1] != 15 || !st.unmuted[1] || st.muted {
		t.Errorf("up to 15: steps %v unmuted %v, want 15 and unmuted", st.steps, st.unmuted)
	}

	// Sliding, this device's level is set a few times a second at the most, and where the finger lifts.
	d.gesture(at(0.6, touch.Hold))
	d.gesture(at(0.7, touch.Drag))
	d.gesture(at(0.8, touch.Drag))
	d.gesture(at(0.9, touch.Release))
	if n := len(st.steps); st.steps[n-1] != 27 || n > 4 {
		t.Errorf("steps while sliding %v, want few, ending at 27", st.steps[2:])
	}
}

// The speaker beside forward stays clear of Library, whatever the word for it, on the Show 5 and the
// Show 8, and of the three; the modern page's four buttons fit their column (#825).
func TestTheVolumeButtonFits(t *testing.T) {
	for _, sz := range []image.Point{{showWide, showHigh}, {show8Wide, show8High}, {skylightWide, skylightHigh}} {
		r := newRenderer(image.NewRGBA(image.Rectangle{Max: sz}))
		_, _, next := r.transportButtons()
		for lang, w := range libWords {
			vol := r.volumeButton(false, w[libWordLibrary])
			lib := r.libraryButton(w[libWordLibrary], false)
			if r.buttonReach(vol).Overlaps(r.buttonReach(lib)) || vol.Min.X <= next.Max.X || vol.Dx() < r.s(36) {
				t.Errorf("%v %q: speaker %v, forward %v, Library %v", sz, lang, vol, next, lib)
			}
		}
		_, details := r.modernMusicLayout()
		if vol := r.volumeButton(true, ""); vol.Max.X > details.Max.X {
			t.Errorf("%v: the modern page's speaker %v is outside its column %v", sz, vol, details)
		}
		_, _, _, x := r.stripButtons()
		if vol := r.stripVolume(true); vol.Overlaps(x) || !vol.In(r.stripRect()) {
			t.Errorf("%v: the strip's speaker %v meets its X %v", sz, vol, x)
		}
	}
}
