//go:build !dot

package display

import (
	"fmt"
	"image"
	"image/color"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// AddonScreens are the screens RenderAddonScene draws for, by the names the fake daemon takes, and their
// sizes: the Show 5's, the Show 8's and the Spot's round one.
var AddonScreens = map[string]image.Point{"show5": {960, 480}, "show8": {1280, 800}, "spot": {480, 480}}

// RenderAddonScene draws an add-on's page (addonapi.OnPage), under its name bar, or its card
// (addonapi.OnCard) at its place over the clock, on a screen of AddonScreens, with the device's own
// layout code: what the fake daemon writes as a PNG, so an author sees a scene without a device. images
// answers an image block's bytes as the device's host does; its images are decoded at once. timers
// answers the add-on's timers by id (time left, of how long), or is nil. The theme is this build's: the
// Spot's colors come from a build with the spot tag.
func RenderAddonScene(screen, name, on string, root addonapi.Block, images func(*addonapi.Block) ([]byte, string, bool),
	timers func(string) (time.Duration, time.Duration, bool)) (*image.RGBA, error) {
	return RenderAddonSceneHeld(screen, name, on, false, root, images, timers)
}

// RenderAddonSceneHeld is RenderAddonScene with held saying whether the add-on holds the screen on its
// page (no way out on the name bar).
func RenderAddonSceneHeld(screen, name, on string, held bool, root addonapi.Block, images func(*addonapi.Block) ([]byte, string, bool),
	timers func(string) (time.Duration, time.Duration, bool)) (*image.RGBA, error) {
	return RenderAddonScenePage(screen, name, on, held, false, root, images, timers)
}

// RenderAddonScenePage is RenderAddonSceneHeld with full saying whether the page has the whole screen
// (screen.full): no name bar, its way out a × over the scene.
func RenderAddonScenePage(screen, name, on string, held, full bool, root addonapi.Block, images func(*addonapi.Block) ([]byte, string, bool),
	timers func(string) (time.Duration, time.Duration, bool)) (*image.RGBA, error) {
	return RenderAddonSceneAs(screen, name, on, "", held, full, root, images, timers)
}

// RenderAddonSceneAs is RenderAddonScenePage with the card in form as well (addonapi.CardForms, "" for
// none): a line card is drawn along the foot of the card's place, in the middle, as it is over a clock
// across the middle.
func RenderAddonSceneAs(screen, name, on, form string, held, full bool, root addonapi.Block, images func(*addonapi.Block) ([]byte, string, bool),
	timers func(string) (time.Duration, time.Duration, bool)) (*image.RGBA, error) {
	size, ok := AddonScreens[screen]
	if !ok {
		return nil, fmt.Errorf("display: no screen %q; there are show5, show8 and spot", screen)
	}
	if root.Type == addonapi.BlockCanvas {
		if on != addonapi.OnPage || !full {
			return nil, addonapi.Errorf(addonapi.CodeBadRequest, "a canvas scene is only allowed on a home face or full-screen page")
		}
		if err := addonapi.ValidCanvas(root, addonapi.LookOptions{
			Width: size.X, Height: size.Y, Round: screen == "spot", Full: true,
		}, nil); err != nil {
			return nil, err
		}
	} else if err := addonapi.ValidSceneForm(on, form, root, nil); err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	p := &paint{dst: img, w: size.X, h: size.Y, round: screen == "spot"}
	if !p.round {
		p.sNum, p.sDen = size.X, 960 // the Show 5's sizes, scaled as the Show's renderer scales them
	}
	pal := themePalette()
	fillCanvas(img, pal.ground)
	var drawn addonDrawn
	sc := hostScene{Root: root, Form: form, Rev: 1}
	if on == addonapi.OnCard {
		m := p.sceneMetrics()
		labelH := lineH(sceneFace(p.faceKey(), m.text[0], true))
		box := image.Rect(p.s(40), size.Y-size.Y/3-p.s(24), size.X-p.s(40), size.Y-p.s(24))
		if p.round {
			box = image.Rect(104, size.Y-44-160, size.X-104, size.Y-44)
		}
		inner := image.Rect(box.Min.X+m.pad, box.Min.Y+m.pad+labelH+m.gap[1], box.Max.X-m.pad, box.Max.Y-m.pad)
		v := &addonCardView{id: "addon", name: name, sc: sc, images: images, pics: picturesNow}
		var buf *image.RGBA
		if v.line() {
			lay, sz := p.addonLineLaid(v, box.Dx(), &drawn, false)
			x := box.Min.X + (box.Dx()-sz.X)/2
			p.addonLineIn(v, image.Rect(x, box.Max.Y-sz.Y, x+sz.X, box.Max.Y), lay, &drawn, timers, false, &buf)
		} else {
			p.addonCardIn(v, box, inner, &drawn, timers, false, &buf)
		}
	} else {
		bar, closeAt, content := p.addonPageRoomsFor(full)
		if held {
			closeAt = image.Rectangle{}
		}
		var chips *sceneLayout
		var lay *sceneLayout
		if full && root.Type == addonapi.BlockCanvas {
			content = image.Rect(0, 0, size.X, size.Y)
			lay = p.laidCanvas(&drawn.page, "addon", sc, 0, content, canvasSurface{full: true}, images)
		} else {
			chips, content = p.addonBarChips(&drawn.bar, "addon", name, sc, bar, closeAt, content, 0)
			lay = p.laid(&drawn.page, "addon", sc, 0, content, false, images)
		}
		p.drawScene(lay, nil, image.Point{}, pal, timers, picturesNow)
		if full {
			// The chips' row first: the way out is drawn after everything on the page.
			if chips != nil {
				p.drawScene(chips, nil, image.Point{}, pal, nil, nil)
			}
			p.addonClose(closeAt, pal)
		} else {
			p.addonBar(name, "", bar, closeAt, pal, 0)
			if chips != nil {
				p.drawScene(chips, nil, image.Point{}, pal, nil, nil)
			}
			p.addonBarClock(time.Now(), name, chips, bar, closeAt, 0, pal)
		}
	}
	if p.round {
		// The Spot's panel is a circle: what lies outside it is never seen.
		c := float64(size.X) / 2
		for y := range size.Y {
			for x := range size.X {
				if dx, dy := float64(x)+0.5-c, float64(y)+0.5-c; dx*dx+dy*dy > c*c {
					img.SetRGBA(x, y, color.RGBA{0, 0, 0, 255})
				}
			}
		}
	}
	return img, nil
}

// RenderAddonFace draws an add-on's page scene as a home face (face1) on a screen of AddonScreens:
// whole screen, no name bar, no close button, and the optional small time overlay when showTime is
// true, drawn at at (defaults to 10:09 AM if zero). Used by the fake daemon's -png output.
func RenderAddonFace(screen, name string, showTime bool, at time.Time, root addonapi.Block,
	images func(*addonapi.Block) ([]byte, string, bool),
	timers func(string) (time.Duration, time.Duration, bool)) (*image.RGBA, error) {
	size, ok := AddonScreens[screen]
	if !ok {
		return nil, fmt.Errorf("display: no screen %q; there are show5, show8 and spot", screen)
	}
	if root.Type == addonapi.BlockCanvas {
		if err := addonapi.ValidCanvas(root, addonapi.LookOptions{
			Width: size.X, Height: size.Y, Round: screen == "spot", Face: true, ShowTime: showTime,
		}, nil); err != nil {
			return nil, err
		}
	} else if err := addonapi.ValidScene(addonapi.OnPage, root, nil); err != nil {
		return nil, err
	}
	if at.IsZero() {
		at = time.Date(2026, 6, 1, 10, 9, 0, 0, time.Local)
	}
	img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	p := &paint{dst: img, w: size.X, h: size.Y, round: screen == "spot"}
	if !p.round {
		p.sNum, p.sDen = size.X, 960
	}
	var drawn addonDrawn
	v := &addonFaceView{
		id:       "addon",
		name:     name,
		sc:       hostScene{Root: root, Rev: 1},
		showTime: showTime,
		images:   images,
		pics:     picturesNow,
	}
	p.addonFaceDraw(v, at, &drawn, timers, image.Rectangle{})
	if p.round {
		c := float64(size.X) / 2
		for y := range size.Y {
			for x := range size.X {
				if dx, dy := float64(x)+0.5-c, float64(y)+0.5-c; dx*dx+dy*dy > c*c {
					img.SetRGBA(x, y, color.RGBA{0, 0, 0, 255})
				}
			}
		}
	}
	return img, nil
}
