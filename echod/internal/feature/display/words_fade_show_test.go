//go:build !dot && !spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// wordsFadeScenes are the pages whose words over a photo fade in.
func wordsFadeScenes(photo *image.RGBA) map[string]scene {
	at := time.Date(2026, 10, 17, 9, 41, 12, 0, time.Local)
	caps := []home.PhotoCaption{
		{When: time.Date(2019, 6, 15, 14, 30, 0, 0, time.UTC), Place: "Springfield, Ohio", Pair: true},
		{When: time.Date(2020, 1, 2, 8, 0, 0, 0, time.UTC), Place: "Canada", YearsAgo: 6, Pair: true, Right: true},
	}
	title := home.CollageTitle("en", []int{2023, 2020, 2018})
	out := map[string]scene{"background collage": {now: at, phase: "idle", slideshow: photo, slideshowCollageTitle: title}}
	for _, overlay := range []string{config.SlideshowOverlayOff, config.SlideshowOverlaySmall, config.SlideshowOverlayMedium, ""} {
		for _, place := range []string{"", config.SlideshowAtBottom} {
			out["captions "+overlay+" "+place] = scene{now: at, phase: "idle", slideshowScreensaver: photo, slideshowOverlay: overlay, slideshowClockAt: place, slideshowCaptions: caps}
		}
		out["collage "+overlay] = scene{now: at, phase: "idle", slideshowScreensaver: photo, slideshowOverlay: overlay, slideshowCollageTitle: title}
	}
	return out
}

// The words come in between the page without them and the page with them, and the frames that draw only the
// words show what a whole frame would, to the pixel, down to the last step.
func TestWordsOverAPhotoFadeIn(t *testing.T) {
	photo := gradientPair(showWide, showHigh)
	for name, s := range wordsFadeScenes(photo) {
		whole := func(short int, edit func(*scene)) *image.RGBA {
			img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
			s := s
			s.photoWordsShort = short
			if edit != nil {
				edit(&s)
			}
			newRenderer(img).draw(s)
			return img
		}
		full := whole(0, nil)
		none := whole(0, func(s *scene) { s.slideshowCaptions, s.slideshowCollageTitle = nil, "" })
		if same(full.Pix, none.Pix) {
			t.Fatalf("%s: no words", name)
		}
		if name != "background collage" && !same(whole(256, nil).Pix, none.Pix) {
			t.Errorf("%s: 256 short is not the page without its words", name)
		}

		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(img)
		s.photoWordsShort = 231
		r.draw(s)
		if same(img.Pix, none.Pix) || same(img.Pix, full.Pix) {
			t.Errorf("%s: the first step is not between the two", name)
		}
		r.wordsSettle()
		if name == "background collage" {
			continue // its frames are drawn whole
		}
		for _, short := range []int{205, 128, 26, 0} {
			if !r.wordsAgain(short, photo, s.now.Unix()) {
				t.Fatalf("%s: the words could not be drawn alone", name)
			}
			if !same(img.Pix, whole(short, nil).Pix) {
				t.Errorf("%s: %d short, the words alone are not what the whole page has", name, short)
			}
		}
		// Another frame drawn whole within the second takes the rows as they were.
		s.photoWordsShort = 128
		r.draw(s)
		if !same(img.Pix, whole(128, nil).Pix) {
			t.Errorf("%s: drawn whole again, it differs", name)
		}
	}
}

// The words are drawn alone only over the photo and within the second they were worked out for, and never
// over something drawn on top of them.
func TestWordsAloneOnlyOnTheirOwnFrame(t *testing.T) {
	photo := gradientPair(showWide, showHigh)
	s := wordsFadeScenes(photo)["captions  "]
	s.photoWordsShort = 128
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	r := newRenderer(img)
	at := s.now.Unix()

	r.draw(s)
	if r.wordsAgain(0, photo, at) {
		t.Error("drawn alone on a frame that was not settled")
	}
	r.wordsSettle()
	if r.wordsAgain(0, photo, at+1) || r.wordsAgain(0, gradientPair(showWide, showHigh), at) {
		t.Error("drawn alone in another second, or over another photo")
	}
	s.showVolume, s.volume = true, 10
	r.draw(s)
	r.wordsSettle()
	if r.wordsAgain(0, photo, at) {
		t.Error("drawn over the volume")
	}
	s.showVolume, s.photoWordsShort = false, 0
	r.draw(s)
	r.wordsSettle()
	if r.wordsAgain(0, photo, at) {
		t.Error("drawn alone after a frame with the words there")
	}
	r.draw(s)
	if r.wordsFade.base != nil || r.wordsFade.pix != nil {
		t.Error("the page is still kept after the fade")
	}
}

// The page kept for the fade goes with its last step, and when the screensaver goes in the middle of it.
func TestThePageKeptForTheWordsGoes(t *testing.T) {
	photo := gradientPair(showWide, showHigh)
	s := wordsFadeScenes(photo)["captions  "]
	s.photoWordsShort = 128
	d := &Display{r: newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))}
	for name, end := range map[string]func(){
		"the last step": func() {
			if !d.r.wordsAgain(0, photo, s.now.Unix()) {
				t.Error("the last step could not be drawn alone")
			}
		},
		"the screensaver gone": d.saverDown,
	} {
		d.r.draw(s)
		d.r.wordsSettle()
		if d.r.wordsFade.base == nil {
			t.Fatalf("%s: no page kept while the words fade in", name)
		}
		end()
		if d.r.wordsFade.base != nil || d.r.wordsFade.pix != nil {
			t.Errorf("%s: the page is still kept", name)
		}
	}
}

func BenchmarkWordsFade(b *testing.B) {
	photo := gradientPair(show8Wide, show8High)
	s := wordsFadeScenes(photo)["captions  "]
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	b.Run("whole", func(b *testing.B) {
		for b.Loop() {
			r.draw(s)
		}
	})
	b.Run("first", func(b *testing.B) {
		s := s
		s.photoWordsShort = 231
		for b.Loop() {
			r.wordsFade = wordsFade{}
			r.draw(s)
			r.wordsSettle()
		}
	})
	b.Run("alone", func(b *testing.B) {
		s := s
		s.photoWordsShort = 231
		r.draw(s)
		r.wordsSettle()
		for i := 0; b.Loop(); i++ {
			if !r.wordsAgain(26+i%2, photo, s.now.Unix()) {
				b.Fatal("not alone")
			}
		}
	})
}
