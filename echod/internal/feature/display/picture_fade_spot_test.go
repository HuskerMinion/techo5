//go:build spot

package display

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/xfade"
)

// The Spot fades a dashboard's changed picture too, its whole face each frame, and wants no frame soon
// once the picture is the new one.
func TestSpotPictureFades(t *testing.T) {
	flat := func(c color.RGBA) image.Image {
		img := image.NewRGBA(image.Rect(0, 0, 320, 200))
		draw.Draw(img, img.Rect, image.NewUniform(c), image.Point{}, draw.Src)
		return img
	}
	red, green := flat(color.RGBA{200, 0, 0, 255}), flat(color.RGBA{0, 200, 0, 255})
	at := time.Unix(1790000000, 0)
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, 480, 480)))
	show := func(r *roundRenderer, after time.Duration, img image.Image) color.RGBA {
		page := dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{{Picture: &dashboard.Picture{Image: img, Fade: 7}}}}}}
		r.draw(roundScene{now: at.Add(after), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: page})
		return r.dst.RGBAAt(240, 240)
	}
	show(r, 0, red)
	if _, ok := r.picSky.next(0, false); ok {
		t.Error("the first picture fades")
	}
	if got := show(r, time.Second, green); got != (color.RGBA{200, 0, 0, 255}) {
		t.Errorf("begins at %v", got)
	}
	if wait, ok := r.picSky.next(0, false); !ok || wait != xfade.Frame {
		t.Errorf("the next frame in %v, %v", wait, ok)
	}
	if got := show(r, time.Second+xfade.Time/2, green); got != (color.RGBA{100, 100, 0, 255}) {
		t.Errorf("half way it is %v", got)
	}
	show(r, time.Second+xfade.Time, green)
	if _, ok := r.picSky.next(0, false); ok {
		t.Error("the fade does not end")
	}
	fresh := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, 480, 480)))
	show(fresh, time.Second+xfade.Time, green)
	if !bytes.Equal(r.dst.Pix, fresh.dst.Pix) {
		t.Error("it does not end at the new picture")
	}
}
