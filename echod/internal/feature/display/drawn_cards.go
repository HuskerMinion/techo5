//go:build !dot

package display

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mdi"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/xfade"
)

// The drawn dashboard's layout: sections in columns, the way Home Assistant lays a sections view out,
// each section going under whichever column is shortest so far, and each block of a section drawn as
// Home Assistant draws its card - a tile, a card of rows with switches, text, a graph, a gauge, a
// picture - in the colors of the house's own theme.

// Sizes, in the sizes the rest of the package is written in (a Show 5 in landscape).
const (
	dashSide    = 20  // the page's margin
	dashGap     = 12  // between sections, and between blocks and tiles
	sectionMinW = 360 // a column is at least this wide, so a Show 5 has two
	tileH       = 84
	tileBelowH  = 116 // a tile with its name under its badge and state, which needs the height
	tileWide    = 220 // a usual tile's width, two abreast in a Show section, for scaling a bigger one
	headingH    = 46
	rowH        = 52
	cardPad     = 14
	cardTitleH  = 40
	textLineH   = 30
	graphH      = 150
	gaugeH      = 172
)

// tileValueLine is the step from one line of a tile's value to the next, when it takes two.
const tileValueLine = 23

// dashPal is the page's colors: the house's theme, or the device's own when there is none.
type dashPal struct {
	bg, card, text, sub, accent, active color.RGBA
	rad                                 float64
}

// palette is the page's colors: the skin's when one is worn, else the house's theme. A skin is worn
// while it has its pack: an add-on's skin chosen while the add-on is stopped wears none, so the
// house's theme stays, as on the rest of the screen.
func (r *paint) palette(t dashboard.Theme) dashPal {
	p := skinPack()
	if !t.Set || p != nil {
		active := amber
		if p != nil && p.Colors.OnSet {
			active = rgb(p.Colors.On)
		}
		return dashPal{bg: walnut, card: surface(3), text: cream, sub: dim, accent: amber, active: active, rad: r.sf(18)}
	}
	return dashPal{bg: t.Background, card: t.Card, text: t.Text, sub: t.Sub, accent: t.Accent, active: t.Active,
		rad: float64(r.s(t.Radius))}
}

// dashBackground fills the drawn dashboard's canvas behind its cards according to the active skin
// pack's background kind. The Spot keeps its plain background for all kinds so the round screen's
// layout and contrast stay unchanged.
func (r *paint) dashBackground(pal dashPal) {
	if r.round {
		fillCanvas(r.dst, pal.bg)
		return
	}
	p := skinPack()
	if p == nil {
		fillCanvas(r.dst, pal.bg)
		return
	}
	switch p.Background.Kind {
	case "image":
		if img := skinBgImage(p, r.w, r.h); img != nil {
			draw.Draw(r.dst, r.dst.Rect, img, image.Point{}, draw.Src)
			return
		}
	case "slideshow":
		if r.dashSlideshow != nil {
			if r.dashSlideshow.Bounds().Size() == r.dst.Rect.Size() {
				draw.Draw(r.dst, r.dst.Rect, r.dashSlideshow, r.dashSlideshow.Bounds().Min, draw.Src)
			} else {
				picscale.CatmullRom.Scale(r.dst, r.dst.Rect, r.dashSlideshow, cover(r.dashSlideshow.Bounds(), r.dst.Rect), draw.Src)
			}
			// Dim the photo with the same 90-alpha wash the home clock lays behind words, using
			// the dark ground even when a light theme is active (as onPhoto does).
			ground := walnut
			if !dark() {
				ground = cream
			}
			wash := color.RGBAModel.Convert(color.NRGBA{ground.R, ground.G, ground.B, 90}).(color.RGBA)
			washOver(r.dst, r.dst.Rect, wash)
			return
		}
	}
	fillCanvas(r.dst, pal.bg)
}

// dashPage draws a drawn dashboard into area, scrolled down by scroll: the whole panel on the Show,
// the part of the Spot's round one a column fits in. size is the Dashboard tiles setting: "" for the
// usual size, "large" for taller tiles across the whole width, and "fill" for a view of a few tiles laid out
// over the whole of area (fillGrid), which is large for any other view. layout is the Dashboard tile
// layout setting: "" for a tile's name beside its badge, "below" for the name under the badge and state.
func (r *paint) dashPage(v dashboard.Drawn, scroll int, adj dashAdjusting, area image.Rectangle, size, layout string) {
	pal := r.palette(v.Theme)
	r.bigTiles = size == "large" || size == "fill"
	r.nameBelow = layout == "below"
	r.dashBackground(pal)
	// The tiles and the dashboard's other cards sit on that backdrop: frosted, they show it blurred.
	r.frostBegin()
	defer r.frostEnd()
	fc := r.faces()
	if len(v.Sections) == 0 {
		msg := v.Problem
		if msg == "" {
			msg = tr("loading_the_dashboard")
		}
		if v.Connect {
			if at := connectAddress(); at != "" {
				r.connectPage(msg, at, area, pal)
				r.setDash(nil, 0)
				return
			}
		}
		lines := r.wrapLines(fc.label, msg, area.Dx())
		y := area.Min.Y + area.Dy()/2 - len(lines)*r.s(30)/2
		for _, line := range lines {
			y += r.s(30)
			r.text(fc.label, line, area.Min.X+(area.Dx()-r.width(fc.label, line))/2, y, pal.sub)
		}
		r.setDash(nil, 0)
		return
	}

	// A view of one picture is that picture, as large as the screen takes it whole: a page drawn
	// as one picture, with its buttons placed on it as a picture-elements card's elements.
	if p, ok := lonePicture(v); ok {
		r.wholePage(p, area, pal)
		return
	}

	if size == "fill" {
		if l, ok := loneCard(v); ok {
			r.lonePage(l, area, pal)
			return
		}
		if few, ok := fewTiles(v); ok {
			r.fillGrid(few, area, pal, adj)
			return
		}
	}

	side, gap := r.s(dashSide), r.s(dashGap)
	width := area.Dx() - 2*side
	cols := max(1, (width+gap)/(r.s(sectionMinW)+gap))
	if r.bigTiles {
		// Large: no empty column beside a lone section, so its tiles take the whole width.
		cols = max(1, min(cols, len(v.Sections)))
	}
	colW := (width - gap*(cols-1)) / cols
	heights := make([]int, cols)
	var tiles []dashTile
	for _, sec := range v.Sections {
		c := 0
		for i := range heights {
			if heights[i] < heights[c] {
				c = i
			}
		}
		x := area.Min.X + side + c*(colW+gap)
		y := heights[c] + gap
		h := r.section(sec, x, area.Min.Y+y-scroll, colW, pal, adj, &tiles)
		heights[c] = y + h
	}
	most := 0
	for _, h := range heights {
		most = max(most, h)
	}
	// How far the page can scroll: its content, and the part of the panel below the area.
	r.setDash(tiles, most+gap+(r.h-area.Dy()))
}

