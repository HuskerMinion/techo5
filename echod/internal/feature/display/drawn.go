//go:build !dot

package display

import (
	"image"
	"log/slog"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mdi"
)

// The drawn dashboard's touch: a tap on a tile or a row does what it says, a finger moving up or down
// scrolls, and one moving along a tile with a level slides the level. Its drawing is drawn_cards.go.

// dashTile is a tile where the page last drew it, for a tap to find.
type dashTile struct {
	r      image.Rectangle
	action *dashboard.Action
	adjust *dashboard.Adjust
	entity string // the entity it shows, for a long press to open its sheet
	name   string // the name the tile shows, for its sheet to be headed with (the card's own, where it sets one)
	// tess is a Tessera tile's place in its layout, one past it (zero for none); page is a page of the
	// Tessera page a tap goes to, one past it; ctl is one of a Tessera tile's controls (tessera.go).
	tess, page int
	ctl        string
}

// drawnDrag is a finger moving on the drawn dashboard: undecided until it has moved far enough to
// say, then a scroll (up or down) or a slide (along a tile with a level).
type drawnDrag struct {
	at          image.Point
	startScroll int
	tile        *dashTile
	sliding     bool
	scrolling   bool
	value       float64 // the slid level, while sliding
	// down is a finger that came down on the page; moved is one that has gone further than a hold
	// allows, so it is not a long press.
	down, moved bool
	// held is a finger that stayed put until it was a long press, which acted then (tileHeld): where it
	// lifts does nothing more.
	held bool
	// onSheet is a finger that came down on the color sheet: only one of those that moves chooses
	// where it lifts, so a drag from the page under the sheet does not set what it ends over.
	onSheet bool
	// slider is the sheet's slider the finger came down on, if it did: it follows the finger along,
	// and is set where the finger lifts.
	slider *sheetSlider
}

// colorZone is a part of the color sheet where it was drawn (color_sheet.go): Done, the band of whites
// from lo to hi kelvin, or a color whose hue is value.
type colorZone struct {
	r             image.Rectangle
	kind          int
	value, lo, hi float64
}

// mediaZone is a part of the media sheet where it was drawn (media_sheet.go); index is the favorite's
// or the speaker's.
type mediaZone struct {
	r     image.Rectangle
	kind  int
	index int
	id    string // what the part stands for, where an index alone could point at another by the next frame
}

// sheetSlider is a slider on a sheet where it was drawn: the color sheet's band of whites or of
// colors, the media sheet's volume, or a grouped speaker's volume along its button, from lo at its
// left end to hi at its right.
type sheetSlider struct {
	kind   int // colorPartWhite, colorPartHue, mediaPartVolume, mediaPartSpeaker or fanPartSpeed
	r      image.Rectangle
	lo, hi float64
	entity string  // the speaker, for mediaPartSpeaker; the fan, for fanPartSpeed
	step   float64 // the steps a fan's speed takes, for fanPartSpeed
	// from and base are, on a speaker's button, where the finger came down and the volume it had: the
	// button is no bar to aim at, so the volume moves by as much as the finger does, as a tile's level.
	from int
	base float64
}

// at is the value under x, kept to the slider's ends when the finger is past them.
func (s sheetSlider) at(x int) float64 {
	f := float64(x-s.r.Min.X) / float64(max(s.r.Dx()-1, 1))
	return s.lo + min(max(f, 0), 1)*(s.hi-s.lo)
}

// holdStill is how far a finger may wander and still be a long press: the touchscreen's own
// followMove, so a finger it began to follow never is, and one it did not always is. Any less left a
// slow press that drifted between the two as neither a long press nor a tap.
const holdStill = 12

// tapWander is how far a finger may travel on a tile and still have tapped it, in the Show 5's pixels:
// the touchscreen's own allowance for a tap everywhere else (tapMove). On a dashboard a finger is
// followed as soon as it moves (followMove), and one that rolled a little further than that as it
// pressed was neither a tap nor a long press, and did nothing.
const tapWander = 24

// wanderedTap is whether the finger of dr, lifting at x, y, was a tap that wandered: it moved, but not
// far, slid nothing, and lifted on the tile it came down on.
func (d *Display) wanderedTap(dr drawnDrag, x, y int) bool {
	if !dr.moved || dr.sliding || dr.tile == nil || d.r == nil {
		return false
	}
	w := d.r.s(tapWander)
	return abs(x-dr.at.X) <= w && abs(y-dr.at.Y) <= w && image.Pt(x, y).In(dr.tile.r)
}

// dashAdjusting is the level a finger is sliding, for the tile to draw it.
type dashAdjusting struct {
	entity string
	value  float64
}

var (
	iconFont  *opentype.Font
	iconOnce  sync.Once
	iconFaces sync.Map // size in pixels → font.Face

	textFaces sync.Map // textKey → font.Face
)

// textKey is a text face made for a big dashboard tile: its font, bold or not, and its size in pixels.
type textKey struct {
	font fontKey
	bold bool
	px   int
}

