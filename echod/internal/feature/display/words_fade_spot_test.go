//go:build spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// The words over a photo come in between the face without them and the face with them.
func TestWordsOverAPhotoFadeInOnTheSpot(t *testing.T) {
	photo := image.NewRGBA(image.Rect(0, 0, side, side))
	for i := range photo.Pix {
		photo.Pix[i] = uint8(i/4%7*20 + 80)
		if i%4 == 3 {
			photo.Pix[i] = 255
		}
	}
	at := time.Date(2026, 10, 17, 9, 41, 12, 0, time.Local)
	caps := []home.PhotoCaption{{When: time.Date(2019, 6, 15, 14, 30, 0, 0, time.UTC), Place: "Springfield, Ohio"}}
	title := home.CollageTitle("en", []int{2023, 2020})
	for name, s := range map[string]roundScene{
		"captions":           {now: at, phase: "idle", slideshowScreensaver: photo, slideshowCaptions: caps},
		"captions, no clock": {now: at, phase: "idle", slideshowScreensaver: photo, slideshowOverlay: config.SlideshowOverlayOff, slideshowCaptions: caps},
		"collage":            {now: at, phase: "idle", slideshowScreensaver: photo, slideshowCollageTitle: title},
		"background collage": {now: at, phase: "idle", slideshow: photo, slideshowCollageTitle: title},
	} {
		draw := func(short int, words bool) *image.RGBA {
			img := image.NewRGBA(image.Rect(0, 0, side, side))
			s := s
			s.photoWordsShort = short
			if !words {
				s.slideshowCaptions, s.slideshowCollageTitle = nil, ""
			}
			newRoundRenderer(img).draw(s)
			return img
		}
		full, none := draw(0, true), draw(0, false)
		if string(full.Pix) == string(none.Pix) {
			t.Fatalf("%s: no words", name)
		}
		if string(draw(256, true).Pix) != string(none.Pix) {
			t.Errorf("%s: 256 short is not the face without its words", name)
		}
		if got := draw(128, true); string(got.Pix) == string(full.Pix) || string(got.Pix) == string(none.Pix) {
			t.Errorf("%s: halfway is not between the two", name)
		}
	}
}