// setDash keeps where the tiles were drawn and how far the page scrolls, for the touch goroutine to
// read: under zmu, as the settings screen's tap zones are.
func (r *paint) setDash(tiles []dashTile, content int) {
	r.zmu.Lock()
	r.dashTiles, r.dashContent = tiles, content
	r.zmu.Unlock()
}

// dash is what setDash kept.
func (r *paint) dash() ([]dashTile, int) {
	r.zmu.Lock()
	defer r.zmu.Unlock()
	return r.dashTiles, r.dashContent
}

// section draws a section's blocks down from y, and says how tall they came to. Blocks entirely off
// the screen are measured and not drawn.
func (r *paint) section(sec dashboard.Section, x, y, w int, pal dashPal, adj dashAdjusting, tiles *[]dashTile) int {
	top := y
	gap := r.s(dashGap)
	for i, b := range sec.Blocks {
		if i > 0 {
			y += gap
		}
		y += r.block(b, x, y, w, pal, adj, tiles)
	}
	return y - top
}

func (r *paint) visible(top, bottom int) bool { return bottom > 0 && top < r.h }

// block draws one block at x, y, w wide, and says how tall it is.
func (r *paint) block(b dashboard.Block, x, y, w int, pal dashPal, adj dashAdjusting, tiles *[]dashTile) int {
	fc := r.faces()
	switch {
	case b.Heading != "":
		h := r.s(headingH)
		if r.visible(y, y+h) {
			base := y + h - r.s(12)
			name := b.Heading
			room := w
			if b.Right != "" {
				rw := r.width(fc.value, b.Right)
				r.text(fc.value, b.Right, x+w-rw, base, pal.sub)
				room -= rw + r.s(16)
			}
			r.text(fc.header, r.fit(fc.header, name, room), x+r.s(4), base, pal.text)
		}
		return h

	case len(b.Tiles) > 0:
		gap := r.s(dashGap)
		// Two tiles abreast where there is room for two, as a section has on the Show; one in the
		// Spot's narrow column. Set large, they are taller, and as wide as the section lets them.
		per := 1
		if w >= r.s(380) {
			per = 2
		}
		tw := (w - gap*(per-1)) / per
		th := r.s(tileH)
		if r.nameBelow {
			th = r.s(tileBelowH)
		}
		if r.bigTiles {
			th = th * 3 / 2
		}
		// Tiles fill lines of per. A wide tile (grid_options) gets a line to itself, so it starts a
		// new line if the current one already has a tile on it. A tall tile is that many tile heights,
		// and a line is as tall as its tallest tile.
		boxes := make([]image.Rectangle, len(b.Tiles))
		line := make([]int, len(b.Tiles))
		col, top, lineH, n := 0, y, 0, 0
		for i, t := range b.Tiles {
			span := 1
			if t.Wide {
				span = per
			}
			if col > 0 && col+span > per {
				col, top, lineH, n = 0, top+lineH+gap, 0, n+1
			}
			high := max(t.High, 1)
			left := x + col*(tw+gap)
			boxes[i] = image.Rect(left, top, left+span*tw+(span-1)*gap, top+high*th+(high-1)*gap)
			line[i] = n
			lineH = max(lineH, boxes[i].Dy())
			if col += span; col >= per {
				col, top, lineH, n = 0, top+lineH+gap, 0, n+1
			}
		}
		if col > 0 {
			top += lineH + gap
		}
		// The tiles of a line draw their names at one size: if one name does not fit at the usual
		// size, all of them take the smaller face, so a line never mixes the two (#789).
		small := map[int]bool{}
		for i, t := range b.Tiles {
			if !r.tileNameFits(boxes[i], t) {
				small[line[i]] = true
			}
		}
		for i, t := range b.Tiles {
			if box := boxes[i]; r.visible(box.Min.Y, box.Max.Y) {
				r.tileSized(box, t, pal, adj, small[line[i]])
				r.zone(tiles, box, t)
			}
		}
		return top - gap - y

	case len(b.Pictures) > 0:
		// A gallery: as many abreast as the grid asks, up to three, one in a narrow column. Each
		// picture fills a 4:3 frame and, with a tap_action, is a tap of its own.
		gap := r.s(dashGap)
		per := min(max(b.Columns, 1), 3)
		if w < r.s(380) {
			per = 1
		}
		pw := (w - gap*(per-1)) / per
		ph := pw * 3 / 4
		rows := (len(b.Pictures) + per - 1) / per
		for i, p := range b.Pictures {
			box := image.Rect(x+(i%per)*(pw+gap), y+(i/per)*(ph+gap), x+(i%per)*(pw+gap)+pw, y+(i/per)*(ph+gap)+ph)
			if r.visible(box.Min.Y, box.Max.Y) {
				r.pictureCard(box, p, pal)
				r.zone(tiles, box, dashboard.Tile{Tap: p.Tap})
			}
		}
		return rows*ph + (rows-1)*gap

	case len(b.Rows) > 0 || (b.Title != "" && len(b.Text) == 0 && b.Graph == nil && b.Gauge == nil && b.Picture == nil):
		pad := r.s(cardPad)
		h := pad*2 + len(b.Rows)*r.s(rowH)
		if b.Title != "" {
			h += r.s(cardTitleH)
		}
		if !r.visible(y, y+h) {
			return h
		}
		card := image.Rect(x, y, x+w, y+h)
		r.card(card, pal.rad, pal.card)
		ry := y + pad
		if b.Title != "" {
			r.text(fc.labelBold, r.fit(fc.labelBold, b.Title, w-2*pad), x+pad+r.s(4), ry+r.s(28), pal.text)
			ry += r.s(cardTitleH)
		}
		for _, t := range b.Rows {
			row := image.Rect(x, ry, x+w, ry+r.s(rowH))
			if r.visible(row.Min.Y, row.Max.Y) {
				r.row(row, t, pal, adj)
				r.zone(tiles, row, t)
			}
			ry += r.s(rowH)
		}
		return h

	case b.Forecast != nil:
		return r.forecastCard(*b.Forecast, x, y, w, pal, tiles)

	case len(b.Marked) > 0:
		return r.markedCard(b, x, y, w, pal)

	case len(b.Text) > 0:
		pad := r.s(cardPad) + r.s(4)
		var lines []string
		for _, p := range b.Text {
			lines = append(lines, r.wrapLines(fc.label, p, w-2*pad)...)
		}
		h := pad*2 + len(lines)*r.s(textLineH)
		if b.Title != "" {
			h += r.s(cardTitleH)
		}
		if !r.visible(y, y+h) {
			return h
		}
		r.card(image.Rect(x, y, x+w, y+h), pal.rad, pal.card)
		ty := y + pad
		if b.Title != "" {
			r.text(fc.labelBold, r.fit(fc.labelBold, b.Title, w-2*pad), x+pad, ty+r.s(26), pal.text)
			ty += r.s(cardTitleH)
		}
		for _, line := range lines {
			ty += r.s(textLineH)
			r.text(fc.label, line, x+pad, ty-r.s(8), pal.text)
		}
		return h

	case b.Graph != nil:
		h := r.graphHeight(b.Graph.High)
		if r.visible(y, y+h) {
			r.graphCard(image.Rect(x, y, x+w, y+h), *b.Graph, pal)
		}
		return h

	case b.Gauge != nil:
		h := r.s(gaugeH)
		if r.visible(y, y+h) {
			r.gaugeCard(image.Rect(x, y, x+w, y+h), *b.Gauge, pal)
		}
		return h

	case b.Picture != nil && len(b.Picture.Elements) > 0:
		// A picture with elements is drawn whole, its own proportions across the column, no taller
		// than the screen.
		h := w * 9 / 16
		if shape := shapeOf(*b.Picture); shape.Dx() > 0 {
			h = w * shape.Dy() / shape.Dx()
		}
		h = min(h, r.h-2*r.s(dashSide))
		if r.visible(y, y+h) {
			box := image.Rect(x, y, x+w, y+h)
			r.card(box, pal.rad, pal.card)
			r.wholePicture(box, *b.Picture, pal, tiles)
		}
		return h

	case b.Picture != nil:
		h := w * 9 / 16
		if img := b.Picture.Image; img != nil && img.Bounds().Dx() > 0 {
			h = w * img.Bounds().Dy() / img.Bounds().Dx()
		}
		h = min(h, r.s(320))
		if r.visible(y, y+h) {
			box := image.Rect(x, y, x+w, y+h)
			r.pictureCard(box, *b.Picture, pal)
			r.zone(tiles, box, dashboard.Tile{Tap: b.Picture.Tap})
		}
		return h
	}
	return 0
}

