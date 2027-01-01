package home

import (
	"image"
	"slices"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// A swipe across the screensaver turns to its photo at once (discussion 1196): the look before the one
// up and the look after it are kept ready, fetched and scaled to the screen. Only those two, in memory,
// and only in Screensaver mode, where swipes are. Turning either way, the look that was up becomes one of
// the two, so only the other is fetched.

// readyLook is one look ready to go up: its picture, scaled to the screen, and what goes with it.
type readyLook struct {
	shownPhoto
	img   *image.RGBA
	tiles []image.Rectangle
	whole bool // Show whole photo, as it was fitted
	// key is its ids in the history, which ids may be fewer than (a collage a photo dropped out of).
	key []string
	// fresh is a look not in the history yet: the list's next photo, or with mem set that memory slide.
	fresh bool
	mem   *memorySlide
}

// slideshowFetch is held while the next look is chosen and fetched, or one is made ready, so a swipe to
// a look being fetched waits for that rather than fetching another. Taken after slideshowStep, never
// before it, and never with f.mu held.
var slideshowFetch sync.Mutex

// fit draws the look from its photos.
func (l *readyLook) fit(srcs []image.Image, whole bool) {
	l.img, l.whole = fitShown(srcs, whole), whole
	l.tiles = shownTileRects(len(srcs), l.img.Rect)
}

// fits is whether the look is still drawn as it would be now.
func (l *readyLook) fits() bool {
	return l.whole == config.Get().Home.Slideshow.WholePhoto && l.img.Rect.Size() == image.Pt(slideshowSize())
}

// same is whether two memory slides are the same photos, shown the same way.
func (m memorySlide) same(o memorySlide) bool {
	return m.Collage == o.Collage && m.YearsAgo == o.YearsAgo &&
		slices.EqualFunc(m.Entries, o.Entries, func(a, b slideshowEntry) bool { return a.Media.ID == b.Media.ID })
}

// ready is the look kept for a step dir from the one up, or nil when there is none, or not the right
// one any more. Called with f.mu held.
func (f *Feature) ready(h config.Slideshow, dir int) *readyLook {
	s := &f.slideshow
	l, i := s.readyNext, s.pos+dir
	if dir < 0 {
		l = s.readyPrev
	}
	if l == nil || i < 0 || !l.fits() {
		return nil
	}
	switch {
	case i < len(s.hist):
		if l.fresh || !slices.Equal(l.key, s.hist[i].ids) {
			return nil
		}
	case !l.fresh:
		return nil
	case h.Memories && len(s.memoriesQueue) > 0:
		if l.mem == nil || !l.mem.same(s.memoriesQueue[0]) {
			return nil
		}
	case l.mem != nil:
		return nil
	}
	return l
}

// showReadyNext puts up what comes next, a memory slide or the list's next photo, when it is ready. Not
// when a memories run is due, which the look kept knows nothing of. The check and the change are one step
// under f.mu, so a photo hidden or a list changed in between can't have it go up.
func (f *Feature) showReadyNext(h config.Slideshow, now time.Time) bool {
	f.mu.Lock()
	s := &f.slideshow
	l := f.ready(h, +1)
	due := h.Memories && len(s.memoriesQueue) == 0 && memoriesDue(now, s.memoriesDay, s.memoriesMorningDone, s.memoriesLastRun)
	if l == nil || !l.fresh || due || (l.mem != nil && !f.memorySlideOK(f.slideshowGen, l.ids, l.mem.Entries, l.img)) {
		f.mu.Unlock()
		return false
	}
	if l.mem != nil {
		f.popMemory(now)
		f.putUp(l, 0)
	} else {
		f.putUpNew(l)
	}
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
	return true
}

// showReadyNew puts up the list's next photo when it is ready, after a memories run that had nothing to
// show. Called with slideshowFetch held.
func (f *Feature) showReadyNew() bool {
	f.mu.Lock()
	l := f.slideshow.readyNext
	if l == nil || !l.fresh || l.mem != nil {
		f.mu.Unlock()
		return false
	}
	if !l.fits() {
		f.dropReady(true)
		f.mu.Unlock()
		return false
	}
	f.putUpNew(l)
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
	return true
}

// showReadySeen puts up the look dir steps away in the history when it is ready.
func (f *Feature) showReadySeen(dir int) bool {
	f.mu.Lock()
	l := f.ready(config.Get().Home.Slideshow, dir)
	if l == nil || l.fresh {
		f.mu.Unlock()
		return false
	}
	f.putUp(l, dir)
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
	return true
}

// putUp puts a look up: a fresh one, which joins the history, or the one dir steps away in it. The look
// that was up is kept ready for the way back to it. Called with f.mu held.
func (f *Feature) putUp(l *readyLook, dir int) {
	s, h := &f.slideshow, config.Get().Home.Slideshow
	var was *readyLook
	if s.image != nil && s.upKey != nil && h.Mode == config.SlideshowScreensaver {
		was = &readyLook{
			shownPhoto: shownPhoto{ids: s.shown, caps: s.captions, collageYears: s.collageYears},
			img:        s.image, tiles: s.tileRects, whole: s.upWhole, key: s.upKey,
		}
	}
	if s.artShowing {
		s.prev = nil // returning from weather art, not cross-fading from the photo before it
		s.artShowing = false
	} else {
		s.prev = s.image
	}
	s.image, s.at, s.swiped = l.img, time.Now(), s.stepping
	s.shown, s.captions, s.tileRects, s.collageYears = l.ids, l.caps, l.tiles, l.collageYears
	s.upKey, s.upWhole = l.key, l.whole
	s.turns++
	if l.fresh {
		if h.WeatherArtMode() == config.SlideshowArtBetween {
			s.artPhotos++
		} else {
			s.artPhotos = 0
		}
		f.remember(l.shownPhoto)
		s.fails, s.trouble = 0, ""
		// The list's next photo is still next after a memory slide.
		if n := s.readyNext; n == l || (n != nil && (!n.fresh || n.mem != nil)) {
			s.readyNext = nil
		}
		s.readyPrev = was
		return
	}
	s.pos += dir
	if dir > 0 {
		s.readyPrev, s.readyNext = was, nil
		return
	}
	f.giveBack(s.readyNext)
	s.readyPrev, s.readyNext = nil, was
}

// giveBack puts the photos of a look that was never shown at the head of the list again, or they would
// be missed until its next round. A memory slide is still in its queue. Called with f.mu held.
func (f *Feature) giveBack(l *readyLook) {
	if l != nil && l.fresh && l.mem == nil {
		f.slideshow.ahead = append(slices.Clone(l.ids), f.slideshow.ahead...)
	}
}

// dropReady lets both looks go. back gives a photo never shown back to the list; a list about to be read
// again has it already. Called with f.mu held.
func (f *Feature) dropReady(back bool) {
	if back {
		f.giveBack(f.slideshow.readyNext)
	}
	f.slideshow.readyPrev, f.slideshow.readyNext = nil, nil
}

// slideshowTurns counts the looks put up.
func (f *Feature) slideshowTurns() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.slideshow.turns
}

