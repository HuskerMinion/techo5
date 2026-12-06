//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// artScene is the Weather clock style over the weather art with snow falling, at.
func artScene(t *testing.T, at time.Time) scene {
	t.Helper()
	rise, set := at.Add(-7*time.Hour), at.Add(5*time.Hour)
	k := artKey{artSnow, artDay, showWide, showHigh, artSeed()}
	arts.mu.Lock()
	if arts.land == nil || arts.land.key != k {
		arts.land, arts.frame, arts.frameAt = paintLandscape(k), nil, 0
	}
	arts.mu.Unlock()
	frame := artFrame(at, "snowy", rise, set, true, artMoon{}, showWide, showHigh)
	if frame == nil {
		t.Fatal("no weather art frame")
	}
	return scene{now: at, phase: "idle", weather: home.Weather{Condition: "snowy", Temp: "28°"}, slideshow: frame, artFx: fxSnow,
		style: styleFacts{kind: styleWeather, chosen: true}}
}

// The Weather style's key holds through the minute and changes with it; another style's changes each
// second; and a frame that is more than the clock has none.
func TestClockFrameKeyHoldsForWhatThePageShows(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 6, 14, 7, 1, 0, time.Local)
	a, b := artScene(t, at), artScene(t, at.Add(8*time.Second))
	if ka, kb := clockFrameKey(a), clockFrameKey(b); ka == "" || ka != kb {
		t.Fatalf("Weather style, same minute and art: keys differ or empty")
	}
	if c := artScene(t, at.Add(time.Minute)); clockFrameKey(c) == clockFrameKey(a) {
		t.Fatal("Weather style: the key did not change with the minute")
	}
	a.style, b.style = styleFacts{kind: styleBig, chosen: true}, styleFacts{kind: styleBig, chosen: true}
	if clockFrameKey(a) == clockFrameKey(b) {
		t.Fatal("another style: the key held across seconds")
	}
	a.phase = "listening"
	if clockFrameKey(a) != "" {
		t.Fatal("a turn's frame has a key")
	}
}

// A frame that only moves the sky is the frame kept by the last whole one with the snow at its own
// time: the same as drawing it all again, where the page has not changed.
func TestSkyAgainIsTheWholeFrame(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 6, 14, 7, 1, 0, time.Local)
	later := at.Add(300 * time.Millisecond)

	whole := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	newRenderer(whole).draw(artScene(t, later))

	kept := image.NewRGBA(whole.Rect)
	r := newRenderer(kept)
	r.draw(artScene(t, at))
	if !r.skyKept {
		t.Fatal("the frame with snow over the art kept nothing")
	}
	if !r.skyAgain(artScene(t, later)) {
		t.Fatal("skyAgain could not lay the sky again")
	}
	if !bytes.Equal(whole.Pix, kept.Pix) {
		t.Fatal("the sky laid again over the kept frame is not the frame drawn whole")
	}
}
