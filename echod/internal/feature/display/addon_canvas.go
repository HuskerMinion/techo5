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

// canvasSurface describes which device-owned areas a canvas layout must keep grown tap targets
// clear of: a home face, a full-screen page, and/or the face's small time overlay.
type canvasSurface struct {
	face     bool
	full     bool
	showTime bool
}

// layoutCanvasFor lays out a root BlockCanvas filling room (the whole screen on a face or full
// page), keeping grown tap targets inside room (and the Spot's circle) and clear of surf's
// device-owned zones.
func (p *paint) layoutCanvasFor(root *addonapi.Block, room image.Rectangle, surf canvasSurface, imgs sceneImages) *sceneLayout {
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
	zones := p.canvasReservedZones(room, surf)
	for i := range root.Slots {
		s := &root.Slots[i]
		box := slotPixelRect(room, s.Box)
		if isTappableSlot(&s.Block) {
			box = growTappableBox(box, room, l.m.button, p.round, zones)
		}
		start := len(l.out.boxes)
		l.within(box, func() { l.place(&s.Block, box) })
		if s.Press && s.Block.Type == addonapi.BlockImage {
			// An image that takes a tap (look2): the picture stays at its own box, and what takes the
			// finger is a box of its own over it, grown to the button size as a tappable slot's is.
			// It is drawn as nothing, and sends touch with the slot's id.
			hit := growTappableBox(box, room, l.m.button, p.round, zones)
			l.out.boxes = append(l.out.boxes, sceneBox{r: hit, tap: s.ID, hit: true, clip: room})
		}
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

// canvasReservedZones returns the device-owned pixel rectangles that grown tap targets must stay
// clear of on surf, matching pkg/addonapi/look.go's reservedZones.
func (p *paint) canvasReservedZones(room image.Rectangle, surf canvasSurface) []image.Rectangle {
	if !surf.face && !surf.full {
		surf.face = true
	}
	var zones []image.Rectangle
	if p.round {
		if surf.showTime {
			zones = append(zones, slotPixelRect(room, [4]float64{166.0 / 480.0, 28.0 / 480.0, 148.0 / 480.0, 38.0 / 480.0}))
		}
		if surf.full {
			zones = append(zones, slotPixelRect(room, [4]float64{214.0 / 480.0, 418.0 / 480.0, 52.0 / 480.0, 52.0 / 480.0}))
		}
		return zones
	}
	if surf.face {
		halfW := p.s(220)
		mid := room.Min.X + room.Dx()/2
		zones = append(zones, image.Rect(mid-halfW, room.Min.Y, mid+halfW, room.Min.Y+p.s(36)))
	}
	if surf.full {
		rw := p.s(460)
		zones = append(zones, image.Rect(room.Max.X-rw, room.Min.Y, room.Max.X, room.Min.Y+p.s(60)))
	}
	if surf.showTime {
		in := p.s(14)
		zones = append(zones, image.Rect(room.Min.X+in, room.Min.Y+in, room.Min.X+in+p.s(184), room.Min.Y+in+p.s(48)))
	}
	return zones
}

// clampToRoom shifts r inside room without shrinking it unless it exceeds room's size.
func clampToRoom(r, room image.Rectangle) image.Rectangle {
	w, h := min(r.Dx(), room.Dx()), min(r.Dy(), room.Dy())
	x0, y0 := r.Min.X, r.Min.Y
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

// rectInCircle reports whether all four corners of r lie inside the circle inscribed in room.
func rectInCircle(r, room image.Rectangle) bool {
	cx := float64(room.Min.X) + float64(room.Dx())/2
	cy := float64(room.Min.Y) + float64(room.Dy())/2
	rad := float64(min(room.Dx(), room.Dy())) / 2
	maxR2 := rad*rad + 1e-6
	for _, pt := range [4][2]float64{
		{float64(r.Min.X), float64(r.Min.Y)},
		{float64(r.Max.X), float64(r.Min.Y)},
		{float64(r.Min.X), float64(r.Max.Y)},
		{float64(r.Max.X), float64(r.Max.Y)},
	} {
		dx, dy := pt[0]-cx, pt[1]-cy
		if dx*dx+dy*dy > maxR2 {
			return false
		}
	}
	return true
}

// shiftIntoCircle shifts r radially toward room's center so all four corners lie inside the
// inscribed circle without shrinking r when its dimensions fit inside the circle.
func shiftIntoCircle(r, room image.Rectangle) image.Rectangle {
	if rectInCircle(r, room) {
		return r
	}
	cx := float64(room.Min.X) + float64(room.Dx())/2
	cy := float64(room.Min.Y) + float64(room.Dy())/2
	rad := float64(min(room.Dx(), room.Dy())) / 2
	w, h := r.Dx(), r.Dy()
	hw, hh := float64(w)/2, float64(h)/2
	if hw*hw+hh*hh > rad*rad {
		x0 := int(math.Round(cx - hw))
		y0 := int(math.Round(cy - hh))
		return clampToRoom(image.Rect(x0, y0, x0+w, y0+h), room)
	}
	bx := float64(r.Min.X) + hw
	by := float64(r.Min.Y) + hh
	ux, uy := bx-cx, by-cy
	ox, oy := math.Abs(ux), math.Abs(uy)
	a := ox*ox + oy*oy
	b := ox*hw + oy*hh
	c := hw*hw + hh*hh - rad*rad
	t := 0.0
	if a > 0 {
		disc := max(b*b-a*c, 0)
		t = min(max((-b+math.Sqrt(disc))/a, 0), 1)
	}
	x0 := int(math.Round(cx + ux*t - hw))
	y0 := int(math.Round(cy + uy*t - hh))
	out := clampToRoom(image.Rect(x0, y0, x0+w, y0+h), room)
	// Step 1 px toward center if integer rounding put a corner just outside the circle.
	for range 4 {
		if rectInCircle(out, room) {
			break
		}
		dx, dy := 0, 0
		if out.Min.X+w/2 > int(cx) {
			dx = -1
		} else if out.Min.X+w/2 < int(cx) {
			dx = 1
		}
		if out.Min.Y+h/2 > int(cy) {
			dy = -1
		} else if out.Min.Y+h/2 < int(cy) {
			dy = 1
		}
		if dx == 0 && dy == 0 {
			break
		}
		out = out.Add(image.Pt(dx, dy))
	}
	return out
}

func overlapsAny(r image.Rectangle, zones []image.Rectangle) bool {
	for _, z := range zones {
		if r.Overlaps(z) {
			return true
		}
	}
	return false
}

func rectShiftDist(a, b image.Rectangle) int {
	dx := (a.Min.X + a.Max.X) - (b.Min.X + b.Max.X)
	dy := (a.Min.Y + a.Max.Y) - (b.Min.Y + b.Max.Y)
	return dx*dx + dy*dy
}

// growTappableBox enlarges r around its center to at least minSide pixels in both width and height,
// shifting it inside room (and inside the Spot's circle when round is true) and clear of every
// reserved zone rather than shrinking below minSide where possible.
func growTappableBox(r, room image.Rectangle, minSide int, round bool, zones []image.Rectangle) image.Rectangle {
	w := min(max(r.Dx(), minSide), room.Dx())
	h := min(max(r.Dy(), minSide), room.Dy())
	cx := r.Min.X + r.Dx()/2
	cy := r.Min.Y + r.Dy()/2
	box := clampToRoom(image.Rect(cx-w/2, cy-h/2, cx-w/2+w, cy-h/2+h), room)
	if round {
		box = shiftIntoCircle(box, room)
	}
	valid := func(cand image.Rectangle) bool {
		return cand.In(room) && (!round || rectInCircle(cand, room)) && !overlapsAny(cand, zones)
	}
	if valid(box) {
		return box
	}
	// Try shifting box edge-adjacent to reserved zones (and combinations) so the full grown button
	// size stays inside the allowed area with the smallest displacement from box.
	best := image.Rectangle{}
	bestDist := math.MaxInt
	tryCand := func(x0, y0 int) {
		cand := image.Rect(x0, y0, x0+w, y0+h)
		if round && !rectInCircle(cand, room) {
			cand = shiftIntoCircle(cand, room)
		}
		if !valid(cand) {
			return
		}
		if d := rectShiftDist(cand, box); d < bestDist {
			best, bestDist = cand, d
		}
	}
	xs := []int{box.Min.X}
	ys := []int{box.Min.Y}
	for _, z := range zones {
		xs = append(xs, z.Min.X-w, z.Max.X)
		ys = append(ys, z.Min.Y-h, z.Max.Y)
	}
	for _, x0 := range xs {
		for _, y0 := range ys {
			tryCand(x0, y0)
		}
	}
	if !best.Empty() {
		return best
	}
	// No full-size shift fits (e.g. a narrow gap between reserved zones or near the circle rim):
	// trim grown edges back toward the already-valid original r.
	trimmed := box
	for _, z := range zones {
		if !trimmed.Overlaps(z) {
			continue
		}
		switch {
		case r.Max.Y <= z.Min.Y:
			trimmed.Max.Y = min(trimmed.Max.Y, z.Min.Y)
		case r.Min.Y >= z.Max.Y:
			trimmed.Min.Y = max(trimmed.Min.Y, z.Max.Y)
		case r.Max.X <= z.Min.X:
			trimmed.Max.X = min(trimmed.Max.X, z.Min.X)
		case r.Min.X >= z.Max.X:
			trimmed.Min.X = max(trimmed.Min.X, z.Max.X)
		}
	}
	if valid(trimmed) {
		return trimmed
	}
	return r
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
	lines := box.lines
	if padX > 0 {
		lines = p.refitCanvasText(box, inner, lh)
	}
	top := inner.Min.Y
	if totalH := len(lines) * lh; totalH < inner.Dy() {
		top += (inner.Dy() - totalH) / 2
	}
	for i, ln := range lines {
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

// refitCanvasText re-wraps a canvas text slot to inner's width after readability backing padding
// narrows it, capping lines to what fits vertically in inner (and to MaxLines when smaller).
func (p *paint) refitCanvasText(box *sceneBox, inner image.Rectangle, lh int) []string {
	most := box.b.MaxLines
	if lh > 0 {
		fit := max(inner.Dy()/lh, 1)
		if most == 0 || most > fit {
			most = fit
		}
	}
	return p.wrapBlockText(box.b, box.face, inner.Dx(), most)
}
