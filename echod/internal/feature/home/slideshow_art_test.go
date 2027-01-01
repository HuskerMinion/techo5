package home

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/openmeteo"
)

func setupArtTestFeature(t *testing.T, count int) *Feature {
	t.Helper()
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
	oldDir := PhotosDir
	dir := filepath.Join(t.TempDir(), "photos")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	PhotosDir = dir
	t.Cleanup(func() { PhotosDir = oldDir })

	img := jpegOf(t, 64, 48)
	for i := 1; i <= count; i++ {
		name := fmt.Sprintf("p%02d.jpg", i)
		if err := os.WriteFile(filepath.Join(dir, name), img, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	f := &Feature{
		poke:     make(chan struct{}, 1),
		metaPoke: make(chan struct{}, 1),
		nowPoke:  make(chan struct{}, 1),
	}
	f.buildWeatherSelect()
	f.buildFollowSelect()
	f.buildLyricsSwitch()
	f.buildRadarSelect()
	f.buildAlertsSwitch()
	f.buildCameraSoundSwitch()
	f.buildCameraLiveSwitch()
	f.buildSlideshowSelect()
	f.buildRadioSensors()
	f.buildNowPlayingSensors()
	return f
}

func TestSlideshowArtBetweenRotation(t *testing.T) {
	f := setupArtTestFeature(t, 12)
	s := config.Slideshow{
		Source:       LocalPhotos,
		InOrder:      true,
		Mode:         config.SlideshowScreensaver,
		ArtMode:      config.SlideshowArtBetween,
		EverySeconds: 30,
		Countdown:    true,
	}
	if err := config.Set().Home().Slideshow(s); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.own = openmeteo.Now{Condition: "sunny"}
	f.ownAt = time.Now()
	f.mu.Unlock()

	makeDue := func() {
		f.mu.Lock()
		f.slideshow.at = time.Now().Add(-time.Minute)
		f.mu.Unlock()
	}

	// First five slides are photos p01..p05.
	for i := 1; i <= slideshowArtEvery; i++ {
		if i > 1 {
			makeDue()
		}
		f.advance(false)
		if f.SlideshowArtActive() {
			t.Fatalf("slide %d: weather art came up early", i)
		}
		if f.SlideshowScreensaverPhoto() == nil {
			t.Fatalf("slide %d: expected a photo", i)
		}
		want := fmt.Sprintf("%sp%02d.jpg", localPhotoPrefix, i)
		f.mu.Lock()
		got := slices.Clone(f.slideshow.shown)
		f.mu.Unlock()
		if !slices.Equal(got, []string{want}) {
			t.Fatalf("slide %d: shown = %v, want [%s]", i, got, want)
		}
	}

	// Sixth advance brings up weather art for one photo's interval.
	makeDue()
	f.advance(false)
	if !f.SlideshowArtActive() {
		t.Fatal("after fifth photo: expected weather art to be active")
	}
	if f.SlideshowScreensaverPhoto() != nil {
		t.Fatal("while weather art is active: SlideshowScreensaverPhoto should be nil")
	}
	if _, _, ok := f.CurrentSlideshowTarget(10, 10, 100, 100); ok {
		t.Fatal("while weather art is active: CurrentSlideshowTarget should be false")
	}
	if _, _, ok := f.SlideshowTimeGone(time.Now()); !ok {
		t.Fatal("while weather art is active in Between mode: countdown should still run")
	}

	// Before the photo interval passes, weather art stays up.
	f.advance(false)
	if !f.SlideshowArtActive() {
		t.Fatal("weather art ended before one photo interval passed")
	}

	// Once its interval passes, photos continue with p06 (none skipped) and no crossfade from p05.
	makeDue()
	f.advance(false)
	if f.SlideshowArtActive() {
		t.Fatal("after art interval: weather art did not end")
	}
	f.mu.Lock()
	got := slices.Clone(f.slideshow.shown)
	prev := f.slideshow.prev
	f.mu.Unlock()
	if want := localPhotoPrefix + "p06.jpg"; !slices.Equal(got, []string{want}) {
		t.Fatalf("after art: shown = %v, want [%s]", got, want)
	}
	if prev != nil {
		t.Fatal("after art: prev photo should be nil so photo 5 does not flash during crossfade")
	}

	// Four more photos (p07..p10) play before the next art turn.
	for i := 7; i <= 10; i++ {
		makeDue()
		f.advance(false)
		if f.SlideshowArtActive() {
			t.Fatalf("photo %d: weather art came up early", i)
		}
		want := fmt.Sprintf("%sp%02d.jpg", localPhotoPrefix, i)
		f.mu.Lock()
		got := slices.Clone(f.slideshow.shown)
		f.mu.Unlock()
		if !slices.Equal(got, []string{want}) {
			t.Fatalf("photo %d: shown = %v, want [%s]", i, got, want)
		}
	}

	// After p10 (five photos since last art), weather art appears again, then p11.
	makeDue()
	f.advance(false)
	if !f.SlideshowArtActive() {
		t.Fatal("after tenth photo: expected weather art again")
	}
	makeDue()
	f.advance(false)
	if f.SlideshowArtActive() {
		t.Fatal("after second art turn: expected p11")
	}
	f.mu.Lock()
	got = slices.Clone(f.slideshow.shown)
	f.mu.Unlock()
	if want := localPhotoPrefix + "p11.jpg"; !slices.Equal(got, []string{want}) {
		t.Fatalf("after second art: shown = %v, want [%s]", got, want)
	}
}

func TestSlideshowArtBetweenWithoutWeatherShowsPhotos(t *testing.T) {
	f := setupArtTestFeature(t, 8)
	s := config.Slideshow{
		Source:       LocalPhotos,
		InOrder:      true,
		Mode:         config.SlideshowBackground,
		ArtMode:      config.SlideshowArtBetween,
		EverySeconds: 30,
	}
	if err := config.Set().Home().Slideshow(s); err != nil {
		t.Fatal(err)
	}

	// With no weather available, all 8 advances show photos and never art.
	for i := 1; i <= 8; i++ {
		if i > 1 {
			f.mu.Lock()
			f.slideshow.at = time.Now().Add(-time.Minute)
			f.mu.Unlock()
		}
		f.advance(false)
		if f.SlideshowArtActive() {
			t.Fatalf("slide %d: weather art shown without weather", i)
		}
		if f.SlideshowBackground() == nil {
			t.Fatalf("slide %d: expected background photo", i)
		}
	}

	// If weather is turned off while art was showing, SlideshowArtActive falls back immediately
	// and the last photo stays available instead of a blank frame.
	f.mu.Lock()
	f.own = openmeteo.Now{Condition: "rainy"}
	f.ownAt = time.Now()
	f.slideshow.artShowing = true
	f.mu.Unlock()
	if !f.SlideshowArtActive() {
		t.Fatal("expected weather art active with weather present")
	}
	if err := config.Set().Home().Weather(config.WeatherOff); err != nil {
		t.Fatal(err)
	}
	if f.SlideshowArtActive() {
		t.Fatal("weather art stayed active after weather was turned off")
	}
	if f.SlideshowBackground() == nil {
		t.Fatal("expected fallback photo when weather dropped mid-art")
	}
}

func TestSlideshowArtBetweenSwipe(t *testing.T) {
	f := setupArtTestFeature(t, 8)
	s := config.Slideshow{
		Source:       LocalPhotos,
		InOrder:      true,
		Mode:         config.SlideshowScreensaver,
		ArtMode:      config.SlideshowArtBetween,
		EverySeconds: 30,
	}
	if err := config.Set().Home().Slideshow(s); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.own = openmeteo.Now{Condition: "cloudy"}
	f.ownAt = time.Now()
	f.mu.Unlock()

	for i := 1; i <= slideshowArtEvery; i++ {
		if i > 1 {
			f.mu.Lock()
			f.slideshow.at = time.Now().Add(-time.Minute)
			f.mu.Unlock()
		}
		f.advance(false)
	}
	f.mu.Lock()
	f.slideshow.at = time.Now().Add(-time.Minute)
	f.mu.Unlock()
	f.advance(false)
	if !f.SlideshowArtActive() {
		t.Fatal("expected weather art slide")
	}

	// Swiping back leaves weather art and shows the photo right before it (p05).
	f.step(-1)
	if f.SlideshowArtActive() {
		t.Fatal("swiping back did not leave weather art")
	}
	f.mu.Lock()
	got := slices.Clone(f.slideshow.shown)
	f.slideshow.artShowing = true
	f.slideshow.at = time.Now().Add(-time.Second)
	f.mu.Unlock()
	if want := localPhotoPrefix + "p05.jpg"; !slices.Equal(got, []string{want}) {
		t.Fatalf("after swipe back: shown = %v, want [%s]", got, want)
	}

	// Swiping forward from weather art moves on to p06.
	f.step(+1)
	if f.SlideshowArtActive() {
		t.Fatal("swiping forward did not leave weather art")
	}
	f.mu.Lock()
	got = slices.Clone(f.slideshow.shown)
	f.mu.Unlock()
	if want := localPhotoPrefix + "p06.jpg"; !slices.Equal(got, []string{want}) {
		t.Fatalf("after swipe forward: shown = %v, want [%s]", got, want)
	}
}

func TestSlideshowArtSelectEntity(t *testing.T) {
	f := setupArtTestFeature(t, 0)

	var sel *esphome.Select
	for _, e := range f.Entities() {
		switch v := e.(type) {
		case *esphome.Switch:
			if v.ObjectID == "slideshow_weather_art" {
				t.Fatal("retired switch slideshow_weather_art is still exposed")
			}
		case *esphome.Select:
			if v.ObjectID == "slideshow_weather_art_mode" {
				sel = v
			}
		}
	}
	if !hasScreen {
		if sel != nil {
			t.Fatal("headless build should not expose slideshow_weather_art_mode")
		}
		return
	}
	if sel == nil {
		t.Fatal("slideshow_weather_art_mode select entity not found")
	}
	wantOpts := []string{"Off", "Instead of photos", "Between photos"}
	if !slices.Equal(sel.Options, wantOpts) {
		t.Fatalf("select options = %v, want %v", sel.Options, wantOpts)
	}

	// Restore migrates an old Art: true config to "Instead of photos".
	c := config.Defaults()
	c.Home.Slideshow.Art = true
	f.Restore(c)
	if got := sel.Get(); got != "Instead of photos" {
		t.Fatalf("Restore(Art: true) set select to %q, want Instead of photos", got)
	}

	// Selecting Between photos with slideshow off turns slideshow on as background and keeps Art false.
	sel.OnCommand("Between photos")
	if got := sel.Get(); got != "Between photos" {
		t.Fatalf("select state = %q, want Between photos", got)
	}
	got := config.Get().Home.Slideshow
	if got.ArtMode != config.SlideshowArtBetween || got.Art {
		t.Fatalf("after Between: ArtMode=%q Art=%v, want between/false", got.ArtMode, got.Art)
	}
	if got.Mode != config.SlideshowBackground {
		t.Fatalf("after Between with slideshow off: Mode=%q, want background", got.Mode)
	}

	// Selecting Instead of photos sets both ArtMode and legacy Art bool for older daemons.
	sel.OnCommand("Instead of photos")
	got = config.Get().Home.Slideshow
	if got.ArtMode != config.SlideshowArtInstead || !got.Art {
		t.Fatalf("after Instead: ArtMode=%q Art=%v, want instead/true", got.ArtMode, got.Art)
	}

	// Selecting Off clears both ArtMode and Art.
	sel.OnCommand("Off")
	got = config.Get().Home.Slideshow
	if got.ArtMode != "" || got.Art {
		t.Fatalf("after Off: ArtMode=%q Art=%v, want empty/false", got.ArtMode, got.Art)
	}
}