// zone remembers where a tile or a row is, for a tap or a slide to find it.
func (r *paint) zone(tiles *[]dashTile, box image.Rectangle, t dashboard.Tile) {
	// A media player is something to press on even with nothing to tap: its sheet (media_sheet.go);
	// so are a thermostat (climate_sheet.go), off or keeping a range with no one level to slide,
	// and a vacuum where there is a sheet for it (vacuum_sheet.go).
	if t.Tap != nil || t.Adjust != nil || strings.HasPrefix(t.Entity, "media_player.") || strings.HasPrefix(t.Entity, "climate.") || hasVacuumSheet && strings.HasPrefix(t.Entity, "vacuum.") {
		*tiles = append(*tiles, dashTile{r: box, action: t.Tap, adjust: t.Adjust, entity: t.Entity, name: t.Name})
	}
}

// mdiIcon draws an mdi icon with its top left at x, y, size tall.
func (r *paint) mdiIcon(name string, x, y, size int, c color.RGBA) {
	face := r.iconFace(size)
	g, ok := mdi.Rune(name)
	if face == nil || !ok {
		return
	}
	r.text(face, string(g), x, y+r.s(size)-r.s(2), c)
}

// mdiIconIn draws an icon-font glyph centered in b, and centered by the ink of the glyph itself. mdiIcon
// places the baseline at the bottom of its box, and the ink of a symbol sits at its own height above that
// baseline, which differs per glyph: two pixels for the transport marks, three for the star, four for the
// strip's cross. Asking the face for the glyph's own bounds is what puts them all on the middle.
func (r *paint) mdiIconIn(name string, b image.Rectangle, size int, c color.RGBA) {
	face := r.iconFace(size)
	g, ok := mdi.Rune(name)
	if face == nil || !ok {
		return
	}
	bounds, _, ok := face.GlyphBounds(g)
	if !ok {
		return
	}
	mid := ((bounds.Min.Y + bounds.Max.Y) / 2).Round()
	side := r.s(size)
	r.text(face, string(g), b.Min.X+(b.Dx()-side)/2, b.Min.Y+b.Dy()/2-mid, c)
}

