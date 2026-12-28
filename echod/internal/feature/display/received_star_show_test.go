//go:build !dot && !spot

package display

import (
	"image"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// A track played to this device is not a station to save: its star is neither drawn nor tapped.
func TestShowReceivedTrackHasNoStar(t *testing.T) {
	// Nothing here can take a station, so a press on the star is heard as the warning it logs.
	saved := make(logLines, 64)
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(saved, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })

	for _, received := range []bool{false, true} {
		img := image.NewRGBA(image.Rect(0, 0, 960, 480))
		d := &Display{poke: make(chan struct{}, 1), on: true, r: newRenderer(img)}
		s := scene{now: time.Date(2026, 12, 28, 14, 0, 0, 0, time.Local), phase: "idle", nowPlaying: true, playing: true, noStar: received,
			radio: home.Radio{Playing: true, Title: "Song", Artist: "Band", Now: "Spotify", Music: true, Received: received}}
		d.r.draw(s)
		fav, _ := d.r.musicSideButtons(false, false)
		// The star sits in the button's middle; without it that spot is the page's own background.
		mid := fav.Min.Add(fav.Max).Div(2)
		drawn := false
		for x := fav.Min.X + 4; x < fav.Max.X-4; x++ {
			if img.RGBAAt(x, mid.Y) != img.RGBAAt(fav.Min.X+4, mid.Y) {
				drawn = true
			}
		}
		if drawn == received {
			t.Errorf("received %v: star drawn %v", received, drawn)
		}

		d.view.Phase, d.showingPlaying, d.showingNoStar = "idle", true, s.noStar
		d.gesture(touch.Gesture{Kind: touch.Tap, X: mid.X, Y: mid.Y})
		if got := saved.has("saving to favorites failed"); got == received {
			t.Errorf("received %v: a tap where the star is drawn tried to save: %v", received, got)
		}
	}
}

// logLines is a log kept line by line, for what is written from another goroutine. A line nobody has
// room for is dropped: the log's writer never waits on the test.
type logLines chan string

func (l logLines) Write(p []byte) (int, error) {
	select {
	case l <- string(p):
	default:
	}
	return len(p), nil
}

// has is whether a line with what in it is logged within a moment.
func (l logLines) has(what string) bool {
	for after := time.After(300 * time.Millisecond); ; {
		select {
		case line := <-l:
			if strings.Contains(line, what) {
				return true
			}
		case <-after:
			return false
		}
	}
}

// The frame itself leaves the star off for a track that is received, and tells the taps so.
func TestShowFrameOfReceivedTrackHasNoStar(t *testing.T) {
	from := media.AddonPrefix + "lms"
	media.Get().SetAddonTrack(from, media.AddonNames{Source: "Squeezelite", Title: "Africa"}, true,
		func(media.Transport) func() { return func() {} }, nil)
	t.Cleanup(func() { media.Get().ClearAddonTrack(from) })

	d := &Display{poke: make(chan struct{}, 1), on: true, r: newRenderer(image.NewRGBA(image.Rect(0, 0, 960, 480)))}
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
