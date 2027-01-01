//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"math/rand/v2"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// The kept picture is laid as the whole layer was, for music and talk, over any page, after a change of the
// station's kind, of the colors and of the canvas.
func TestStandInKept(t *testing.T) {
	ink, ground := amber, walnut
	t.Cleanup(func() { amber, walnut = ink, ground })
	rnd := rand.New(rand.NewPCG(1, 2))
	page := func(w, h int) *image.RGBA {
		m := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := range m.Pix {
			m.Pix[i] = uint8(rnd.IntN(256))
			if i%4 == 3 {
				m.Pix[i] = 255
			}
		}
		return m
	}
	r := newRenderer(page(showWide, showHigh))
	check := func(name string, r *renderer, music bool) {
		t.Helper()
		was := page(r.w, r.h)
		want := image.NewRGBA(was.Rect)
		copy(want.Pix, was.Pix)
		real := r.dst
		defer func() { r.dst = real }()
		r.dst = want
		r.faded(28, func() { r.drawStandIn(music) })
		if bytes.Equal(want.Pix, was.Pix) {
			t.Fatalf("%s: nothing was drawn: the test shows nothing", name)
		}
		for range 2 { // made, and then kept
			got := image.NewRGBA(was.Rect)
			copy(got.Pix, was.Pix)
			r.dst = got
			r.standIn(music)
			if !bytes.Equal(got.Pix, want.Pix) {
				t.Errorf("%s: not the picture the whole layer gave", name)
			}
		}
	}
	check("music", r, true)
	first := r.playArt.layer
	check("music again", r, true)
	if r.playArt.layer != first {
		t.Error("made again with nothing changed")
	}
	if d := first.Rect; d.Dx()*d.Dy() > showWide*showHigh/2 {
		t.Errorf("%v is laid, most of the canvas", d)
	}
	check("talk", r, false)
	amber, walnut = color.RGBA{10, 200, 90, 255}, color.RGBA{240, 240, 230, 255}
	check("other colors", r, false)
	check("another canvas", newRenderer(page(960, 480)), true)
}

// A cover is laid from what is kept as it was drawn each time: opaque or not, a logo or not, after a change.
func TestCoverKept(t *testing.T) {
	ink, ground := amber, walnut
	t.Cleanup(func() { amber, walnut = ink, ground })
	rnd := rand.New(rand.NewPCG(3, 4))
	noise := func(solid bool) *image.RGBA {
		m := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		for i := 0; i < len(m.Pix); i += 4 {
			a := 255
			if !solid {
				a = rnd.IntN(256)
			}
			for j := range 3 {
				m.Pix[i+j] = uint8(rnd.IntN(a + 1))
			}
			m.Pix[i+3] = uint8(a)
		}
		return m
	}
	was := noise(true)
	r := newRenderer(image.NewRGBA(was.Rect))
	check := func(name string, art *image.RGBA, logo bool, alpha uint8) {
		t.Helper()
		want := image.NewRGBA(was.Rect)
		copy(want.Pix, was.Pix)
		draw.Draw(want, want.Rect, art, art.Rect.Min, draw.Over)
		washOver(want, want.Rect, washOf(walnut, alpha))
		for range 2 {
			copy(r.dst.Pix, was.Pix)
			r.background(home.Radio{Art: art, Logo: logo})
			if !bytes.Equal(r.dst.Pix, want.Pix) {
				t.Errorf("%s: not the picture drawn each time", name)
			}
		}
	}
	one, two, clear := noise(true), noise(true), noise(false)
	check("a cover", one, false, 150)
	check("another", two, false, 150)
	check("one seen through", clear, true, 120)
	check("the first again, as a logo", one, true, 120)
	walnut = color.RGBA{240, 240, 230, 255}
	check("another theme", one, true, 120)
}

func BenchmarkCover(b *testing.B) {
	art := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	for i := 3; i < len(art.Pix); i += 4 {
		art.Pix[i] = 255
	}
	r := newRenderer(image.NewRGBA(art.Rect))
	b.Run("each time", func(b *testing.B) {
		for b.Loop() {
			draw.Draw(r.dst, r.dst.Rect, art, art.Rect.Min, draw.Over)
			washOver(r.dst, r.dst.Rect, washOf(walnut, 150))
		}
	})
	b.Run("kept", func(b *testing.B) {
		for b.Loop() {
			r.background(home.Radio{Art: art})
		}
	})
}

func BenchmarkStandIn(b *testing.B) {
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, 1280, 800)))
	b.Run("layer", func(b *testing.B) {
		for b.Loop() {
			r.faded(28, func() { r.drawStandIn(true) })
		}
	})
	b.Run("kept", func(b *testing.B) {
		for b.Loop() {
			r.standIn(true)
		}
	})
}