// readySoon makes ready what is missing on either side of the look just put up, first the way the
// slideshow is going. It waits out the cross-fade, so that decoding a photo doesn't make the fade
// stutter. Only while the slideshow runs.
func (f *Feature) readySoon(first int) {
	f.mu.Lock()
	running, fade := f.slideshowWake != nil, f.slideshowFadeNow()
	f.mu.Unlock()
	if !running || config.Get().Home.Slideshow.Mode != config.SlideshowScreensaver {
		return
	}
	safe.Go("slideshow ready", func() {
		time.Sleep(fade)
		f.makeReady(first)
		f.makeReady(-first)
	})
}

// makeReady fetches the look dir steps from the one up, unless it is ready. It is one try: with the
// source down, the slideshow's own look when the photo's time is over is what tells. A list due to be
// read again is left to that look too.
func (f *Feature) makeReady(dir int) {
	slideshowFetch.Lock()
	defer slideshowFetch.Unlock()
	h := config.Get().Home.Slideshow
	if h.Mode != config.SlideshowScreensaver || h.WeatherArtMode() == config.SlideshowArtInstead || !canReadAnySlideshowSource(h) {
		return
	}
	f.mu.Lock()
	s := &f.slideshow
	i := s.pos + dir
	if s.image == nil || i < 0 || len(s.hist) == 0 || f.ready(h, dir) != nil {
		f.mu.Unlock()
		return
	}
	// What is there is not the right look any more: let go before fetching, so there are never three.
	if dir < 0 {
		s.readyPrev = nil
	} else {
		f.giveBack(s.readyNext)
		s.readyNext = nil
	}
	gen, hgen, turns := f.slideshowGen, f.hideGen, s.turns
	var seen *shownPhoto
	var mem *memorySlide
	switch {
	case i < len(s.hist):
		p := s.hist[i]
		seen = &p
	case h.Memories && len(s.memoriesQueue) > 0:
		m := s.memoriesQueue[0]
		mem = &m
	}
	f.mu.Unlock()

	var l *readyLook
	switch {
	case seen != nil:
		l, _ = seenLook(*seen, h.WholePhoto)
	case mem != nil:
		l = memoryLook(h, *mem)
	default:
		// From the list as it stands: one changed or due to be read again since gives nothing here.
		l, _, _ = f.newLook(h, 1, func(h config.Slideshow) (string, bool) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.slideshowGen != gen || f.hideGen != hgen || time.Since(f.slideshow.browsed) > browseEvery {
				return "", false
			}
			return f.pickChild(h)
		})
	}
	if l == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.slideshowGen != gen || f.hideGen != hgen {
		return // another list, or a photo hidden, which this may be
	}
	if s.turns != turns || !l.fits() || config.Get().Home.Slideshow.Mode != config.SlideshowScreensaver {
		f.giveBack(l) // the slideshow moved on meanwhile, or the look is not wanted, or not as it is
		return
	}
	if dir < 0 {
		s.readyPrev = l
	} else {
		s.readyNext = l
	}
}