// tileCard is a tile's card: the theme's, leaning a little to the tile's color while it is on. The
// badge alone said on from off, 44 px of a tile at a contrast under 1.6:1, and across a room a row of
// tiles all looked the same.
func tileCard(t dashboard.Tile, pal dashPal) color.RGBA {
	if !t.On || t.Gone {
		return pal.card
	}
	c := pal.active
	if t.Color.A != 0 {
		c = t.Color
	}
	return lerp(pal.card, c, tileOnTint)
}

// tileOnTint is how far the card of a tile that is on leans to its color.
const tileOnTint = 0.12

// tileInks are the colors of a tile's name and of what it is doing. What a tile that is on is doing is
// drawn nearly as strong as its name, since that line is the news; one that is gone has both dimmed, so
// it does not read as a tile that works.
func tileInks(t dashboard.Tile, pal dashPal) (name, value color.RGBA) {
	switch {
	case t.Gone:
		return lerp(pal.text, pal.card, 0.45), lerp(pal.sub, pal.card, 0.35)
	case t.On:
		return pal.text, lerp(pal.sub, pal.text, 0.7)
	}
	return pal.text, pal.sub
}

// tile draws one thing as Home Assistant's tile card does: a round badge with its icon, lit when it
// is on, then its name, and what it is doing underneath.
func (r *paint) tile(b image.Rectangle, t dashboard.Tile, pal dashPal, adj dashAdjusting) {
	r.tileSized(b, t, pal, adj, false)
}

// tileScale is how much bigger than the usual one a tile in b is, set large or filling the screen: by
// its height, and no further than its width leaves room for the name. big says it is larger; one that
// is not has k 1.
func (r *paint) tileScale(b image.Rectangle) (k float64, big bool) {
	ref := r.s(tileH)
	if r.nameBelow {
		ref = r.s(tileBelowH)
	}
	k = min(float64(b.Dy())/float64(ref), float64(b.Dx())/float64(r.s(tileWide)), 2.5)
	if k <= 1.05 {
		return 1, false
	}
	return k, true
}

// tileNameFits says whether a tile in b has room for its name at the usual size, on one line. A tile
// bigger than usual scales its words with it and decides for itself, so it always fits here.
func (r *paint) tileNameFits(b image.Rectangle, t dashboard.Tile) bool {
	if _, big := r.tileScale(b); big || t.Name == "" {
		return true
	}
	pad := r.s(12)
	room := b.Dx() - 2*pad
	if !r.nameBelow {
		room -= r.s(44) + r.s(12) // the badge and the space after it
	}
	return r.width(r.faces().label, t.Name) <= room
}

