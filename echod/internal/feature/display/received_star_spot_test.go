//go:build spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// A track played to this device is not a station to save: its star is neither drawn nor tapped.
func TestSpotReceivedTrackHasNoStar(t *testing.T) {
	face := func(received bool) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		newRoundRenderer(img).draw(roundScene{now: time.Date(2026, 12, 28, 14, 0, 0, 0, time.Local), phase: "idle",
			nowPlaying: true, playing: true, noStar: received,
			radio: home.Radio{Playing: true, Title: "Song", Artist: "Band", Now: "Spotify", Music: true, Received: received}})
		return img
	}
	x, y := int(starX), int(starY)
	// Inside the star, and in its button's disc beside it: with no star both are the face behind.
	with, without := face(false), face(true)
	if with.RGBAAt(x, y) == without.RGBAAt(x, y) || with.RGBAAt(x, y-int(starR)+3) == without.RGBAAt(x, y-int(starR)+3) {
		t.Error("a received track still has the star or its button")
	}

	d := &Display{}
	if got := d.musicTap(home.PlayModes{}, x, y); got != tapStar {
		t.Errorf("a tap on the star is %v, want the star", got)
	}
	d.showingNoStar = true
	if got := d.musicTap(home.PlayModes{}, x, y); got != tapPlay {
		t.Errorf("a tap where the star was is %v, want play", got)
	}
}

// The frame itself leaves the star off for a track that is received, and tells the taps so.
func TestSpotFrameOfReceivedTrackHasNoStar(t *testing.T) {
	from := media.AddonPrefix + "lms"
	media.Get().SetAddonTrack(from, media.AddonNames{Source: "Squeezelite", Title: "Africa"}, true,
		func(media.Transport) func() { return func() {} }, nil)
	t.Cleanup(func() { media.Get().ClearAddonTrack(from) })

	d := &Display{poke: make(chan struct{}, 1), on: true, r: newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))}
	d.view.Phase = "idle"
	// There is no panel here to present to: the frame gets that far, after it has noted its buttons.
	func() {
		defer func() { _ = recover() }()
		d.frame()
	}()
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.showingNoStar {
		t.Error("the frame of a received track kept the star")
	}
}
