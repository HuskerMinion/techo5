//go:build !dot && !spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// changedRows is the first and last row two pictures of one size differ in.
func changedRows(a, b *image.RGBA) (top, bottom int) {
	top, bottom = -1, -1
	for y := 0; y < a.Rect.Dy(); y++ {
		i, n := y*a.Stride, a.Rect.Dx()*4
		if string(a.Pix[i:i+n]) != string(b.Pix[i:i+n]) {
			if top < 0 {
				top = y
			}
			bottom = y
		}
	}
	return top, bottom
}

func musicPagePicture(title, artist string, size image.Point) *image.RGBA {
	at := time.Date(2026, 12, 31, 11, 49, 0, 0, time.UTC)
	img := image.NewRGBA(image.Rectangle{Max: size})
	s := scene{now: at, phase: "idle", playing: true, musicAway: true, style: styleFactsFor(styleMusic, at),
		radio: home.Radio{Playing: true, Now: "Rock FM", Title: title, Artist: artist}}
	s.musicPosition = media.Position{At: at, Pos: time.Minute, Dur: 4 * time.Minute}
	newRenderer(img).draw(s)
	return img
}

// The artist stands clear of the title's own descenders, on each Show's screen.
func TestMusicPageArtistClearOfTitle(t *testing.T) {
	for _, size := range []image.Point{{X: 960, Y: 480}, {X: 1024, Y: 600}, {X: 1280, Y: 800}, {X: 1920, Y: 1080}} {
		_, titleEnd := changedRows(musicPagePicture("nnnn gggg", "", size), musicPagePicture("gggg nnnn", "", size))
		artistTop, _ := changedRows(musicPagePicture("nnnn gggg", "TTTT", size), musicPagePicture("nnnn gggg", "llll", size))
		if titleEnd < 0 || artistTop <= titleEnd {
			t.Errorf("%v: the title ends at row %d and the artist starts at row %d", size, titleEnd, artistTop)
		}
	}
}