// tileSized is tile, with small asking for its name in the smaller face whether it fits or not, as the
// other tiles of its line have theirs. A tile bigger than usual ignores small.
func (r *paint) tileSized(b image.Rectangle, t dashboard.Tile, pal dashPal, adj dashAdjusting, small bool) {
	fc := r.faces()
	nameInk, valueInk := tileInks(t, pal)
	sliding := t.Adjust != nil && adj.entity == t.Adjust.Entity
	r.drawTileCard(b, t, pal, sliding, nameInk)

	// A tile bigger than the usual one, set large or filling the screen, scales its badge and words
	// with it: by its height, and no further than its width leaves room for the name.
	k, big := r.tileScale(b)
	small = small && !big
	scale := func(n int) int { return int(float64(n) * k) }

	// A level: a track along the foot of the tile, the sign that a finger can slide it, with a bar on it
	// showing where the level is. While one slides it, the whole tile fills to the level instead.
	if a := t.Adjust; a != nil && a.Max > a.Min {
		v := a.Value
		if sliding {
			v = adj.value
		}
		frac := min(max((v-a.Min)/(a.Max-a.Min), 0), 1)
		if sliding {
			fill := image.Rect(b.Min.X, b.Min.Y, b.Min.X+int(float64(b.Dx())*frac), b.Max.Y)
			if fill.Dx() > 0 {
				r.roundFill(fill, pal.rad, lerp(pal.card, pal.active, 0.35), lerp(pal.card, pal.active, 0.35))
			}
			t.Value = a.Label(v)
		} else {
			// The track is there whether the level is or not, a light that is off included. The bar on
			// it is a level that is on, and a thermostat's always, dimmer while it is not heating or
			// cooling. Both grow with the tile, as its badge and words do.
			inset := r.s(scale(14))
			track := image.Rect(b.Min.X+inset, b.Max.Y-r.s(scale(9)), b.Max.X-inset, b.Max.Y-r.s(scale(4)))
			tc := lerp(pal.card, pal.sub, 0.22)
			r.roundFill(track, float64(track.Dy())/2, tc, tc)
			if frac > 0 && (t.On || a.Kind == "temperature") {
				bar := image.Rect(track.Min.X, track.Min.Y, track.Min.X+int(float64(track.Dx())*frac), track.Max.Y)
				c := pal.active
				if !t.On {
					c = lerp(pal.card, pal.sub, 0.6)
				}
				if bar.Dx() > 0 {
					r.roundFill(bar, float64(track.Dy())/2, c, c)
				}
			}
		}
	}

	if r.nameBelow {
		r.tileBelow(b, t, pal, scale, big, small)
		return
	}
	pad := r.s(scale(12))
	badge := r.s(scale(44))
	bx, by := b.Min.X+pad, b.Min.Y+(b.Dy()-badge)/2
	ring := image.Rect(bx, by, bx+badge, by+badge)
	r.tileBadge(ring, t, pal, scale(26))

	name, value := fc.label, fc.sub
	if big {
		name, value = r.textFace(false, scale(29)), r.textFace(false, scale(21))
	}
	x := bx + badge + r.s(scale(12))
	room := b.Max.X - pad - x
	lines, nameFace := r.tileName(name, func() font.Face { return r.textFace(false, scale(21)) }, t.Name, room, small)
	mid := b.Min.Y + b.Dy()/2
	if len(lines) == 1 {
		// A tile taller than its words, as one filling the screen is, has room for its value on two
		// lines, and takes them rather than cutting it short: the name goes up to make the room.
		tall := b.Dy() >= r.s(scale(tileH+12))
		if vl := r.tileValue(value, t.Value, room, tall); len(vl) == 2 {
			r.text(nameFace, lines[0], x, mid-r.s(scale(21)), nameInk)
			r.text(value, vl[0], x, mid+r.s(scale(6)), valueInk)
			r.text(value, vl[1], x, mid+r.s(scale(6+tileValueLine)), valueInk)
			return
		}
		r.text(nameFace, lines[0], x, mid-r.s(scale(3)), nameInk)
		r.text(value, r.fit(value, t.Value, room), x, mid+r.s(scale(24)), valueInk)
		return
	}
	// Two lines of name and the value fill the tile; with no value the two sit about its middle. A tile
	// tall enough for a fourth line takes the value on two when it is too long for one, all four lines
	// about its middle.
	if vl := r.tileValue(value, t.Value, room, b.Dy() >= r.s(scale(tileH+2*tileValueLine))); len(vl) == 2 {
		r.text(nameFace, lines[0], x, mid-r.s(scale(32)), nameInk)
		r.text(nameFace, lines[1], x, mid-r.s(scale(9)), nameInk)
		r.text(value, vl[0], x, mid+r.s(scale(16)), valueInk)
		r.text(value, vl[1], x, mid+r.s(scale(16+tileValueLine)), valueInk)
		return
	}
	first, second := -21, 2
	if t.Value == "" {
		first, second = -11, 11
	}
	r.text(nameFace, lines[0], x, mid+r.s(scale(first)), nameInk)
	r.text(nameFace, lines[1], x, mid+r.s(scale(second)), nameInk)
	if t.Value != "" {
		r.text(value, r.fit(value, t.Value, room), x, mid+r.s(scale(25)), valueInk)
	}
}

// tileValue is a tile's value as it is drawn beside its badge, in lines: on one when it fits, and when
// it does not and two asks for it, on two rather than cut short. It breaks where its parts meet ("20° ·
// Auto to 15°" as "20°" and "Auto to 15°") when both parts fit, else between words when that fits on
// two, else where its parts meet with the second cut short; only what still does not fit is cut short,
// and no line is ever wider than room (a word too long for a line is cut, not drawn past the tile).
func (r *paint) tileValue(face font.Face, value string, room int, two bool) []string {
	if !two || r.width(face, value) <= room {
		return []string{value}
	}
	fits := func(lines []string) bool {
		for _, l := range lines {
			if r.width(face, l) > room {
				return false
			}
		}
		return true
	}
	head, tail, sep := strings.Cut(value, " · ")
	if sep && fits([]string{head, tail}) {
		return []string{head, tail}
	}
	lines := r.wrapLines(face, value, room)
	// Only a wrap that kept the whole value: wrapLines cuts its last line short itself, and a cut wrap is
	// no better than the cut break where the parts meet below.
	if len(lines) == 2 && fits(lines) && strings.Join(lines, " ") == strings.Join(strings.Fields(value), " ") {
		return lines
	}
	if sep && r.width(face, head) <= room {
		return []string{head, r.fit(face, tail, room)}
	}
	switch {
	case len(lines) < 2:
		return []string{r.fit(face, value, room)}
	case len(lines) > 2:
		rest := strings.TrimLeft(strings.TrimPrefix(strings.Join(strings.Fields(value), " "), lines[0]), " ")
		lines = []string{lines[0], rest}
	}
	return []string{r.fit(face, lines[0], room), r.fit(face, lines[1], room)}
}

