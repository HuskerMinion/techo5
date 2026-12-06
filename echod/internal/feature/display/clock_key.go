//go:build !dot && !spot

package display

import (
	"fmt"
	"image/color"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
)

// clockFrameKey is what a frame of the plain clock shows, or "" when the frame is more than the clock
// page: two frames with the same key look the same, but for the weather art's rain or snow, which
// skyAgain lays over the frame kept. It is the whole scene, as the deck's key is the deck's: the
// scene is everything a frame is drawn from, the time included, so whatever changes on the page
// changes the key. The time is taken to the second, which every clock style is safe with; to the
// minute only where the page is known to show nothing by the second (minuteClock), which is where
// the frames a second apart stop being drawn again.
//
// Fields that point somewhere print as the address, so a picture drawn again in place would not change
// the key: the weather art is, and its version is in the key for that. Anything else that changes
// without a new scene is caught by the frame loop drawing everything at least every artStep.
func clockFrameKey(s scene) string {
	if s.phase != "idle" || skyCovered(s) || s.streaming || s.listening || s.notifyPulse > 0 || s.eq != nil ||
		s.sunrise > 0 || s.redClock || s.nowPlaying || s.showVideo || s.showDeck || s.showVideoAsk ||
		s.portal != nil || s.qrscan != nil || s.camtest != nil {
		return ""
	}
	k := s
	k.now = s.now.Truncate(time.Second)
	if minuteClock(s) {
		k.now = s.now.Truncate(time.Minute)
	}
	art, _ := artVersion(s.slideshow)
	return fmt.Sprintf("%+v|%d|%v|%s|%d|%d", k, art, [5]color.RGBA{walnut, amber, cream, dim, ember},
		drawnFont(), fonts.Generation(), textSize())
}

// minuteClock is a clock page that changes only with the minute: the Weather style over a photo or the
// weather art (a moving background, Glow's, has neither), with no timer counting down on it. Checked
// by reading what it draws; another style joins once it has been read the same way.
func minuteClock(s scene) bool {
	return s.style.style() == styleWeather && s.slideshow != nil && len(runningTimers(s)) == 0
}
