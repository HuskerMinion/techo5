package home

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// readyNow is the ids kept ready before and after the look up.
func readyNow(f *Feature) (prev, next []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := func(l *readyLook) (out []string) {
		if l != nil {
			for _, id := range l.ids {
				out = append(out, strings.TrimPrefix(id, immichAssetPrefix))
			}
		}
		return out
	}
	return ids(f.slideshow.readyPrev), ids(f.slideshow.readyNext)
}

func wantReady(t *testing.T, f *Feature, prev, next []string) {
	t.Helper()
	if p, n := readyNow(f); !slices.Equal(p, prev) || !slices.Equal(n, next) {
		t.Fatalf("ready %v and %v, want %v and %v", p, n, prev, next)
	}
}

func wantShown(t *testing.T, f *Feature, ids ...string) {
	t.Helper()
	if got := shownNow(f); !slices.Equal(got, ids) {
		t.Fatalf("shown %v, want %v", got, ids)
	}
}

// forgetReady lets the ready photos go, for a test of fetching them again.
func forgetReady(f *Feature) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropReady(true)
}

// offline makes every photo's fetch fail, so what still goes up was ready; the return undoes it.
func offline(m *moreImmich) func() {
	set := func(g map[string]bool) {
		m.mu.Lock()
		m.gone = g
		m.mu.Unlock()
	}
	set(map[string]bool{wide1: true, wide2: true, wide3: true, tallA: true, tallC: true})
	return func() { set(nil) }
}

// The photos either side of the one up go up without being fetched, and swiping back past a photo never
// shown keeps it next in the list (discussion 1196).
func TestSwipesUseTheReadyPhotos(t *testing.T) {
	m := &moreImmich{}
	f := slideshowFeature(t, m, screensaver, wide1, wide2, wide3)
	f.advanceSlideshow()
	f.makeReady(-1)
	f.makeReady(+1)
	wantReady(t, f, nil, []string{wide2})

	online := offline(m)
	f.step(+1)
	wantShown(t, f, wide2)
	wantReady(t, f, []string{wide1}, nil)
	online()

	f.makeReady(+1)
	wantReady(t, f, []string{wide1}, []string{wide3})
	online = offline(m)
	f.step(-1)
	wantShown(t, f, wide1)
	wantReady(t, f, nil, []string{wide2})
	f.step(+1)
	wantShown(t, f, wide2)
	online()

	// wide3 was ready and never shown: it is still the next one.
	f.step(+1)
	wantShown(t, f, wide3)
	f.mu.Lock()
	n, pos := len(f.slideshow.hist), f.slideshow.pos
	f.mu.Unlock()
	if n != 3 || pos != 2 {
		t.Errorf("history %d at %d, want 3 at 2", n, pos)
	}
}

// Going back a second time, the one before is fetched and ready too.
func TestTheEarlierPhotoIsMadeReady(t *testing.T) {
	m := &moreImmich{}
	f := slideshowFeature(t, m, screensaver, wide1, wide2, wide3)
	for range 3 {
		f.advanceSlideshow()
		due(f)
	}
	f.step(-1)
	f.makeReady(-1)
	wantReady(t, f, []string{wide1}, []string{wide3})
	offline(m)
	f.step(-1)
	wantShown(t, f, wide1)
}