// textFace is the screen's own font at size, regular or bold, made once: for the dashboard's bigger
// tiles, whose words grow with them past the fixed sizes the rest of the page uses.
func (r *paint) textFace(bold bool, size int) font.Face {
	return r.textFacePx(bold, r.s(size))
}

// textFacePx is textFace at px pixels, unscaled: for a page that sizes its words by its own measure,
// as the rooms page does by its circle's.
func (r *paint) textFacePx(bold bool, px int) font.Face {
	key := textKey{r.faceKey(), bold, px}
	if fc, ok := textFaces.Load(key); ok {
		return fc.(font.Face)
	}
	fc := key.font.face(bold, float64(key.px))
	if fc == nil {
		return nil
	}
	// The faces of a font no longer in use go: they keep the owner's own font files they were made
	// from open (lib/fonts), a removed one's space not freed, a replaced one read as it was. Only the
	// font's: the same font at another text size stays, since the month and the week are drawn at
	// 125% in the same frame as a card at the size chosen (calendar_cap.go), and dropping one size to
	// make the other made both again every frame.
	textFaces.Range(func(k, _ any) bool {
		if f := k.(textKey).font; f.name != key.font.name || f.gen != key.font.gen {
			textFaces.Delete(k)
		}
		return true
	})
	textFaces.Store(key, fc)
	return fc
}

// iconFace is the icon font at size, made once.
func (r *paint) iconFace(size int) font.Face {
	return iconFacePx(r.s(size))
}

