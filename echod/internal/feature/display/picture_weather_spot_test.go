//go:build spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// The Spot has the weather over a dashboard's picture too, and wants its next frame soon only while it
// moves: not under a dry sky, and not once the page is gone.
func TestSpotWeatherOverAPicture(t *testing.T) {
	pic := image.NewRGBA(image.Rect(0, 0, 320, 200))
	draw.Draw(pic, pic.Rect, image.NewUniform(color.RGBA{24, 28, 40, 255}), image.Point{}, draw.Src)
	page := dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{{Picture: &dashboard.Picture{
		Image: pic, Weather: true, Elements: []dashboard.Element{{X: 0.5, Y: 0.5, Label: "21.5 °C"}}}}}}}}
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, 480, 480)))
	s := roundScene{now: time.Unix(1790000000, 0), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: page, picFx: fxRain}
	r.draw(s)
	if len(r.picSky.drawn) != 1 || !r.picSky.moving {
		t.Fatalf("%d pictures with weather, moving %v", len(r.picSky.drawn), r.picSky.moving)
	}
	// A square picture's corners are under the ring, which says muted: the weather goes on.
	square := page.Sections[0].Blocks[0].Picture
	square.Image = pic.SubImage(image.Rect(0, 0, 200, 200))
	s.muted, s.now = true, s.now.Add(artFxFrame)
	r.draw(s)
	at := r.picSky.at
	s.now = s.now.Add(artFxFrame)
	r.draw(s)
	if !r.picSky.moving || r.picSky.at.Sub(at) != artFxFrame {
		t.Errorf("muted, a square picture's weather went on by %v", r.picSky.at.Sub(at))
	}
	s.muted, s.picFx = false, fxNone
	r.draw(s)
	if r.picSky.moving {
		t.Error("a dry sky moves")
	}
	s.picFx, s.showDash = fxRain, false
	r.draw(s)
	if r.picSky.moving || len(r.picSky.scaled) != 0 {
		t.Error("the picture's weather goes on with the page gone")
	}
}