// The slideshow's own turn uses the ready photo as well, and fetches each photo once.
func TestTheSlideshowFetchesEachPhotoOnce(t *testing.T) {
	m := &moreImmich{}
	f := slideshowFeature(t, m, screensaver, wide1, wide2, wide3)
	for _, id := range []string{wide1, wide2, wide3} {
		due(f)
		f.advanceSlideshow()
		wantShown(t, f, id)
		if id != wide3 {
			f.makeReady(+1)
			f.makeReady(-1)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.fetched) != 3 {
		t.Errorf("fetched %v, want each photo once", m.fetched)
	}
}

// A pair is ready as a pair, and comes back as the same pair after a swipe the other way.
func TestAPairIsReady(t *testing.T) {
	if !PairsHere() {
		t.Skip("a round screen shows no pairs")
	}
	m := &moreImmich{}
	f := slideshowFeature(t, m, func(s *config.Slideshow) { screensaver(s); s.Pairs = true }, wide1, wide2, tallA, wide3, tallC)
	f.advanceSlideshow()
	due(f)
	f.advanceSlideshow()
	f.makeReady(+1)
	wantReady(t, f, []string{wide1}, []string{tallA, tallC})
	f.step(-1)
	f.step(+1)
	f.makeReady(+1)
	wantReady(t, f, []string{wide1}, []string{tallA, tallC})
	offline(m)
	f.step(+1)
	wantShown(t, f, tallA, tallC)
}

// A hidden photo doesn't come back from what was kept ready, on either side.
func TestAHiddenPhotoIsNotKeptReady(t *testing.T) {
	f := slideshowFeature(t, &moreImmich{}, screensaver, wide1, wide2, wide3)
	f.advanceSlideshow()
	due(f)
	f.advanceSlideshow()
	f.makeReady(+1)
	wantReady(t, f, []string{wide1}, []string{wide3})
	f.hideSlideshowItem(immichAssetPrefix+wide3, false)
	wantReady(t, f, nil, nil)
	f.step(+1)
	if got := shownNow(f); slices.Contains(got, wide3) {
		t.Errorf("a photo hidden while it was ready went up: %v", got)
	}
}

// A photo hidden while it is being made ready is not kept.
func TestAPhotoHiddenWhileMadeReady(t *testing.T) {
	letLoopback(t)
	f := slideshowFeature(t, &moreImmich{}, screensaver, wide1, wide2, wide3)
	url, arm := blockingImmich(t)
	f.advanceSlideshow()
	if err := config.Set().Home().Immich(config.Immich{Server: url, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	started, release := arm(wide2)
	defer release()
	done := make(chan struct{})
	go func() { defer close(done); f.makeReady(+1) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the next photo was not fetched")
	}
	f.hideSlideshowItem(immichAssetPrefix+wide2, false)
	release()
	<-done
	wantReady(t, f, nil, nil)
}

// Swiping back doesn't wait for the next photo's fetch, and that photo is not lost.
func TestASwipeBackDuringAFetch(t *testing.T) {
	f := slideshowFeature(t, &moreImmich{}, screensaver, wide1, wide2, wide3)
	url, arm := blockingImmich(t)
	f.advanceSlideshow()
	due(f)
	f.advanceSlideshow()
	if err := config.Set().Home().Immich(config.Immich{Server: url, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	started, release := arm(wide3)
	defer release()
	done := make(chan struct{})
	go func() { defer close(done); f.makeReady(+1) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the next photo was not fetched")
	}
	f.step(-1) // returns with wide3's fetch still held up
	wantShown(t, f, wide1)
	release()
	<-done
	f.step(+1)
	f.step(+1)
	wantShown(t, f, wide3)
}

// Show whole photo turned on fits the ready photos again rather than putting them up the old way.
func TestReadyPhotosFollowWholePhoto(t *testing.T) {
	f := slideshowFeature(t, &moreImmich{}, screensaver, wide1, wide2, wide3)
	f.advanceSlideshow()
	f.makeReady(+1)
	s := config.Get().Home.Slideshow
	s.WholePhoto = true
	if err := config.Set().Home().Slideshow(s); err != nil {
		t.Fatal(err)
	}
	f.step(+1)
	wantShown(t, f, wide2)
	f.mu.Lock()
	whole := f.slideshow.upWhole
	f.mu.Unlock()
	if !whole {
		t.Error("the ready photo went up fitted the old way")
	}
}

// Nothing is kept for the background, where there are no swipes, and reading the source again lets go.
func TestWhenNothingIsKeptReady(t *testing.T) {
	f := slideshowFeature(t, &moreImmich{}, func(*config.Slideshow) {}, wide1, wide2, wide3)
	f.advanceSlideshow()
	due(f)
	f.advanceSlideshow()
	f.makeReady(+1)
	f.makeReady(-1)
	wantReady(t, f, nil, nil)

	f = slideshowFeature(t, &moreImmich{}, screensaver, wide1, wide2, wide3)
	f.advanceSlideshow()
	due(f)
	f.advanceSlideshow()
	f.makeReady(+1)
	wantReady(t, f, []string{wide1}, []string{wide3})
	f.rereadSlideshow()
	wantReady(t, f, nil, nil)
}

// A memory slide is next while a run lasts, and the list's own next photo follows it.
func TestAMemorySlideIsReady(t *testing.T) {
	m := &moreImmich{}
	f := slideshowFeature(t, m, func(s *config.Slideshow) { screensaver(s); s.Memories = true }, wide1, wide2, wide3)
	now := time.Now()
	f.slideshow.memoriesDay, f.slideshow.memoriesMorningDone, f.slideshow.memoriesLastRun = now.Format("2006-01-02"), true, now
	f.advanceSlideshow()
	wantShown(t, f, wide1)
	f.mu.Lock()
	f.slideshow.memoriesQueue = []memorySlide{{Entries: []slideshowEntry{{Media: mediaOf(tallA)}}, YearsAgo: 3}}
	f.mu.Unlock()
	f.makeReady(+1)
	wantReady(t, f, nil, []string{tallA})
	online := offline(m)
	f.step(+1)
	wantShown(t, f, tallA)
	f.mu.Lock()
	caps, left := f.slideshow.captions, len(f.slideshow.memoriesQueue)
	f.mu.Unlock()
	if len(caps) != 1 || caps[0].YearsAgo != 3 || left != 0 {
		t.Errorf("captions %v, %d slides left, want 3 years ago and none", caps, left)
	}
	online()
	f.makeReady(+1)
	wantReady(t, f, []string{wide1}, []string{wide2})
}

// heldFetch starts making the next look ready with photo id's fetch held up, runs while it is, and
// returns once makeReady is done.
func heldFetch(t *testing.T, f *Feature, id string, during func()) {
	t.Helper()
	url, arm := blockingImmich(t)
	if err := config.Set().Home().Immich(config.Immich{Server: url, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	started, release := arm(id)
	defer release()
	done := make(chan struct{})
	go func() { defer close(done); f.makeReady(+1) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the photo was not fetched")
	}
	during()
	release()
	<-done
}

// Photos taken off the device go from what is kept ready, and one being fetched meanwhile is not kept.
func TestRemovedPhotosAreNotKeptReady(t *testing.T) {
	f := slideshowFeature(t, &moreImmich{}, screensaver, wide1, wide2, wide3)
	f.advanceSlideshow()
	due(f)
	f.advanceSlideshow()
	heldFetch(t, f, wide3, f.forgetSlideshowList)
	wantReady(t, f, nil, nil)
}

// Leaving the screensaver while a photo is fetched keeps no picture, and the photo stays next.
func TestLeavingTheScreensaverDuringAFetch(t *testing.T) {
	f := slideshowFeature(t, &moreImmich{}, screensaver, wide1, wide2, wide3)
	f.advanceSlideshow()
	heldFetch(t, f, wide2, func() { f.ChooseSlideshowMode(config.SlideshowBackground) })
	wantReady(t, f, nil, nil)
	due(f)
	f.advanceSlideshow()
	wantShown(t, f, wide2)
}

// A wide photo looked at for a pair is not put ahead again when it was hidden, or the source changed,
// during the look for the pair.
func TestALookForAPairDuringAChange(t *testing.T) {
	if !PairsHere() {
		t.Skip("a round screen shows no pairs")
	}
	for name, change := range map[string]func(*Feature){
		"hidden": func(f *Feature) { f.hideSlideshowItem(immichAssetPrefix+wide2, false) },
		"reread": (*Feature).rereadSlideshow,
	} {
		t.Run(name, func(t *testing.T) {
			f := slideshowFeature(t, &moreImmich{}, func(s *config.Slideshow) { screensaver(s); s.Pairs = true }, wide1, tallA, wide2, wide3, tallC)
			f.advanceSlideshow()
			heldFetch(t, f, wide3, func() { change(f) })
			f.mu.Lock()
			ahead := slices.Clone(f.slideshow.ahead)
			f.mu.Unlock()
			if len(ahead) != 0 {
				t.Errorf("ahead %v, want none from before the change", ahead)
			}
			wantReady(t, f, nil, nil)
		})
	}
}

// Making a photo ready never reads the source: a list due for that is left to the slideshow's own look.
func TestMakingReadyDoesNotBrowse(t *testing.T) {
	m := &moreImmich{}
	f := slideshowFeature(t, m, screensaver, wide1, wide2, wide3)
	f.advanceSlideshow()
	f.mu.Lock()
	f.slideshow.browsed = time.Time{}
	f.mu.Unlock()
	f.makeReady(+1)
	wantReady(t, f, nil, nil)
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.searches) != 0 {
		t.Errorf("%d searches, want none", len(m.searches))
	}
}

// Swipes, hides, re-reads and the slideshow's own turns at the same time leave the history whole. Run
// with -race.
func TestTurnsAndChangesTogether(t *testing.T) {
	m := &moreImmich{found: []string{wide1, wide2, wide3}}
	f := slideshowFeature(t, m, screensaver, wide1, wide2, wide3)
	f.advanceSlideshow()
	var wg sync.WaitGroup
	for _, do := range []func(){
		func() { f.step(+1) }, func() { f.step(-1) }, func() { due(f); f.advanceSlideshow() },
		func() { f.makeReady(+1) }, func() { f.makeReady(-1) }, f.rereadSlideshow,
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 15 {
				do()
			}
		}()
	}
	wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := &f.slideshow; s.pos < 0 || s.pos >= len(s.hist) || s.image == nil {
		t.Errorf("history %d at %d, image %v", len(s.hist), s.pos, s.image != nil)
	}
}
