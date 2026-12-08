//go:build !dot

package display

import (
	"image"
	"image/color"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/lib/palette"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Picture layouts (look1, pkg/addonapi/look.go): laying out and drawing a root canvas block on a
// home face (screen.face) or a full-screen page (screen.full).
//
// A canvas fills the whole screen with its background image drawn cover, optionally switches to one
// of the device's shipped fonts (SkinFontKnown), and places each slot inside its fractional box
// [x, y, w, h]. Two display-side guardrails apply regardless of what the add-on asked for:
//   - any tappable slot smaller than the device's button height (sceneMetrics.button) is grown
//     around its center to at least that size in both directions, clamped inside the screen;
//   - every text slot is measured at 4.5:1 WCAG contrast (skinpack.RegionContrast) against the
//     decoded background pixels under its box at the screen's size; any slot that fails is drawn
//     in the theme's text color on a soft dark rounded backing so it is never unreadable.

// layoutCanvas lays out a root BlockCanvas filling room (the whole screen on a face or full page).
func (p *paint) layoutCanvas(root *addonapi.Block, room image.Rectangle, imgs sceneImages) *sceneLayout {
	k := p.faceKey()
	if root.Font != "" && skinKnownFont(root.Font) {
		k.name = root.Font
	}
	l := &sceneLayouter{
		p:      p,
		m:      p.sceneMetrics(),
		k:      k,
		imgs:   imgs,
		out:    &sceneLayout{canvas: true, font: k, room: room, height: room.Dy()},
		imageH: room.Dy(),
		clip:   room,
	}
	if root.Image != "" {
		bgBlock := addonapi.Block{Type: addonapi.BlockImage, Name: root.Image, Fit: "cover"}
		pic, _, _ := l.picOf(&bgBlock)
		pic.cover = true
		pic.slot = "__canvas_bg__"
		l.out.bg = pic
	}
	for i := range root.Slots {
		s := &root.Slots[i]
		box := slotPixelRect(room, s.Box)
		if isTappableSlot(&s.Block) {
			box = growTappableBox(box, room, l.m.button)
		}
		start := len(l.out.boxes)
		l.within(box, func() { l.place(&s.Block, box) })
		if s.Block.Type == addonapi.BlockText {
			var parsed color.RGBA
			hasColor := false
			if s.Color != "" {
				if v, ok := skinpack.ParseHexColor(s.Color); ok {
					parsed = color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}
					hasColor = true
				}
			}
			for j := start; j < len(l.out.boxes); j++ {
				l.out.boxes[j].canvasText = true
				l.out.boxes[j].hasTextColor = hasColor
				l.out.boxes[j].textColor = parsed
			}
		}
	}
	return l.out
}

// slotPixelRect converts a slot's fractional box [x, y, w, h] into a pixel rectangle inside room.
func slotPixelRect(room image.Rectangle, box [4]float64) image.Rectangle {
	rw, rh := float64(room.Dx()), float64(room.Dy())
	x0 := room.Min.X + int(math.Round(box[0]*rw))
	y0 := room.Min.Y + int(math.Round(box[1]*rh))
	x1 := room.Min.X + int(math.Round((box[0]+box[2])*rw))
	y1 := room.Min.Y + int(math.Round((box[1]+box[3])*rh))
	x0 = min(max(x0, room.Min.X), room.Max.X-1)
	y0 = min(max(y0, room.Min.Y), room.Max.Y-1)
	x1 = min(max(x1, x0+1), room.Max.X)
	y1 = min(max(y1, y0+1), room.Max.Y)
	return image.Rect(x0, y0, x1, y1)
}

// isTappableSlot reports whether a canvas slot holds a control a finger taps directly.
func isTappableSlot(b *addonapi.Block) bool {
	if addonapi.Pressable(b.Type) {
		return true
	}
	if b.Type == addonapi.BlockList {
		for _, sec := range b.Sections {
			for i := range sec.Items {
				if sec.Items[i].ID != "" || addonapi.Pressable(sec.Items[i].Type) {
					return true
				}
			}
		}
	}
	return false
}