// tileName is a tile's name as it is drawn, in lines and the face to draw them in. A name that fits on
// one line is drawn at the usual size. One that does not, or any name when smaller asks for it, is
// drawn in the smaller face (small is asked for only then), on one line if that is enough and on two if
// not, and only what still does not fit on two is cut short, at the end of the second line.
func (r *paint) tileName(usual font.Face, small func() font.Face, name string, room int, smaller bool) ([]string, font.Face) {
	if name == "" || (!smaller && r.width(usual, name) <= room) {
		return []string{name}, usual
	}
	face := small()
	if face == nil {
		face = usual
	}
	lines := r.wrapLines(face, name, room)
	switch {
	case len(lines) == 0:
		return []string{r.fit(face, name, room)}, face
	case len(lines) > 2:
		// The second line is what is left of the name after the first, with its words a space apart as
		// wrapLines read them. Not the lines it made, joined again: a word too long for a line is
		// split by it, and joining the pieces would put a space in the word.
		rest := strings.TrimLeft(strings.TrimPrefix(strings.Join(strings.Fields(name), " "), lines[0]), " ")
		lines = []string{lines[0], r.fit(face, rest, room)}
	}
	return lines, face
}

// tileBadge draws a tile's round badge in ring, with its icon isz tall: dimmed for a tile that is gone,
// lit for one that is on.
func (r *paint) tileBadge(ring image.Rectangle, t dashboard.Tile, pal dashPal, isz int) {
	fill, ic := lerp(pal.card, pal.sub, 0.14), pal.sub
	switch {
	case t.Gone:
		fill, ic = lerp(pal.card, pal.sub, 0.12), lerp(pal.sub, pal.card, 0.5)
	case t.On:
		fill, ic = lerp(pal.card, pal.active, 0.22), pal.active
	}
	if t.Color.A != 0 && !t.Gone {
		// The card's own color, as Home Assistant's tile card tints its badge with it.
		fill, ic = lerp(pal.card, t.Color, 0.22), t.Color
	}
	r.roundFill(ring, float64(ring.Dx())/2, fill, fill)
	r.mdiIcon(t.Icon, ring.Min.X+(ring.Dx()-r.s(isz))/2, ring.Min.Y+(ring.Dy()-r.s(isz))/2, isz, ic)
}

// tileBelow is a tile with its badge, smaller, and what it is doing along the top, and its name under
// them across the tile's whole width, so a long name has the room it would not have beside the badge;
// one that still does not fit goes to two lines, as tileName has it. scale is tile's: the tile's size
// against the usual one, big whether it is larger, and small whether its name takes the smaller face.
func (r *paint) tileBelow(b image.Rectangle, t dashboard.Tile, pal dashPal, scale func(int) int, big, small bool) {
	fc := r.faces()
	// A tile taller than its words need - the words grow with its width, not its height - has them in
	// the middle of it, with the same room above and below.
	y0 := b.Min.Y + max(0, (b.Dy()-r.s(scale(tileBelowH)))/2)
	pad := r.s(scale(12))
	badge := r.s(scale(36))
	x, top := b.Min.X+pad, y0+r.s(scale(12))
	r.tileBadge(image.Rect(x, top, x+badge, top+badge), t, pal, scale(22))

	name, value := fc.label, fc.sub
	if big {
		name, value = r.textFace(false, scale(29)), r.textFace(false, scale(21))
	}
	vx := x + badge + r.s(scale(10))
	nameInk, valueInk := tileInks(t, pal)
	r.text(value, r.fit(value, t.Value, b.Max.X-pad-vx), vx, top+badge/2+r.s(scale(7)), valueInk)
	lines, nameFace := r.tileName(name, func() font.Face { return r.textFace(false, scale(21)) }, t.Name, b.Dx()-2*pad, small)
	if len(lines) == 2 {
		r.text(nameFace, lines[0], x, y0+r.s(scale(76)), nameInk)
		r.text(nameFace, lines[1], x, y0+r.s(scale(99)), nameInk)
	} else {
		r.text(nameFace, lines[0], x, y0+r.s(scale(86)), nameInk)
	}
}

// row draws one line of an entities card: icon, name, and at the end a switch or the state.
func (r *paint) row(b image.Rectangle, t dashboard.Tile, pal dashPal, adj dashAdjusting) {
	fc := r.faces()
	pad := r.s(cardPad) + r.s(4)
	isz := 28
	ic := pal.sub
	if t.On {
		ic = pal.active
	}
	if t.Gone {
		ic = lerp(pal.sub, pal.card, 0.5)
	}
	r.mdiIcon(t.Icon, b.Min.X+pad, b.Min.Y+(b.Dy()-r.s(isz))/2, isz, ic)
	x := b.Min.X + pad + r.s(isz) + r.s(18)
	right := b.Max.X - pad

	value := t.Value
	if t.Adjust != nil && adj.entity == t.Adjust.Entity {
		value = t.Adjust.Label(adj.value)
	}
	switch {
	case t.Switch && !(t.Adjust != nil && adj.entity == t.Adjust.Entity):
		sw := image.Rect(right-r.s(46), b.Min.Y+(b.Dy()-r.s(24))/2, right, b.Min.Y+(b.Dy()+r.s(24))/2)
		track := lerp(pal.card, pal.sub, 0.35)
		if t.On {
			track = pal.accent
		}
		r.roundFill(sw, float64(sw.Dy())/2, track, track)
		knob := sw.Dy() - r.s(6)
		kx := sw.Min.X + r.s(3)
		if t.On {
			kx = sw.Max.X - r.s(3) - knob
		}
		// The same knob on or off: it was the accent on a track of the accent, 2:1 against it, and the
		// switch read as a blank pill. Where it sits says which, and now so does the track.
		kc := lerp(pal.text, pal.card, 0.1)
		if t.On && colorContrast(kc, track) < 2.5 {
			kc = pal.card
		}
		k := image.Rect(kx, sw.Min.Y+r.s(3), kx+knob, sw.Min.Y+r.s(3)+knob)
		r.roundFill(k, float64(knob)/2, kc, kc)
		right = sw.Min.X - r.s(12)
	default:
		vw := r.width(fc.value, value)
		vw = min(vw, (right-x)/2)
		r.text(fc.value, r.fit(fc.value, value, vw), right-vw, b.Min.Y+b.Dy()/2+r.s(10), pal.sub)
		right -= vw + r.s(12)
	}
	r.text(fc.label, r.fit(fc.label, t.Name, right-x), x, b.Min.Y+b.Dy()/2+r.s(10), pal.text)
}