// iconFacePx is the icon font at px pixels, unscaled, made once.
func iconFacePx(px int) font.Face {
	iconOnce.Do(func() {
		f, err := opentype.Parse(mdi.Font)
		if err != nil {
			slog.Error("parsing the icon font failed", "err", err)
			return
		}
		iconFont = f
	})
	if iconFont == nil {
		return nil
	}
	if fc, ok := iconFaces.Load(px); ok {
		return fc.(font.Face)
	}
	fc, err := opentype.NewFace(iconFont, &opentype.FaceOptions{Size: float64(px), DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil
	}
	// Shared: a page painted in bands draws its icons from several cores at once (paint_bands.go).
	fc = fonts.Shared(fc)
	iconFaces.Store(px, fc)
	return fc
}

// wrapLines breaks text into lines no wider than w (wrapBy, which cuts a Japanese run between its
// characters), the last one cut short to fit if a single word is wider than the line.
func (r *paint) wrapLines(face font.Face, text string, w int) []string {
	lines := wrapBy(func(s string) int { return r.width(face, s) }, text, w)
	if n := len(lines); n > 0 {
		lines[n-1] = r.fit(face, lines[n-1], w)
	}
	return lines
}

// drawnTap is a tap on the drawn dashboard: on a tile, it does what the tile says.
func (d *Display) drawnTap(x, y int) {
	if d.roomsUp() {
		d.roomTap(x, y)
		return
	}
	if d.colorTap(x, y) {
		return
	}
	d.tileTap(d.tileAt(x, y), x)
}

// tileTap does what tile t says to a tap at x across it. A tap that wandered names its tile as it was
// when the finger came down: the page may have scrolled under it since (drawnRelease).
func (d *Display) tileTap(t *dashTile, x int) {
	switch {
	case t == nil:
	case t.action != nil:
		slog.Info("dashboard tap", "entity", t.action.Entity, "service", t.action.Service, "view", t.action.View)
		d.tileAction(t)
	case strings.HasPrefix(t.entity, "climate."):
		// A thermostat whose card sets no tap of its own (more-info, Home Assistant's default for it):
		// its controls (climatePress).
		d.climatePress(t, x)
	case strings.HasPrefix(t.entity, "alarm_control_panel."):
		// An alarm panel whose card sets no tap of its own (more-info): its buttons and keypad.
		d.alarmPress(t)
	case strings.HasPrefix(t.entity, "vacuum."):
		// A vacuum whose card sets no tap of its own (more-info): its controls (vacuumPress).
		d.vacuumPress(t)
	}
}

// tileAt is the tile under a point, as the page last drew it.
func (d *Display) tileAt(x, y int) *dashTile {
	if d.r == nil {
		return nil
	}
	tiles, _ := d.r.dash()
	for i := range tiles {
		if image.Pt(x, y).In(tiles[i].r) {
			t := tiles[i]
			return &t
		}
	}
	return nil
}

// drawnHold is a finger coming down on the drawn dashboard; what it is doing is decided as it moves.
func (d *Display) drawnHold(x, y int) {
	if d.roomsUp() {
		d.roomDown(x, y)
		return
	}
	t := d.tileAt(x, y)
	d.mu.Lock()
	d.dashDrag.at = image.Pt(x, y)
	d.dashDrag.tile = t
	d.dashDrag.down = true
	d.mu.Unlock()
	onSheet := d.onColorSheet(x, y)
	var slider *sheetSlider
	if onSheet {
		if s, ok := d.sliderAt(x, y); ok {
			slider = &s
		}
	}
	d.mu.Lock()
	d.dashDrag.onSheet, d.dashDrag.slider = onSheet, slider
	d.mu.Unlock()
	if slider != nil {
		d.sliderBegins(*slider)
	}
	if onSheet {
		d.libDragStart(x, y) // the music library scrolls under a finger (library_draw.go)
	}
}

// slideStart is how far a finger moves before it counts as a scroll or a slide rather than a tap
// that wandered.
const slideStart = 14

// drawnMove is the finger moving: once it has gone far enough, up or down is a scroll that follows
// it, and along a tile with a level is that level following it, a tile's width from one end of its
// range to the other.
func (d *Display) drawnMove(x, y int) {
	if d.roomsUp() {
		d.roomMove(x, y)
		return
	}
	sheet := d.colorOpen()
	_, content := d.r.dash()
	d.mu.Lock()
	dr := &d.dashDrag
	dx, dy := x-dr.at.X, y-dr.at.Y
	if abs(dx) > holdStill || abs(dy) > holdStill {
		dr.moved = true
	}
	if sheet {
		// The sheet is over the page: nothing under it scrolls or slides. That the finger moved is
		// kept, for where it lifts (drawnRelease), and a slider it came down on follows it.
		slider, moved, onSheet := dr.slider, dr.moved, dr.onSheet
		d.mu.Unlock()
		if onSheet && d.libDragMove(x, y) {
			return
		}
		if slider != nil && slider.slides(moved) {
			d.slideSheet(*slider, x, false)
		}
		return
	}
	defer d.mu.Unlock()
	if !dr.sliding && !dr.scrolling {
		switch {
		case abs(dx) > d.r.s(slideStart) && abs(dx) > abs(dy) && dr.tile != nil && dr.tile.adjust != nil:
			dr.sliding, dr.value = true, dr.tile.adjust.Value
			dr.at.X = x // measured from here, so the level does not jump by the slack
			dx = 0
		case abs(dy) > d.r.s(slideStart):
			dr.scrolling = true
		}
		if dr.sliding || dr.scrolling {
			// A hold that opened no sheet (one did, and this would be the sheet's) is a slide or a
			// scroll now, and its lift sets the level or ends the scroll; nor is the tile pressed.
			dr.held = false
			d.dropPressLocked()
		}
	}
	switch {
	case dr.scrolling:
		most := max(content-d.r.h, 0)
		d.dashScroll = min(max(dr.startScroll-dy, 0), most)
	case dr.sliding:
		a := dr.tile.adjust
		span := float64(dr.tile.r.Dx())
		dr.value = a.Snap(a.Value + float64(dx)/span*(a.Max-a.Min))
		d.dashAdjust = dashAdjusting{entity: a.Entity, value: dr.value}
	}
}

// drawnRelease is the finger lifting at x, y: a slide sets its level. A finger that stayed put until
// it was a long press has acted already (tileHeld). With the color sheet up, it is the sheet's.
func (d *Display) drawnRelease(x, y int) {
	if d.roomsUp() {
		d.roomRelease(x, y)
		return
	}
	d.mu.Lock()
	dr := d.dashDrag
	d.dashDrag = drawnDrag{}
	d.dashAdjust = dashAdjusting{}
	d.mu.Unlock()
	if dr.held {
		return // the long press opened what it opens: the lift is not a tap on that, nor beside it
	}
	if dr.moved && !dr.onSheet && d.colorOpen() {
		return // a drag from the page under the sheet: nothing on the sheet was chosen
	}
	if dr.moved && dr.onSheet && dr.slider == nil && d.pageSwipeOnSheet(dr.at, x, y) {
		return
	}
	if dr.moved && dr.onSheet && dr.slider == nil && !d.samePartOnSheet(dr.at, image.Pt(x, y)) {
		return // a drag that lifted on another part of the sheet: neither was tapped
	}
	if dr.slider != nil && d.colorOpen() && dr.slider.slides(dr.moved) {
		d.slideSheet(*dr.slider, x, true) // where it lifted, wherever it went on the way
		return
	}
	// A finger held still on an item in the music library is its action sheet, not a tap.
	if dr.down && !dr.moved && dr.onSheet && dr.slider == nil && d.libraryHold(x, y) {
		return
	}
	if d.colorTap(x, y) {
		return
	}
	switch {
	case dr.sliding && dr.tile != nil && dr.tile.adjust != nil:
		slog.Info("dashboard slide", "entity", dr.tile.adjust.Entity, "to", dr.value)
		dashboard.Get().SetLevel(*dr.tile.adjust, dr.value)
	case d.wanderedTap(dr, x, y):
		// The little it scrolled on the way is put back: it was a tap.
		if dr.scrolling {
			d.mu.Lock()
			d.dashScroll = dr.startScroll
			d.mu.Unlock()
		}
		// The tile it came down on, not what is under that point now: the last frame was drawn
		// scrolled, and a press near a tile's edge would land on its neighbor.
		d.tileTap(dr.tile, dr.at.X)
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
