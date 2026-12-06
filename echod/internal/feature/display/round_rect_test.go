//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"math/rand"
	"testing"

	"golang.org/x/image/vector"
)

// roundRect fills the rows between its curved bands without the rasterizer. What it lays down there must
// be what rasterizing the whole shape laid down, byte for byte, see-through or not, on the canvas or
// partly off it; in the curved bands the rasterizer, given less to add up, may land one level away.
func TestRoundRectMatchesTheWholeShapeRasterized(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	noise := func() *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 300, 200))
		rng.Read(img.Pix)
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
		return img
	}
	whole := func(r *renderer, b image.Rectangle, k int, c color.Color) {
		r.fillShape(b, c, func(z *vector.Rasterizer, w, h float32) {
			q := float32(k)
			z.MoveTo(q, 0)
			z.LineTo(w-q, 0)
			z.QuadTo(w, 0, w, q)
			z.LineTo(w, h-q)
			z.QuadTo(w, h, w-q, h)
			z.LineTo(q, h)
			z.QuadTo(0, h, 0, h-q)
			z.LineTo(0, q)
			z.QuadTo(0, 0, q, 0)
		})
	}
	boxes := []image.Rectangle{
		image.Rect(10, 10, 290, 190), image.Rect(37, 21, 151, 77), image.Rect(-20, 150, 120, 260),
		image.Rect(250, -30, 340, 60), image.Rect(5, 5, 50, 30),
	}
	colors := []color.Color{color.RGBA{0, 0, 0, 60}, color.RGBA{240, 230, 215, 255}, color.NRGBA{200, 40, 90, 128}}
	for _, b := range boxes {
		for _, k := range []int{1, 7, 22, 40} {
			for _, c := range colors {
				base := noise()
				want, got := image.NewRGBA(base.Rect), image.NewRGBA(base.Rect)
				copy(want.Pix, base.Pix)
				copy(got.Pix, base.Pix)
				whole(newRenderer(want), b, k, c)
				newRenderer(got).roundRect(b, k, c)
				for i := range want.Pix {
					p := i / 4
					y := p / 300
					band := y < b.Min.Y+k || y >= b.Max.Y-k
					if d := int(want.Pix[i]) - int(got.Pix[i]); d != 0 && !(band && (d == 1 || d == -1)) {
						t.Fatalf("box %v radius %d color %v: pixel (%d,%d) %v, rasterized whole %v", b, k, c,
							p%300, y, got.Pix[i&^3:i&^3+4], want.Pix[i&^3:i&^3+4])
					}
				}
			}
		}
	}
}