// graphHeight is a graph card's height in pixels. Home Assistant's default sensor card is two grid
// rows, which keeps graphH; each row past two adds half a graphH plus the card gap, clamped to the
// visible panel height.
func (r *paint) graphHeight(high int) int {
	one := r.s(graphH)
	h := one
	if high > 2 {
		h += (high - 2) * (one/2 + r.s(dashGap))
	}
	if limit := r.h - 2*r.s(dashSide); limit > 0 {
		h = min(h, limit)
	}
	return h
}

// graphCard draws a sensor card: its icon, name and reading, and its recent history as a line with
// the ground under it tinted.
func (r *paint) graphCard(b image.Rectangle, g dashboard.Graph, pal dashPal) {
	fc := r.faces()
	r.card(b, pal.rad, pal.card)
	pad := r.s(cardPad) + r.s(4)
	r.mdiIcon(g.Icon, b.Min.X+pad, b.Min.Y+pad, 26, pal.sub)
	r.text(fc.label, r.fit(fc.label, g.Name, b.Dx()-2*pad-r.s(40)), b.Min.X+pad+r.s(38), b.Min.Y+pad+r.s(22), pal.sub)
	r.text(fc.header, g.Value, b.Min.X+pad, b.Min.Y+pad+r.s(66), pal.text)

	line := pal.accent
	if g.Color.A != 0 {
		line = g.Color
	}
	r.historyLine(image.Rect(b.Min.X+r.s(6), b.Min.Y+pad+r.s(78), b.Max.X-r.s(6), b.Max.Y-r.s(10)), g.Points, line)
}

// historyLine draws points, oldest first and NaN where there is nothing, as a line across area from
// its lowest value to its highest, with the ground under the line tinted. A gap is left at a NaN.
func (r *paint) historyLine(area image.Rectangle, points []float64, line color.RGBA) {
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, v := range points {
		if !math.IsNaN(v) {
			lo, hi = min(lo, v), max(hi, v)
		}
	}
	if math.IsInf(lo, 1) {
		return
	}
	if hi-lo < 1e-9 {
		lo, hi = lo-1, hi+1
	}
	n := len(points)
	yAt := func(v float64) int {
		return area.Max.Y - int((v-lo)/(hi-lo)*float64(area.Dy()-r.s(4))) - r.s(2)
	}
	// color.RGBA is premultiplied: a translucent color has its channels scaled by its alpha.
	const tint = 48
	fill := color.RGBA{uint8(int(line.R) * tint / 255), uint8(int(line.G) * tint / 255), uint8(int(line.B) * tint / 255), tint}
	thick := max(r.s(3), 2)
	prev := -1
	for px := area.Min.X; px < area.Max.X; px++ {
		// The value at this column, between the two points either side of it.
		f := float64(px-area.Min.X) / float64(max(area.Dx()-1, 1)) * float64(n-1)
		i := int(f)
		a, c := points[i], points[min(i+1, n-1)]
		if math.IsNaN(a) || math.IsNaN(c) {
			prev = -1
			continue
		}
		v := a + (c-a)*(f-float64(i))
		y := yAt(v)
		washOver(r.dst, image.Rect(px, y, px+1, area.Max.Y), fill)
		top, bottom := y, y
		if prev >= 0 {
			top, bottom = min(prev, y), max(prev, y)
		}
		draw.Draw(r.dst, image.Rect(px, top-thick/2, px+1, bottom+thick-thick/2), image.NewUniform(line), image.Point{}, draw.Src)
		prev = y
	}
}

// severity colors are Home Assistant's own for a gauge's bands.
var severity = map[string]color.RGBA{
	"green":  {0x43, 0xa0, 0x47, 255},
	"yellow": {0xff, 0xa6, 0x00, 255},
	"red":    {0xdb, 0x44, 0x37, 255},
}

// gaugeCard draws a gauge card: a half ring filled as far as the reading goes, the reading in its
// middle and the name under it.
func (r *paint) gaugeCard(b image.Rectangle, g dashboard.Gauge, pal dashPal) {
	fc := r.faces()
	r.card(b, pal.rad, pal.card)
	outer := float64(min(b.Dx()/2-r.s(24), r.s(84)))
	thick := outer * 0.24
	cx := float64(b.Min.X) + float64(b.Dx())/2
	cy := float64(b.Min.Y) + float64(r.s(20)) + outer
	on, ok := severity[g.Severity]
	if !ok {
		on = pal.accent
	}
	track := lerp(pal.card, pal.sub, 0.25)
	for py := int(cy - outer - 1); py <= int(cy)+1; py++ {
		for px := int(cx - outer - 1); px <= int(cx+outer)+1; px++ {
			dx, dy := float64(px)+0.5-cx, float64(py)+0.5-cy
			if dy > 0.5 {
				continue
			}
			d := math.Hypot(dx, dy)
			cover := min(clamp01(outer-d+0.5), clamp01(d-(outer-thick)+0.5))
			if cover <= 0 || !image.Pt(px, py).In(r.dst.Rect) {
				continue
			}
			angle := math.Atan2(-dy, dx) // π at the left end, 0 at the right
			c := track
			if angle >= math.Pi*(1-g.Frac) {
				c = on
			}
			i := r.dst.PixOffset(px, py)
			cur := color.RGBA{r.dst.Pix[i], r.dst.Pix[i+1], r.dst.Pix[i+2], 255}
			mixed := lerp(cur, c, cover)
			r.dst.Pix[i], r.dst.Pix[i+1], r.dst.Pix[i+2] = mixed.R, mixed.G, mixed.B
		}
	}
	vw := r.width(fc.header, g.Value)
	r.text(fc.header, g.Value, int(cx)-vw/2, int(cy)-r.s(4), pal.text)
	name := r.fit(fc.label, g.Name, b.Dx()-2*r.s(cardPad))
	r.text(fc.label, name, int(cx)-r.width(fc.label, name)/2, b.Max.Y-r.s(18), pal.sub)
}

