package home

import (
	"context"
	"image"
	"testing"
	"testing/synctest"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// A swipe holds its photo for twice the time per photo, five minutes at most.
func TestHowLongASwipeHolds(t *testing.T) {
	for _, c := range []struct {
		seconds int
		want    time.Duration
	}{
		{0, 2 * time.Minute}, // as set at first: a minute a photo
		{5, 10 * time.Second},
		{15, 30 * time.Second},
		{150, 5 * time.Minute},
		{3600, 5 * time.Minute},
	} {
		if got := swipeHold(config.Slideshow{EverySeconds: c.seconds}); got != c.want {
			t.Errorf("%d seconds a photo: held %v, want %v", c.seconds, got, c.want)
		}
	}
}

// The slideshow looks again when the photo up is due, every slideshowTick at least. A photo past its
// time, with the source down, is not asked after more often than that.
func TestWhenTheSlideshowLooksNext(t *testing.T) {
	f := slideshowFeature(t, &moreImmich{}, func(s *config.Slideshow) { s.EverySeconds = 15 })
	now := time.Now()
	if got := f.nextLook(now); got != slideshowTick {
		t.Errorf("no photo up: %v", got)
	}
	f.slideshow.image = image.NewRGBA(image.Rect(0, 0, 1, 1))
	for _, c := range []struct {
		name     string
		at, hold time.Duration
		want     time.Duration
	}{
		{"just up", 0, 0, 15 * time.Second},
		{"part way", -10 * time.Second, 0, 5 * time.Second},
		{"past its time", -20 * time.Second, 0, slideshowTick},
		{"held", -20 * time.Second, 7 * time.Second, 7 * time.Second},
		{"held for long", 0, 5 * time.Minute, slideshowTick},
	} {
		f.slideshow.at, f.slideshow.holdUntil = now.Add(c.at), now.Add(c.hold)
		if got := f.nextLook(now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// Fifteen seconds a photo is fifteen seconds (#1197), and a photo a swipe put up while the loop waited
// for a later look is not left up until then. look stands in for advanceSlideshow, whose photos need a
// server, since the clock here is a made-up one.
func TestTheSlideshowKeepsShortTimes(t *testing.T) {
	config.Use(t.TempDir() + "/state.json")
	if err := config.Set().Home().Slideshow(config.Slideshow{Source: "x", Mode: config.SlideshowScreensaver, EverySeconds: 15}); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		f := &Feature{}
		looks := make(chan time.Time, 100)
		look := func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			now := time.Now()
			if f.slideshow.image == nil || !now.Before(photoEnd(f.slideshow.at, 15*time.Second, f.slideshow.holdUntil)) {
				f.slideshow.image, f.slideshow.at = image.NewRGBA(image.Rect(0, 0, 1, 1)), now
				looks <- now
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		go f.slideshowLoop(ctx, look)
		start := time.Now()
		next := func(want time.Duration) {
			t.Helper()
			if got := (<-looks).Sub(start); got != want {
				t.Errorf("a photo after %v, want %v", got, want)
			}
		}
		next(0)
		next(15 * time.Second)
		next(30 * time.Second)
		// Held for long, so the loop waits slideshowTick; then a new photo with no hold.
		f.HoldSlideshow(5 * time.Minute)
		f.wakeSlideshow()
		time.Sleep(5 * time.Second)
		f.mu.Lock()
		f.slideshow.at, f.slideshow.holdUntil = time.Now(), time.Time{}
		f.mu.Unlock()
		f.wakeSlideshow()
		next(50 * time.Second)
		cancel()
		synctest.Wait()
	})
}

// A new time per photo, from the screen or from Home Assistant, leaves the photo up and the list of
// photos as they are (#1212), and Home Assistant's number shows it either way.
func TestANewTimePerPhotoKeepsThePhoto(t *testing.T) {
	f := slideshowFeature(t, &moreImmich{}, func(s *config.Slideshow) { s.EverySeconds = 15 }, "a", "b")
	img, at := image.NewRGBA(image.Rect(0, 0, 1, 1)), time.Now()
	f.slideshow.image, f.slideshow.at = img, at
	gen := f.slideshowGen
	for _, c := range []struct {
		name string
		set  func()
		want time.Duration
	}{
		{"the screen", func() { f.SetSlideshowEvery(time.Minute) }, time.Minute},
		{"Home Assistant", func() { f.slideshowEveryNum.OnCommand(20) }, 20 * time.Second},
		{"too short", func() { f.SetSlideshowEvery(time.Second) }, slideshowEveryMin},
	} {
		wake := make(chan struct{}, 1)
		f.mu.Lock()
		f.slideshowWake = wake
		f.mu.Unlock()
		c.set()
		if len(wake) != 1 {
			t.Errorf("%s: the loop still waits out the old time", c.name)
		}
		if got := f.SlideshowEvery(); got != c.want {
			t.Errorf("%s: %v a photo, want %v", c.name, got, c.want)
		}
		if got := f.slideshowEveryNum.Get(); got != float32(c.want/time.Second) {
			t.Errorf("%s: Home Assistant shows %v, want %v", c.name, got, c.want)
		}
		if f.slideshow.image != img || !f.slideshow.at.Equal(at) || len(f.slideshow.children) != 2 || f.slideshowGen != gen {
			t.Errorf("%s: the photo or the list was let go", c.name)
		}
	}
}
