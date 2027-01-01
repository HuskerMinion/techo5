//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"image/color"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// newPatternRenderer creates a renderer on a w-by-h canvas filled with a non-uniform pattern so
// translucent fills can be compared byte for byte.
func newPatternRenderer(w, h int) (*renderer, *image.RGBA) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(20 + (x*3)%140),
				G: uint8(30 + (y*5)%140),
				B: uint8(50 + ((x+y)*2)%140),
				A: 255,
			})
		}
	}
	return newRenderer(img), img
}

// With no skin, or with a built-in skin whose pack sets no card fields, cardRect() draws
// byte-for-byte identically to roundRect() across corner radii and translucent colors.
func TestCardRectNoPackMatchesRoundRect(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	old := skinPreview
	t.Cleanup(func() { skinPreview = old })

	box := image.Rect(24, 24, 216, 136)
	radii := []int{0, 6, 12, 22}
	colors := []color.Color{
		color.NRGBA{255, 255, 255, 12},
		color.RGBA{0, 0, 0, 60},
		color.NRGBA{20, 40, 80, 128},
		rgb(0x283c54),
	}

	for _, sk := range []string{skinNone, skinPrairie} {
		skinPreview = sk
		for _, k := range radii {
			for _, c := range colors {
				rGot, got := newPatternRenderer(260, 180)
				rGot.cardRect(box, k, c)

				rWant, want := newPatternRenderer(260, 180)
				rWant.roundRect(box, k, c)

				if !bytes.Equal(got.Pix, want.Pix) {
					t.Errorf("skin %q k=%d color=%v: cardRect() differs from roundRect()", sk, k, c)
				}
			}
		}
	}
}

// cardRect applies the active pack's corner radius and outline while keeping the caller's fill
// color unchanged (ignoring card fill, gradient, and texture).
func TestCardRectRadiusOutlineKeepsColor(t *testing.T) {
	box := image.Rect(40, 40, 200, 120)
	bg := rgb(0x101824)
	translucent := color.NRGBA{255, 255, 255, 40}

	t.Run("radius 0 and outline keep translucent fill", func(t *testing.T) {
		refImg := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		fillCanvas(refImg, bg)
		ref := newRenderer(refImg)
		ref.roundRect(box, 0, translucent)
		wantFill := refImg.RGBAAt(120, 80)

		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testrectout",
			"name": "Rect Outline",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#6699cc",
				"card": "#1f334d"
			},
			"card": {
				"radius": 0,
				"outline": 2,
				"fill": "gradient",
				"gradient": "#0a1018"
			}
		}`, nil)

		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		fillCanvas(img, bg)
		r := newRenderer(img)
		r.cardRect(box, 18, translucent)

		if got, want := img.RGBAAt(40, 80), rgb(0x6699cc); got != want {
			t.Errorf("cardRect outline edge = %v, want rules color %v", got, want)
		}
		if got := img.RGBAAt(42, 42); got != wantFill {
			t.Errorf("cardRect radius 0 corner = %v, want translucent fill %v", got, wantFill)
		}
		if got := img.RGBAAt(120, 80); got != wantFill {
			t.Errorf("cardRect interior = %v, want caller translucent fill %v", got, wantFill)
		}
	})

	t.Run("radius 24 rounds corners", func(t *testing.T) {
		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testrectrad",
			"name": "Rect Round",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#4b6484"
			},
			"card": {
				"radius": 24
			}
		}`, nil)

		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		fillCanvas(img, bg)
		r := newRenderer(img)
		r.cardRect(box, 0, translucent)

		if got := img.RGBAAt(41, 41); got != bg {
			t.Errorf("cardRect radius 24 corner = %v, want background %v", got, bg)
		}
	})
}

// A skin pack with background.kind "image" draws its image behind the home clock, while an active
// slideshow photo on screen still takes precedence.
func TestHomeClockBackgroundImage(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { applyTheme(current()) })

	bgImgCol := rgb(0x14263a)
	bgPNG := makeSolidPNG(t, 16, 16, bgImgCol)
	installTestSkinPack(t, `{
		"skin": 1,
		"id": "testhomebgimg",
		"name": "Home Image",
		"colors": {
			"ground": "#101824",
			"accent": "#f4c45a",
			"text": "#f5f7fa",
			"dim": "#b8c4d4",
			"rules": "#4b6484",
			"card": "#1f334d"
		},
		"background": {
			"kind": "image",
			"image": "bg.png"
		}
	}`, map[string][]byte{"bg.png": bgPNG})
	applyTheme(current())

	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	r := newRenderer(img)
	r.draw(scene{now: at, phase: "idle"})

	if got := img.RGBAAt(10, showHigh/2); got != bgImgCol {
		t.Errorf("home clock image background pixel = %v, want %v", got, bgImgCol)
	}

	photo := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	fillCanvas(photo, rgb(0xb06020))
	img2 := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	r2 := newRenderer(img2)
	r2.draw(scene{now: at, phase: "idle", slideshow: photo})

	if got := img2.RGBAAt(10, showHigh/2); got == bgImgCol {
		t.Errorf("slideshow photo did not override pack image background: pixel = %v", got)
	}
}

// A skin pack with background.kind "slideshow" draws the active slideshow photo dimmed behind the
// drawn dashboard's cards.
func TestDashBackgroundSlideshow(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { applyTheme(current()) })

	installTestSkinPack(t, `{
		"skin": 1,
		"id": "testdashslide",
		"name": "Dash Slideshow",
		"colors": {
			"ground": "#101824",
			"accent": "#f4c45a",
			"text": "#f5f7fa",
			"dim": "#b8c4d4",
			"rules": "#4b6484",
			"card": "#1f334d"
		},
		"background": {
			"kind": "slideshow"
		}
	}`, nil)
	applyTheme(current())

	photoCol := rgb(0xc08040)
	photo := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	fillCanvas(photo, photoCol)

	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	r := newRenderer(img)
	r.draw(scene{
		now:       at,
		phase:     "idle",
		showDash:  true,
		dashMode:  config.DashboardDrawn,
		slideshow: photo,
		drawn: dashboard.Drawn{
			Sections: []dashboard.Section{
				{Blocks: []dashboard.Block{{Tiles: []dashboard.Tile{{Name: "Desk", On: false}}}}},
			},
		},
	})

	px := img.RGBAAt(4, showHigh-4)
	if px == rgb(0x101824) {
		t.Errorf("slideshow dashboard pixel = %v, want dimmed photo instead of plain ground", px)
	}
	if px == photoCol || px.R >= photoCol.R {
		t.Errorf("slideshow dashboard pixel = %v, want dimmed below raw photo %v", px, photoCol)
	}
}