// pictureCard draws a camera's snapshot or a picture, filling the card, with its name along the foot.
func (r *paint) pictureCard(b image.Rectangle, p dashboard.Picture, pal dashPal) {
	r.card(b, pal.rad, pal.card)
	var fading *picFade
	if msg, ok := pictureNote(p); ok {
		fc := r.faces()
		r.text(fc.sub, msg, b.Min.X+(b.Dx()-r.width(fc.sub, msg))/2, b.Min.Y+b.Dy()/2, pal.sub)
	} else {
		inner := b.Inset(r.s(cardPicIn))
		fading = r.fadeOf(p, inner, inner, true, pal)
		if clip := inner.Intersect(r.dst.Rect); fading != nil && !clip.Empty() {
			r.picSky.drawn = append(r.picSky.drawn, movingPicture{frame: b, pic: inner, clip: clip, p: p, pal: pal, card: true, fade: fading})
		}
	}
	r.cardFace(b, p, fading)
}

// cardPicIn is how far in from its card's edge a picture is.
const cardPicIn = 2

// cardFace is a picture card's picture, when there is one to draw, or what its fade has come to, and its
// name along the foot.
func (r *paint) cardFace(b image.Rectangle, p dashboard.Picture, fading *picFade) {
	inner := b.Inset(r.s(cardPicIn))
	if fading != nil {
		xfade.Draw(r.dst, inner.Min, fading.from, fading.to, fading.weight)
	} else if _, ok := pictureNote(p); !ok {
		picscale.CatmullRom.Scale(r.dst, inner, p.Image, cover(p.Image.Bounds(), inner), draw.Src)
	}
	if p.Name != "" {
		band := image.Rect(b.Min.X, b.Max.Y-r.s(40), b.Max.X, b.Max.Y)
		washOver(r.dst, band, color.RGBA{0, 0, 0, 140})
		fc := r.faces()
		r.text(fc.label, r.fit(fc.label, p.Name, b.Dx()-2*r.s(cardPad)), b.Min.X+r.s(cardPad), b.Max.Y-r.s(12), color.RGBA{255, 255, 255, 255})
	}
}

// cover is the part src of a picture that has the proportions of the frame dst, centered: the
// picture fills the frame, and what does not fit is cut off at the edges rather than squeezed.
func cover(src, dst image.Rectangle) image.Rectangle {
	sw, sh, dw, dh := src.Dx(), src.Dy(), dst.Dx(), dst.Dy()
	if sw <= 0 || sh <= 0 || dw <= 0 || dh <= 0 {
		return src
	}
	// At least a pixel: a picture far narrower or flatter than its frame would otherwise come to
	// nothing, and draw nothing.
	if sw*dh > sh*dw {
		w := max(1, sh*dw/dh)
		x := src.Min.X + (sw-w)/2
		return image.Rect(x, src.Min.Y, x+w, src.Max.Y)
	}
	h := max(1, sw*dh/dw)
	y := src.Min.Y + (sh-h)/2
	return image.Rect(src.Min.X, y, src.Max.X, y+h)
}

// connectPath is where on the setup page Connect to Home Assistant is (setup's ha_signin.go).
const connectPath = "/setup?tab=network#sec-haaccess"

// connectAddress is the setup page's address on this device for a phone to open, or nothing when the
// device has no address to give (a variable for the previews, which show a made-up one).
var connectAddress = func() string {
	for _, ip := range metrics.Addresses() {
		if v4 := ip.To4(); v4 != nil {
			return fmt.Sprintf("http://%s:%d", v4, web.Port)
		}
	}
	return ""
}

// connectPage is a drawn dashboard's page while the device has no access to Home Assistant: what to
// do, and a QR code that opens the setup page at Connect to Home Assistant, with the page's address
// under it for typing into a computer's browser instead, where a password manager fills the sign-in (#567).
func (r *paint) connectPage(msg, at string, area image.Rectangle, pal dashPal) {
	fc := r.faces()
	side := min(area.Dy()*44/100, area.Dx()*40/100)
	lines := r.wrapLines(fc.label, msg, area.Dx()*86/100)
	line := r.s(30)
	total := side + r.s(24) + len(lines)*line + r.s(14) + line
	y := area.Min.Y + (area.Dy()-total)/2
	x := area.Min.X + (area.Dx()-side)/2
	r.qrCode(at+connectPath, image.Rect(x, y, x+side, y+side))
	y += side + r.s(24)
	for _, l := range lines {
		y += line
		r.text(fc.label, l, area.Min.X+(area.Dx()-r.width(fc.label, l))/2, y, pal.sub)
	}
	y += r.s(14) + line
	typed := at + "/setup" // the words say where on it; a short address is what gets typed right
	r.text(fc.label, typed, area.Min.X+(area.Dx()-r.width(fc.label, typed))/2, y, pal.text)
}
