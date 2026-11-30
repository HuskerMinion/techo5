//go:build spot

package display

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// spotFollowDisplay is a lit, idle face with the volume's steps counted rather than taken, showing Now
// Playing when playing is set (a station just asked for keeps the face, as the radio's cue does).
func spotFollowDisplay(t *testing.T, playing bool) (*Display, *[]int) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	steps := []int{}
	was := adjustVolume
	adjustVolume = func(step int) { steps = append(steps, step) }
	t.Cleanup(func() { adjustVolume = was })
	d := &Display{r: newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side))), on: true, clockUp: true,
		poke: make(chan struct{}, 1), view: voice.State{Phase: "idle"}}
	d.volumeSwipeSw = volumeSwipeSwitch()
	if playing {
		d.radioCue = time.Now()
	}
	return d, &steps
}

// On the Spot's Now Playing face a swipe up or down is the followed player's volume when the face shows
// one that takes a volume, shown as its percentage; one that takes none, and the clock, leave the
// swipe this device's (#825).
func TestASwipeOnTheSpotsFollowedFaceIsThatPlayersVolume(t *testing.T) {
	d, steps := spotFollowDisplay(t, true)
	asked := followSteps(t, 0.6, true)
	d.gesture(touch.Gesture{Kind: touch.SwipeUp, X: center, Y: center})
	d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: center, Y: center})
	if len(*asked) != 2 || (*asked)[0] != +1 || (*asked)[1] != -1 || len(*steps) != 0 {
		t.Errorf("followed steps %v and this device's %v, want [1 -1] and none", *asked, *steps)
	}
	if !d.volFollowed || d.volume != 60 {
		t.Errorf("shown %d (followed %v), want the followed 60", d.volume, d.volFollowed)
	}
	d.followedVolumeHeard(0.35)
	if d.volume != 35 {
		t.Errorf("a level moved in Home Assistant shows %d, want 35", d.volume)
	}

	d, steps = spotFollowDisplay(t, true)
	asked = followSteps(t, 0, false)
	d.gesture(touch.Gesture{Kind: touch.SwipeUp, X: center, Y: center})
	if len(*asked) != 1 || len(*steps) != 1 || d.volFollowed {
		t.Errorf("no followed volume: followed asked %v, this device stepped %v", *asked, *steps)
	}

	d, steps = spotFollowDisplay(t, false)
	asked = followSteps(t, 0.6, true)
	d.gesture(touch.Gesture{Kind: touch.SwipeUp, X: center, Y: center})
	d.followedVolumeHeard(0.4)
	if len(*asked) != 0 || len(*steps) != 1 || d.volFollowed {
		t.Errorf("on the clock: followed asked %v, this device stepped %v", *asked, *steps)
	}
}

// The speaker beside the picture on the Spot's Now Playing turns the ring into a jog wheel for the
// volume: the followed player's while the face follows one that takes a volume, this device's
// otherwise; a tap goes back to the face (#825).
func TestTheSpotsSpeakerOpensTheVolumeRing(t *testing.T) {
	d, steps := spotFollowDisplay(t, true)
	asked := followSteps(t, 0.5, true)
	t.Cleanup(func() { touch.Get().SetFollow(false) })
	d.gesture(touch.Gesture{Kind: touch.Tap, X: int(speakerX), Y: int(speakerY)})
	if !d.menuOpen || d.menuMode != modeMusicVolume {
		t.Fatalf("menu %v mode %v, want the volume ring", d.menuOpen, d.menuMode)
	}
	d.jogBy(modeMusicVolume, +2)
	d.jogBy(modeMusicVolume, -1)
	if len(*asked) != 2 || (*asked)[0] != 2 || (*asked)[1] != -1 || len(*steps) != 0 {
		t.Errorf("followed steps %v and this device's %v, want [2 -1] and none", *asked, *steps)
	}
	if lv, top := musicVolumeShown(volumeTarget{followed: true, level: 0.43}); lv != 43 || top != 100 {
		t.Errorf("a followed level shows %d of %d, want 43 of 100", lv, top)
	}
	if lv, top := musicVolumeShown(volumeTarget{level: 0.5}); lv != 15 || top != 30 {
		t.Errorf("this device's level shows %d of %d, want 15 of 30", lv, top)
	}
	d.gesture(touch.Gesture{Kind: touch.Tap, X: center, Y: center})
	if d.menuOpen {
		t.Error("a tap did not put the ring away")
	}

	followSteps(t, 0, false)
	d.jogBy(modeMusicVolume, +1)
	if len(*steps) != 1 || (*steps)[0] != 1 {
		t.Errorf("with no followed volume this device stepped %v, want [1]", *steps)
	}
}