// growTappableBox enlarges r around its center to at least minSide pixels in both width and height,
// shifted as needed to stay completely inside room.
func growTappableBox(r, room image.Rectangle, minSide int) image.Rectangle {
	w := min(max(r.Dx(), minSide), room.Dx())
	h := min(max(r.Dy(), minSide), room.Dy())
	cx := r.Min.X + r.Dx()/2
	cy := r.Min.Y + r.Dy()/2
	x0 := cx - w/2
	y0 := cy - h/2
	if x0 < room.Min.X {
		x0 = room.Min.X
	}
	if x0+w > room.Max.X {
		x0 = room.Max.X - w
	}
	if y0 < room.Min.Y {
		y0 = room.Min.Y
	}
	if y0+h > room.Max.Y {
		y0 = room.Max.Y - h
	}
	return image.Rect(x0, y0, x0+w, y0+h)
}

// rgb24 packs a color.RGBA into 0xRRGGBB for palette/skinpack contrast helpers.
func rgb24(c color.RGBA) uint32 {
	return uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B)
}

// canvasTextNeedsBacking reports whether a text slot in col over bgImg (the screen-sized cover
// background, or nil if no background is drawn yet) fails the 4.5:1 WCAG contrast rule.
func canvasTextNeedsBacking(col color.RGBA, r, room image.Rectangle, pal scenePalette, bgImg *image.RGBA) bool {
	fg := rgb24(col)
	backdrop := rgb24(pal.ground)
	if bgImg != nil {
		ratio, _ := skinpack.RegionContrast(bgImg, r.Sub(room.Min), fg, backdrop)
		return ratio < skinpack.MinContrast
	}
	return palette.Contrast(fg, backdrop) < skinpack.MinContrast
}

// drawCanvasBacking paints the theme's soft rounded backing behind an unreadable canvas text slot.
// Blending pal.ground at 0.80 alpha guarantees >= 4.5:1 contrast with pal.text even over pure white
// (on dark themes) or pure black (on light themes).
func (p *paint) drawCanvasBacking(r image.Rectangle, pal scenePalette) {
	rad := float64(p.s(12))
	if p.round {
		rad = 10
	}
	if maxRad := float64(r.Dy()) / 2; rad > maxRad {
		rad = maxRad
	}
	x0, y0, x1, y1 := rectF(r)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			cov := clamp01(0.5 - rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad))
			if cov > 0 {
				p.blendAt(x, y, pal.ground, cov*0.80)
			}
		}
	}
}

// drawCanvasText draws one text slot on a canvas, enforcing 4.5:1 readability against bgImg under r
// and falling back to pal.text on a soft dark rounded backing whenever contrast is too low.
func (p *paint) drawCanvasText(box *sceneBox, r, room image.Rectangle, pal scenePalette, bgImg *image.RGBA) {
	col := pal.text
	if box.hasTextColor {
		col = box.textColor
	} else if box.b.Size == addonapi.SizeSmall {
		col = pal.dim
	}
	padX := 0
	if canvasTextNeedsBacking(col, r, room, pal, bgImg) {
		p.drawCanvasBacking(r, pal)
		col = pal.text
		if px := p.s(8); r.Dx() > 4*px {
			padX = px
		}
	}
	inner := image.Rect(r.Min.X+padX, r.Min.Y, r.Max.X-padX, r.Max.Y)
	lh, asc := lineH(box.face), box.face.Metrics().Ascent.Ceil()
	top := inner.Min.Y
	if totalH := len(box.lines) * lh; totalH < inner.Dy() {
		top += (inner.Dy() - totalH) / 2
	}
	for i, ln := range box.lines {
		w := p.width(box.face, ln)
		x := inner.Min.X
		switch box.b.Align {
		case "center":
			x += (inner.Dx() - w) / 2
		case "end":
			x = inner.Max.X - w
		}
		p.text(box.face, ln, x, top+i*lh+asc, col)
	}
}
