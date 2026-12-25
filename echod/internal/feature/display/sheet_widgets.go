//go:build !dot

package display

import (
	"image"
	"image/color"
	"math"
	"slices"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// The settings screen's parts, shared by the Show and the Spot: its categories, rows and their
// controls, lists of choices, scrolling, the zones taps are matched to, and the anti-aliased shapes
// they are drawn from. Every shape is a rounded rectangle, circle or stroke with soft shadows,
// drawn from the five palette colors, so it follows whichever theme is in force.

// The palette the settings screen draws with: the ground, the accent, text, dim text and rules. The
// Show sets them from its theme (applyTheme); the Spot from its own colors.
var (
	walnut = color.RGBA{0x1c, 0x15, 0x11, 0xff}
	amber  = color.RGBA{0xe9, 0xa2, 0x3b, 0xff}
	cream  = color.RGBA{0xe8, 0xdc, 0xc8, 0xff}
	dim    = color.RGBA{0x8a, 0x7d, 0x6c, 0xff}
	ember  = color.RGBA{0x3a, 0x2c, 0x22, 0xff}
)

// paint is a canvas the settings parts draw on, with the zones taps are matched to. The Show's and
// the Spot's renderers both carry one.
type paint struct {
	dst  *image.RGBA
	w, h int

	// zones are where taps mean something in the frame last drawn, read by the touch goroutine under
	// zmu; pending is the frame being drawn. cardMax and pickMax are how far the card and an open
	// list could scroll in it.
	zmu              sync.Mutex
	zones, pending   []zone
	cardMax, pickMax int

	// fc is the text sizes, when a device sets its own; round is a round panel, whose scroll
	// indicator follows the circle's edge.
	fc    *sheetFaces
	round bool

	// rowCard is the card the rows are planned for, when a round panel's rows may take more than one
	// line (row_wrap.go); empty on the Show, whose rows keep one line each.
	rowCard image.Rectangle

	// glass holds what is behind a raindrop on the glass while it is drawn (weatherfx_glass.go).
	glass []uint8
	// picSky is the weather over the pictures of a drawn dashboard (picture_weather.go).
	picSky picWeather
	// wordsFade is the words over a slideshow photo fading in (words_fade.go).
	wordsFade wordsFade
	// onBackdrop is drawing the cards that sit on the backdrop, between frostBegin and frostEnd, and
	// frostPix the backdrop's blur, which they show when the skin's cards are frosted (skin_frost.go).
	onBackdrop bool
	frostPix   []uint8
	frostKept  *frostKept // the blur frostPix is, and the fills worked out over it
	// kept is the skin pack cards drawn lately, to copy back rather than draw again (card_keep.go).
	kept cardKeep

	// marked is a mark in a color that means something drawn in the frame being drawn: the header's
	// "microphone off" pill, Talk red while live. The Show takes the skin's filter off for that frame
	// (unskinned), so those keep their colors.
	marked bool
	// footAt is where the controls along the page's foot begin in the frame being drawn - the music
	// strip, the Now Playing transport, the Tessera page's dots - and 0 with none there: a cue's
	// captions sit above them (captions), so a tap on them does what it does.
	footAt int

	// font is the screen font the faces in use were made in (font.go), "" for Go, fontGen the
	// fonts of the owner's own when they were (lib/fonts.Generation), and textSize the text size they
	// were drawn at (text_size.go).
	font     string
	fontGen  uint64
	textSize int

	// The drawn dashboard's tiles where they were last drawn, and how far it can scroll; bigTiles is
	// the Dashboard tiles setting asking for them larger, and nameBelow the Dashboard tile layout asking
	// for the name under the badge, for the frame being drawn. dashSlideshow holds the Show's active
	// slideshow photo while drawing a dashboard whose skin asks for a slideshow background.
	dashTiles     []dashTile
	dashContent   int
	roomsAt       roomShown // the rooms page where it was last drawn (drawn_rooms.go), under zmu
	bigTiles      bool
	nameBelow     bool
	dashSlideshow *image.RGBA

	// The color sheet's parts and the sheet itself where they were last drawn, under zmu: empty while
	// no sheet is up (color_sheet.go).
	colorZones []colorZone
	colorCard  image.Rectangle
	// The media sheet's likewise (media_sheet.go).
	mediaZones        []mediaZone
	mediaCard         image.Rectangle
	mediaPages        int // the pages of favorites the sheet has
	mediaSpeakerPages int // and of speakers

	// captionsAt is where a cue turn's captions were drawn in the frame last drawn, under zmu: empty
	// while there are none (turn_cue.go).
	captionsAt image.Rectangle
	longerAt   image.Rectangle // the sign of longer listening as last drawn, for a tap (turn_longer.go)

	// sNum and sDen scale this screen's fixed sizes against the panel the layout was drawn for. The
	// Echo Show 5 is that panel and stays 1:1; the Show 8 is 4:3 of it across.
	//
	// Positions taken from w and h need no scaling and must not be given any — they already land in
	// the right place on any panel, and that is most of this layout. What needs it is everything
	// absolute: a padding, a row height, a corner radius, the thickness of a line, the size of a
	// piece of text. Zero means 1:1, so a paint that never sets these behaves exactly as before.
	sNum, sDen int

	// over is drawing words over a photo (readable.go).
	over overPhoto

	// press is the finger the frame in hand shows a press under (press_draw.go). Only the Show sets it.
	press pressView

	// oneTint is drawing the night clock, whose text is all in the one color it is drawn in: an emoji
	// too, in shades of it rather than its own colors (lib/fonts, DrawStringTinted).
	oneTint bool
}

// s scales a fixed size to this screen. Every size written as a literal in this package is in the
// Show 5's pixels, because that is the panel the layout was drawn on and measured against.
func (p *paint) s(n int) int {
	if p.sDen == 0 || p.sNum == p.sDen {
		return n
	}
	if n < 0 {
		return -((-n*p.sNum + p.sDen/2) / p.sDen)
	}
	return (n*p.sNum + p.sDen/2) / p.sDen
}

// The settings screen's fixed sizes, scaled to the screen in hand. The Base values beside them are
// the Show 5's, which is the panel every number in this package was chosen on.
func (p *paint) railW() int       { return p.s(railWBase) }
func (p *paint) navTop() int      { return p.s(navTopBase) }
func (p *paint) navH() int        { return p.s(navHBase) }
func (p *paint) navGap() int      { return p.s(navGapBase) }
func (p *paint) cardIn() int      { return p.s(cardInBase) }
func (p *paint) cardRad() float64 { return float64(p.s(cardRadBase)) }
func (p *paint) headerH() int     { return p.grownForText(p.s(headerHBase)) }
func (p *paint) rowH() int        { return p.grownForText(p.s(rowHBase)) }
func (p *paint) rowIn() int       { return p.s(rowInBase) }

// wordsIn is how far in from the card's edge a row's words start: past its mark, on a row with one.
func (p *paint) wordsIn(row settingRow) int {
	if row.mark != nil && !p.planned() {
		return p.rowIn() + p.s(rowMarkW)
	}
	return p.rowIn()
}

// rowMarkW is the room a row's mark takes before its words, the gap after it included.
const rowMarkW = 58

// rowHeight is how tall row is drawn on card: a heading is shorter than a row with something on it,
// and a Show row whose words take more lines, or whose button stands over its chip, is taller. It is
// measured on the card the row is drawn on, the settings card's or the drawer's narrower panel.
func (p *paint) rowHeight(card image.Rectangle, row settingRow) int {
	if row.kind == ctlHeading {
		return p.s(headHBase)
	}
	if p.planned() {
		return p.planRow(p.rowCard, row).h
	}
	h := p.rowH()
	if p.stacked(card, row) {
		h += p.s(stackStep)
	}
	labels, subs := p.wordLines(card, row)
	return h + p.extraLines(row, labels, subs)
}

// extraLines is how much taller a Show row is for the lines its words take past one each.
func (p *paint) extraLines(row settingRow, labels, subs []string) int {
	fc := p.faces()
	h := 0
	if n := len(labels); n > 1 {
		h += (n - 1) * p.labelFace(row).Metrics().Height.Ceil()
	}
	if n := len(subs); n > 1 {
		h += (n - 1) * fc.sub.Metrics().Height.Ceil()
	}
	return h
}

// labelFace is the face a row's name is drawn in.
func (p *paint) labelFace(row settingRow) font.Face {
	if row.bold {
		return p.faces().labelBold
	}
	return p.faces().label
}

// wordLines is a Show row's name on up to two lines and the line under it on up to three, in the room
// beside its control, for words in a longer language than the row was drawn for; each is nil when it
// fits on one line, and both on a planned row, which lays its own out.
func (p *paint) wordLines(card image.Rectangle, row settingRow) (labels, subs []string) {
	if p.planned() || row.kind == ctlHeading || row.kind == ctlSwatches || row.kind == ctlDays {
		return nil, nil
	}
	fc := p.faces()
	room := card.Max.X - p.s(26) - p.controlWidth(card, row) - p.s(rowGap) - (card.Min.X + p.wordsIn(row))
	if row.locked {
		room -= p.s(lockGap + lockW)
	}
	if face := p.labelFace(row); p.width(face, row.label) > room {
		labels = p.wrapClip(face, row.label, room, 2)
	}
	if row.sub != "" && p.width(fc.sub, row.sub) > room {
		subs = p.wrapClip(fc.sub, row.sub, room, 3)
	}
	return labels, subs
}

// stackStep is how much taller a row is when its button stands over its value's chip.
const stackStep = 48

// stacked says whether a Show row's button stands over its value's chip instead of beside it: only a
// choice with a button, and only when its words would not fit beside the two.
func (p *paint) stacked(card image.Rectangle, row settingRow) bool {
	if p.planned() || row.kind != ctlChoice || row.button == "" {
		return false
	}
	fc := p.faces()
	room := card.Max.X - p.s(26) - p.sideBySideWidth(row) - p.s(rowGap) - (card.Min.X + p.wordsIn(row))
	return max(p.width(fc.label, row.label), p.width(fc.sub, row.sub)) > room
}

// sideBySideWidth is a choice row's chip and button beside each other.
func (p *paint) sideBySideWidth(row settingRow) int {
	fc := p.faces()
	return p.width(fc.value, row.value) + p.s(58) + p.width(fc.button, row.button) + p.s(44+12)
}

// rowsHeight is how tall rows are on card, one under another.
func (p *paint) rowsHeight(card image.Rectangle, rows []settingRow) int {
	h := 0
	for _, row := range rows {
		h += p.rowHeight(card, row)
	}
	return h
}

// scaled reports whether this screen differs from the one the layout was drawn for.
// sf is s for the float sizes the rounded-shape helpers take: radii, blurs and stroke widths.
func (p *paint) sf(n int) float64 { return float64(p.s(n)) }

// sk is the scale as a factor, for the float sizes that are not whole pixels: a stroke's width, a
// point of a line drawing. Exactly 1 on the Show 5, so what it multiplies is drawn as before there.
func (p *paint) sk() float64 { return p.sf(100) / 100 }

func (p *paint) scaled() bool { return p.sDen != 0 && p.sNum != p.sDen }

// faces is the text sizes the settings parts draw with: the device's own, or the Show's.
func (r *paint) faces() sheetFaces {
	if r.fc != nil {
		return *r.fc
	}
	return facesFor(r.faceKey())
}

func (r *paint) text(face font.Face, s string, x, baseline int, c color.Color) {
	if face == nil {
		return
	}
	if r.over.record {
		r.over.noteText(face, s, x, baseline, face.Metrics().Height.Ceil() > r.atTextSize(r.s(scrimTallest)))
		return
	}
	if r.over.photo != nil {
		r.over.halo(r.dst, face, s, x, baseline)
		if _, chosen := c.(chosenColor); !chosen && face.Metrics().Height.Ceil() <= r.atTextSize(r.s(scrimTallest)) {
			c = overPhotoColor(c)
		}
	}
	if r.oneTint {
		fonts.DrawStringTinted(r.dst, image.NewUniform(c), face, fixed.P(x, baseline), s)
		return
	}
	fonts.DrawString(r.dst, image.NewUniform(c), face, fixed.P(x, baseline), s)
}

func (r *paint) width(face font.Face, s string) int {
	if face == nil {
		return 0
	}
	return fonts.MeasureString(face, s).Ceil()
}

// wrap breaks text into lines no wider than maxW, on spaces, and inside a Japanese run, which has
// none (wrapBy); a single Latin word wider than the line is left to overflow rather than split.
func (r *paint) wrap(face font.Face, s string, maxW int) []string {
	return wrapBy(func(t string) int { return r.width(face, t) }, s, maxW)
}

// shift lightens (positive) or darkens (negative) a color by d per channel.
func shift(c color.RGBA, d int) color.RGBA {
	f := func(v uint8) uint8 {
		n := int(v) + d
		if n < 0 {
			n = 0
		}
		if n > 255 {
			n = 255
		}
		return uint8(n)
	}
	return color.RGBA{f(c.R), f(c.G), f(c.B), c.A}
}

// dark reports whether the palette is a dark one, which decides which way surfaces are lit.
func dark() bool {
	return int(walnut.R)+int(walnut.G)+int(walnut.B) < 384
}

// The settings screen regrouped by category: a rail of categories on the left with the chosen one
// raised out of it, and that category's settings on a card floating over the ground. Every shape is
// an anti-aliased rounded rectangle, circle or stroke with soft shadows, drawn from the theme's five
// colors, so it follows whichever theme is chosen.

type category int

const (
	catDisplay category = iota
	catSound
	catAlarms
	catConnections
	catSecurity
	catGeneral
	categories
)

// categoryNames are the rail's short names; categoryTitles head the card.
var categoryNames = [categories]string{"Display", "Sound", "Alarms", "Connections", "Privacy", "General"}

var categoryTitles = [categories]string{"Display", "Sound & Voice", "Alarms & Timers", "Connections", "Privacy & Security", "General"}

var categoryBlurbs = [categories]string{
	"Brightness, night, theme, home screen and weather",
	"Volume, voice, quiet hours and music",
	"Alarms on this device and how they ring",
	"Wi-Fi, Bluetooth and the Bluetooth proxy",
	"Remote access and how this device is reached",
	"Name, weather, updates and restart",
}

// controlKind is what sits at the right of a settings row.
type controlKind int

const (
	ctlValue    controlKind = iota // a value to read, nothing to press
	ctlToggle                      // a switch
	ctlStepper                     // − value +
	ctlChoice                      // a value that opens a list
	ctlButton                      // an action
	ctlDanger                      // an action to think twice about
	ctlDays                        // the seven days of the week, each on or off
	ctlSwatches                    // a strip of colors for one role of the theme
	ctlHeading                     // a group's name over the rows under it: shorter, nothing to press
)

type settingRow struct {
	id         string // what a tap on it means to the display; empty for rows only to read
	label, sub string
	bold       bool
	kind       controlKind
	value      string // beside the control, or alone for ctlValue
	on         bool   // a switch's state
	button     string // an action's label
	days       uint8  // ctlDays: bit 0 Sunday to bit 6 Saturday
	role       int    // ctlSwatches: which role of the theme
	rowTap     bool   // a tap on the row beside its control means something of its own (partRow)
	locked     bool   // behind the settings lock while it is on: a padlock after its name
	mark       *rowMark
}

// rowMark is a mark a row carries before its words: an add-on's under the drawer's Add-ons tab, the icon
// its catalog entry gives it or its initials (addonMark), as its page's name bar has.
type rowMark struct {
	name, icon string
}

// part is which piece of a row a tap landed on.
type part int

const (
	partMain  part = iota // the switch, the choice, the button, or the row around a switch or choice
	partMinus             // a stepper's −
	partPlus              // a stepper's +
	partExtra             // the second button a choice can carry (Updates' Check now)
	partRow               // the row itself, away from its control, on a row with rowTap
	partDay               // a day of ctlDays, or a color of ctlSwatches; the zone's opt is which
)

type zoneKind int

const (
	zoneRow     zoneKind = iota // a row's control
	zoneCat                     // a category on the rail
	zoneDone                    // Done
	zoneAction                  // the card header's button
	zoneOption                  // a choice in an open list
	zoneDismiss                 // anywhere else while a list is open
	zoneTab                     // one side of a segmented switch; opt is which
)

// zone is a place on the screen a tap means something, recorded as it is drawn so taps always
// match what is showing.
type zone struct {
	r    image.Rectangle
	kind zoneKind
	cat  category
	id   string
	part part
	opt  int

	label string // a row's name, for the PIN pad when the row is behind the settings lock
	value string // a row's value as drawn, for a held stepper to see whether its step changed it; an
	// option's words as drawn, for a list that can change under the finger (the skins)
}

// pickerView is a list of choices open over the card: one is picked, or a tap elsewhere puts it away.
type pickerView struct {
	title    string
	opts     []string
	cur      int             // the choice in force, or -1
	swatches [][2]color.RGBA // optional: a ground and accent dot beside each choice (themes)
}

// zoneAt is what a tap at (x, y) landed on in the frame last drawn: the topmost zone holding it, or
// failing that the nearest within a finger's slop of it.
func (r *paint) zoneAt(x, y int) (zone, bool) {
	r.zmu.Lock()
	defer r.zmu.Unlock()
	return zoneIn(r.zones, image.Pt(x, y), r.s(zoneSlop))
}

// zoneSlop is a finger's reach around a zone, in the Show 5's pixels: the same in millimeters on every
// panel.
const zoneSlop = 12

// zoneIn is zoneAt among zones, in the order they were drawn.
func zoneIn(zones []zone, p image.Point, slop int) (zone, bool) {
	for i := len(zones) - 1; i >= 0; i-- {
		if p.In(zones[i].r) {
			if zones[i].kind == zoneDismiss {
				break // under an open list: only its choices, then the slop pass
			}
			return zones[i], true
		}
	}
	for i := len(zones) - 1; i >= 0; i-- {
		z := zones[i]
		if z.kind != zoneDismiss && p.In(z.r.Inset(-slop)) {
			return z, true
		}
		if z.kind == zoneDismiss && p.In(z.r) {
			return z, true
		}
	}
	return zone{}, false
}

func (r *paint) addZone(z zone) { r.pending = append(r.pending, z) }

// These are the settings screen's fixed sizes in the Show 5's pixels, which is the panel this
// layout was drawn on. Read them through the methods below, which scale them to the screen in
// hand; nothing should use a Base value directly.
const (
	railWBase   = 244
	navTopBase  = 20
	navHBase    = 54
	navGapBase  = 8
	cardInBase  = 14 // the card's margin from the screen's edges
	cardRadBase = 22
	headerHBase = 82
	rowHBase    = 60
	headHBase   = 44 // a ctlHeading row
	rowInBase   = 30 // text inset inside the card
)

// sheetFaces are the settings screen's own sizes of the font the rest of the screen uses.
type sheetFaces struct {
	header, label, labelBold, sub, value, nav, navBold, button font.Face

	// labelSm, labelBoldSm and valueSm are a step smaller, for a row that would otherwise be wrapped
	// or cut (row_wrap.go); nil where a screen has none.
	labelSm, labelBoldSm, valueSm font.Face
}

// sheetFacesAt builds them in the font k names through a scale: 1:1 for the panel these sizes were
// chosen on (facesFor keeps those), or a renderer's own for another. Not cached: a renderer builds its
// own once per font.
func sheetFacesAt(k fontKey, s func(int) int) sheetFaces {
	f := func(bold bool, size int) font.Face { return k.face(bold, float64(s(size))) }
	return sheetFaces{
		header: f(true, 36), label: f(false, 29), labelBold: f(true, 29), sub: f(false, 21),
		value: f(false, 25), nav: f(false, 24), navBold: f(true, 24), button: f(true, 23),
	}
}

// headerAction is a button in the card's header, drawn from the right in order.
type headerAction struct {
	id    string
	label string
	style buttonStyle
}

// cardView is what the card shows: its heading, rows (scrolled up by scroll pixels when they do not
// all fit), header buttons, and a note for a card with no rows.
type cardView struct {
	title, blurb string
	rows         []settingRow
	actions      []headerAction
	note         string
	scroll       int
}

// scrollLimits are how far the card and an open list could scroll in the frame last drawn, so a
// swipe can be held to what there is.
func (r *paint) scrollLimits() (card, pick int) {
	r.zmu.Lock()
	defer r.zmu.Unlock()
	return r.cardMax, r.pickMax
}

// rowList draws rows down list, inside card, scrolled up by scroll pixels, and returns how far they
// can scroll. Rows are drawn whole, then what lies above and below the list inside the card's width
// is put back from under (the frame as it was before the rows), which clips them without clipping
// every primitive; bg is the card's color at the list's edges, for the fades.
func (r *paint) rowList(card, list image.Rectangle, rows []settingRow, scroll int, bg color.RGBA, under []uint8) int {
	maxScroll := max(r.rowsHeight(card, rows)-list.Dy(), 0)
	scroll = min(max(scroll, 0), maxScroll)
	mark := len(r.pending)
	top := list.Min.Y - scroll
	for i, row := range rows {
		h := r.rowHeight(card, row)
		if top+h > list.Min.Y && top < list.Max.Y {
			r.settingRow(card, top, row)
			// A rule between rows, but none to set a heading off from the rows it names.
			if i < len(rows)-1 && row.kind != ctlHeading && rows[i+1].kind != ctlHeading {
				r.rule(card.Min.X+r.rowIn(), card.Max.X-r.rowIn(), top+h, 0.6)
			}
		}
		top += h
	}
	if maxScroll > 0 {
		r.restore(under, image.Rect(card.Min.X, 0, card.Max.X, list.Min.Y-1))
		r.restore(under, image.Rect(card.Min.X, list.Max.Y, card.Max.X, r.h))
		// A row half off the end of the list keeps only the part inside it; one clipped away
		// entirely is dropped, since a zone with no area is a tap target nobody can hit.
		kept := r.pending[:mark]
		for _, z := range r.pending[mark:] {
			if z.r = z.r.Intersect(list); !z.r.Empty() {
				kept = append(kept, z)
			}
		}
		r.pending = kept
		r.scrollHints(list, scroll, maxScroll, bg)
	}
	return maxScroll
}

// restore puts the pixels of under, a frame the size of the screen, back over b.
func (r *paint) restore(under []uint8, b image.Rectangle) {
	b = b.Intersect(r.dst.Rect)
	if len(under) != len(r.dst.Pix) || b.Empty() {
		return
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		i := r.dst.PixOffset(b.Min.X, y)
		copy(r.dst.Pix[i:i+4*b.Dx()], under[i:i+4*b.Dx()])
	}
}

// scrollHints fades a scrolled list into its edges where there is more, and draws a thin bar where
// the view sits in the whole.
func (r *paint) scrollHints(list image.Rectangle, scroll, maxScroll int, bg color.RGBA) {
	fade := r.s(26)
	for i := range fade {
		a := 1 - float64(i)/float64(fade)
		for x := list.Min.X + r.s(8); x < list.Max.X-r.s(8); x++ {
			if scroll > 0 {
				r.blendAt(x, list.Min.Y+i, bg, a*0.9)
			}
			if scroll < maxScroll {
				r.blendAt(x, list.Max.Y-1-i, bg, a*0.9)
			}
		}
	}
	total := float64(list.Dy() + maxScroll)
	// On the round face the thumb is an arc just inside the circle, for a view that reaches its right
	// side; one further in (an add-on's column beside a list) has a straight thumb at its own edge.
	if r.round && list.Max.X > r.w*3/4 {
		// An arc just inside the circle's right edge, a quarter of it long: the thumb is where the view
		// sits in the whole, over a faint track.
		cx, cy := float64(r.w)/2, float64(r.h)/2
		rad := float64(r.w)/2 - 12
		const a0, span = -math.Pi / 4, math.Pi / 2
		thumb := max(span*float64(list.Dy())/total, 0.18)
		at := a0 + (span-thumb)*float64(scroll)/float64(maxScroll)
		r.aaRing(cx, cy, rad, 3, a0, a0+span, lerp(walnut, dim, 0.25))
		r.aaRing(cx, cy, rad, 3, at, at+thumb, lerp(dim, cream, 0.3))
		return
	}
	k := r.sk()
	h := max(float64(list.Dy())*float64(list.Dy())/total, r.sf(30))
	y0 := float64(list.Min.Y+r.s(4)) + (float64(list.Dy()-r.s(8))-h)*float64(scroll)/float64(maxScroll)
	x := float64(list.Max.X - r.s(10))
	r.aaLine(x, y0+k*2, x, y0+h-k*2, k*4, lerp(dim, cream, 0.2))
}

// pickRows is how many choices a long list shows at once, and pickScrollOver how many choices make
// a list long: up to that many sit in columns, all in view.
const (
	pickRows       = 6
	pickScrollOver = 18
)

// picker draws a list of choices over the dimmed screen, on a card of its own, and returns how far it
// can scroll. Up to pickScrollOver choices run in columns, every one a tap away; a longer list is one
// wide column that scrolls with a swipe, with room for long names.
func (r *paint) picker(p pickerView, scroll int) int {
	fc := r.faces()
	r.addZone(zone{r: r.dst.Rect, kind: zoneDismiss})
	r.dimAll(0.5)

	optH, pad, titleH, gap := r.s(54), r.s(18), r.s(62), r.s(8)
	k := r.sk()
	n := len(p.opts)
	cols, scrolls := 1, n > pickScrollOver
	switch {
	case scrolls:
	case n > 12:
		cols = 3
	case n > 6:
		cols = 2
	}
	per := (n + cols - 1) / cols
	optW := r.s(300)
	switch {
	case scrolls:
		optW = r.s(640)
	case cols == 3:
		optW = r.s(220)
	case cols == 2:
		optW = r.s(250)
	}
	if !scrolls {
		for _, o := range p.opts {
			optW = max(optW, min(r.width(fc.value, o)+r.s(90), (r.w-r.s(80))/cols-gap))
		}
	}
	if tw := r.width(fc.header, p.title) + r.s(12); cols*optW+(cols-1)*gap < tw {
		optW = (tw - (cols-1)*gap + cols - 1) / cols // the title sets the width: the choices share it
	}
	shown := per
	if scrolls {
		shown = pickRows
	}
	w := cols*optW + (cols-1)*gap + 2*pad
	h := titleH + shown*optH + pad
	card := image.Rect((r.w-w)/2, (r.h-h)/2, (r.w+w)/2, (r.h+h)/2)
	list := image.Rect(card.Min.X+r.s(4), card.Min.Y+titleH, card.Max.X+r.s(2), card.Min.Y+titleH+shown*optH)
	maxScroll := 0
	if scrolls {
		maxScroll = per*optH - list.Dy()
		scroll = min(max(scroll, 0), maxScroll)
	} else {
		scroll = 0
	}

	crad := r.cardRadius(card, r.cardRad())
	r.roundShadow(card, crad, r.sf(26), r.s(10), shadowAlpha()*1.2)
	r.cardTwo(card, r.cardRad(), surface(4), surface(3))
	r.roundHighlight(card, crad)
	// The card before its choices go on, to clip a scrolled list back to its window after.
	var under []uint8
	if scrolls {
		under = slices.Clone(r.dst.Pix)
	}

	for i, o := range p.opts {
		col, row := i/per, i%per
		x0 := card.Min.X + pad + col*(optW+gap)
		y0 := card.Min.Y + titleH + row*optH - scroll
		if y0+optH <= list.Min.Y || y0 >= list.Max.Y {
			continue
		}
		b := image.Rect(x0, y0+r.s(3), x0+optW, y0+optH-r.s(3))
		fg := cream
		if i == p.cur {
			r.roundFill(b, r.sf(14), shift(amber, 12), shift(amber, -12))
			r.roundHighlight(b, r.sf(14))
			fg = onAccent()
			cx, cy := float64(b.Max.X-r.s(26)), float64(b.Min.Y+b.Dy()/2)
			r.aaLine(cx-k*8, cy, cx-k*3, cy+k*6, k*2.8, fg)
			r.aaLine(cx-k*3, cy+k*6, cx+k*8, cy-k*6, k*2.8, fg)
		} else {
			r.roundFill(b, r.sf(14), surface(6), surface(5))
		}
		tx := b.Min.X + r.s(18)
		if i < len(p.swatches) {
			sw := p.swatches[i]
			cx, cy := float64(b.Min.X+r.s(30)), float64(b.Min.Y+b.Dy()/2)
			r.aaDisc(cx, cy, k*13, sw[0])
			r.aaRing(cx, cy, k*13, k*1.4, 0, 2*math.Pi, lerp(sw[0], color.RGBA{255, 255, 255, 255}, 0.3))
			r.aaDisc(cx, cy, k*6.5, sw[1])
			tx = b.Min.X + r.s(54)
		}
		r.text(fc.value, r.fit(fc.value, o, b.Max.X-r.s(44)-tx), tx, b.Min.Y+b.Dy()/2+r.s(9), fg)
		zr := image.Rect(x0-gap/2, y0, x0+optW+gap/2, y0+optH)
		if scrolls {
			zr = zr.Intersect(list)
		}
		r.addZone(zone{r: zr, kind: zoneOption, opt: i, label: p.title, value: o})
	}
	if scrolls {
		r.restore(under, image.Rect(card.Min.X, card.Min.Y-optH, card.Max.X, list.Min.Y))
		r.restore(under, image.Rect(card.Min.X, list.Max.Y, card.Max.X, card.Max.Y+optH))
		r.scrollHints(list, scroll, maxScroll, surface(3))
	}
	r.text(fc.header, p.title, card.Min.X+pad+r.s(6), card.Min.Y+r.s(44), cream)
	return maxScroll
}

// fit shortens text to room pixels, with an ellipsis where it was cut.
func (r *paint) fit(face font.Face, text string, room int) string {
	if text == "" || r.width(face, text) <= room {
		return text
	}
	return clipRunes(text, 1, func(line string) bool { return r.width(face, line) <= room })
}

// dimAll darkens the whole frame, for something drawn over it.
func (r *paint) dimAll(by float64) {
	k := uint32((1 - by) * 256)
	p := r.dst.Pix
	for i := 0; i+3 < len(p); i += 4 {
		p[i] = uint8(uint32(p[i]) * k >> 8)
		p[i+1] = uint8(uint32(p[i+1]) * k >> 8)
		p[i+2] = uint8(uint32(p[i+2]) * k >> 8)
	}
}

func (r *paint) settingRow(card image.Rectangle, top int, row settingRow) {
	fc := r.faces()
	if row.kind == ctlHeading {
		r.text(fc.button, r.fit(fc.button, row.label, card.Dx()-2*r.rowIn()), card.Min.X+r.rowIn(), top+r.s(headHBase)-r.s(12), amber)
		return
	}
	face := fc.label
	if row.bold {
		face = fc.labelBold
	}
	rh := r.rowHeight(card, row)
	right, cy := card.Max.X-r.s(26), top+rh/2
	var labelEnd int
	var plan rowPlan
	var labels, subs []string
	planned := r.planned()
	fullLabel := row.label
	if planned {
		plan = r.planRow(card, row)
		face = plan.labelFace
		row.label, row.sub = plan.label[0], ""
		if len(plan.sub) > 0 {
			row.sub = plan.sub[0]
		}
		if plan.stacked {
			cy = top + plan.controlY
		}
	} else {
		labels, subs = r.wordLines(card, row)
		row.label, row.sub, labelEnd = r.rowWords(card, row, face)
	}
	var base int
	var lastLabel string
	if planned && plan.baseL != nil {
		// More than one line of words: laid out from the top of a row grown to hold them.
		for i, l := range plan.label {
			r.text(face, l, card.Min.X+r.rowIn(), top+plan.baseL[i], cream)
		}
		for i, l := range plan.sub {
			r.text(fc.sub, l, card.Min.X+r.rowIn(), top+plan.baseS[i], dim)
		}
		base, lastLabel = top+plan.baseL[len(plan.baseL)-1], plan.label[len(plan.label)-1]
	} else {
		var lines []rowLine
		lines, base, lastLabel = r.rowLines(top, rh, row, face, labels, subs)
		for _, l := range lines {
			r.text(l.face, l.text, card.Min.X+r.wordsIn(row), l.y, l.col)
		}
	}
	if row.mark != nil && !planned {
		rad := r.s(20)
		r.addonMark(row.mark.name, row.mark.icon, card.Min.X+r.rowIn()+rad, top+rh/2, rad, themePalette(), sceneFace(r.faceKey(), r.sceneMetrics().text[0], true))
	}
	if row.locked {
		x := card.Min.X + r.wordsIn(row) + r.width(face, lastLabel) + r.s(lockGap)
		r.padlock(x+r.s(lockW)/2, base-r.s(9), dim)
		labelEnd = max(labelEnd, x+r.s(lockW))
	}
	row.label = fullLabel // zones name the row by its whole label, not the part that was drawn

	whole := image.Rect(card.Min.X+r.s(8), top, card.Max.X-r.s(8), top+rh)
	// A value never runs into the label: it keeps its start and loses its end to an ellipsis. A planned
	// row's value was cut to its share when the row was planned.
	fit := func(text string, rightEdge int) string { return r.fit(fc.value, text, rightEdge-labelEnd-r.s(rowGap)) }
	if planned {
		fit = func(string, int) string { return plan.value }
	}
	add := func(r0 image.Rectangle, p part) {
		if row.id != "" {
			r.addZone(zone{r: r0, kind: zoneRow, id: row.id, part: p, label: row.label, value: row.value})
		}
	}
	switch row.kind {
	case ctlValue:
		v := fit(row.value, right)
		r.text(fc.value, v, right-r.width(fc.value, v), cy+r.s(9), dim)
	case ctlToggle:
		x := r.toggle(right, cy, row.on)
		if v := fit(row.value, x-r.s(16)); v != "" {
			r.text(fc.value, v, x-r.s(16)-r.width(fc.value, v), cy+r.s(9), dim)
		}
		if row.rowTap {
			add(whole, partRow)
			ctrlTop := top
			if planned && plan.stacked {
				ctrlTop = cy - r.s(24)
			}
			add(image.Rect(x-r.s(14), ctrlTop, card.Max.X-r.s(8), top+rh), partMain)
			break
		}
		add(whole, partMain) // the whole row flips the switch: a small target otherwise
	case ctlSwatches:
		r.swatchStrip(row, right, cy, top)
	case ctlDays:
		chipW, chipGap := r.dayChip()
		x0 := right - 7*chipW - 6*chipGap
		ctrlTop := top
		if planned && plan.stacked {
			ctrlTop = cy - r.s(25)
		}
		for i, name := range weekdayInitials() {
			b := image.Rect(x0+i*(chipW+chipGap), cy-r.s(21), x0+i*(chipW+chipGap)+chipW, cy+r.s(21))
			ink, rad := cream, r.sf(21)
			if row.days&(1<<i) != 0 {
				r.roundFill(b, rad, shift(amber, 12), shift(amber, -12))
				r.roundHighlight(b, rad)
				ink = onAccent()
			} else {
				r.roundFill(b, rad, surface(5), surface(4))
				r.roundStroke(b, rad, r.sk(), ember)
			}
			r.text(fc.button, name, b.Min.X+(chipW-r.width(fc.button, name))/2, cy+r.s(8), ink)
			if row.id != "" {
				r.addZone(zone{r: image.Rect(b.Min.X-chipGap/2, ctrlTop, b.Max.X+chipGap/2, top+rh), kind: zoneRow, id: row.id, part: partDay, opt: i, label: row.label})
			}
		}
	case ctlStepper:
		minus, plus := r.stepper(right, cy, row.value)
		add(minus.Inset(-r.s(6)), partMinus)
		add(plus.Inset(-r.s(6)), partPlus)
	case ctlChoice:
		if r.stacked(card, row) {
			half := r.s(stackStep) / 2
			bx := r.pillButton(right, cy-half, row.button, btnSecondary)
			r.choice(right, cy+half, fit(row.value, right-r.s(58)))
			add(whole, partMain)
			add(image.Rect(bx-r.s(6), top, card.Max.X-r.s(8), cy), partExtra)
			break
		}
		extra := 0
		if row.button != "" {
			extra = r.width(fc.button, row.button) + r.s(44+12)
		}
		x := r.choice(right, cy, fit(row.value, right-r.s(58)-extra))
		if row.button != "" {
			bx := r.pillButton(x-r.s(12), cy, row.button, btnSecondary)
			add(whole, partMain)
			btop := top
			if planned && plan.stacked {
				btop = cy - r.s(24) // the words run over this column on a stacked row: a tap on them opens the choice
			}
			add(image.Rect(bx-r.s(6), btop, x-r.s(6), top+rh), partExtra)
			break
		}
		add(whole, partMain)
	case ctlButton, ctlDanger:
		style := btnSecondary
		if row.kind == ctlDanger {
			style = btnDanger
		}
		x := r.pillButton(right, cy, row.button, style)
		if v := fit(row.value, x-r.s(16)); v != "" {
			r.text(fc.value, v, x-r.s(16)-r.width(fc.value, v), cy+r.s(9), dim)
		}
		if row.rowTap {
			add(whole, partMain) // the whole row does what its button does
		}
		ctrlTop := top + r.s(4)
		if planned && plan.stacked {
			ctrlTop = cy - r.s(24)
		}
		add(image.Rect(x-r.s(8), ctrlTop, card.Max.X-r.s(12), top+rh-r.s(4)), partMain)
	}
}

// rowLine is one line of a row's words as drawn: its face, its text, its baseline and its color.
type rowLine struct {
	face font.Face
	text string
	y    int
	col  color.RGBA
}

// rowLines lays out a row's name and the line under it in a row top..top+rh tall: labels and subs are
// their lines when they take more than one (wordLines), else row.label and row.sub are drawn on one
// each. It returns the lines, the last name line's baseline and its text, for the padlock after it.
func (r *paint) rowLines(top, rh int, row settingRow, face font.Face, labels, subs []string) (lines []rowLine, base int, lastLabel string) {
	fc := r.faces()
	// The lines' baselines, in the Show 5's pixels at 100%, move apart or together around a middle as
	// the text size grows or shrinks them, so two lines neither run into each other nor out of the row.
	// A row grown for large text, or for words on more than one line, keeps them in its middle.
	mid := top + (rh-r.s(rowHBase))/2
	line := func(at, middle int) int { return mid + r.s(middle) + r.atTextSize(r.s(at)-r.s(middle)) }
	switch {
	case len(labels) > 1 || len(subs) > 1:
		// Words on more than one line, with or without a line under the name: the row grew for them.
		if labels == nil {
			labels = []string{row.label}
		}
		if subs == nil && row.sub != "" {
			subs = []string{row.sub}
		}
		lhL, lhS := face.Metrics().Height.Ceil(), fc.sub.Metrics().Height.Ceil()
		up := r.extraLines(row, labels, subs) / 2
		base = line(30, 40) - up
		if len(subs) == 0 {
			base = line(40, 30) - up
		}
		for i, l := range labels {
			lines = append(lines, rowLine{face, l, base + i*lhL, cream})
		}
		for i, l := range subs {
			lines = append(lines, rowLine{fc.sub, l, line(53, 40) - up + (len(labels)-1)*lhL + i*lhS, dim})
		}
		return lines, base + (len(labels)-1)*lhL, labels[len(labels)-1]
	case row.sub == "":
		base = line(40, 30)
		return []rowLine{{face, row.label, base, cream}}, base, row.label
	}
	base = line(30, 40)
	return []rowLine{{face, row.label, base, cream}, {fc.sub, row.sub, line(53, 40), dim}}, base, row.label
}

// rowGap is the space a row keeps between its words and its value or control.
const rowGap = 24

// lockW is the padlock after a locked row's name, and lockGap the space before it.
const (
	lockW   = 14
	lockGap = 10
)

// padlock is the small padlock after the name of a row behind the settings lock, centered on (cx, cy).
func (r *paint) padlock(cx, cy int, col color.RGBA) {
	k := float64(r.s(100)) / 100
	x, y, w := float64(cx), float64(cy), 1.8*k
	r.roundStrokeF(x-6*k, y-1*k, x+6*k, y+7*k, 2*k, w, col)
	r.aaRing(x, y-4*k, 3.6*k, w, math.Pi, 2*math.Pi, col)
	r.aaLine(x-3.6*k, y-4*k, x-3.6*k, y-1*k, w, col)
	r.aaLine(x+3.6*k, y-4*k, x+3.6*k, y-1*k, w, col)
}

// rowWords is a row's label and the line under it as drawn, and where the longer of them ends. They
// keep clear of the control: on a narrow card they give up their ends to an ellipsis rather than run
// under it. The room left to them is the room the value is fitted beside, so a row whose line is cut
// still shows its value whole.
func (r *paint) rowWords(card image.Rectangle, row settingRow, face font.Face) (label, sub string, end int) {
	fc := r.faces()
	right := card.Max.X - r.s(26)
	room := right - r.controlWidth(card, row) - r.s(rowGap) - (card.Min.X + r.wordsIn(row))
	if row.locked {
		room -= r.s(lockGap + lockW) // the label gives way to its padlock, which follows it
	}
	// A provider's voice name can be arbitrarily long. Keep the setting's name
	// readable and let the existing value fitting shorten the voice instead.
	if row.id == "ttsvoice" {
		available := right - (card.Min.X + r.wordsIn(row)) - r.s(rowGap)
		if row.locked {
			available -= r.s(lockGap + lockW)
		}
		room = max(room, min(r.width(face, row.label), available/2))
	}
	label, sub = r.fit(face, row.label, room), r.fit(fc.sub, row.sub, room)
	return label, sub, card.Min.X + r.wordsIn(row) + max(r.width(face, label), r.width(fc.sub, sub))
}

// dayChip is the width of a ctlDays row's day and the gap between them: smaller on a round panel,
// whose rows are narrower.
func (r *paint) dayChip() (w, gap int) {
	if r.round {
		return r.s(38), r.s(6)
	}
	return r.s(50), r.s(8)
}

// controlWidth is how much of a row its control takes, from the right, before any value beside it.
func (r *paint) controlWidth(card image.Rectangle, row settingRow) int {
	fc := r.faces()
	switch row.kind {
	case ctlToggle:
		return r.s(66)
	case ctlStepper:
		return r.s(44) + max(r.width(fc.value, row.value), r.s(80)) + r.s(24+44)
	case ctlChoice:
		w := r.width(fc.value, row.value) + r.s(58)
		if r.stacked(card, row) {
			return max(w, r.width(fc.button, row.button)+r.s(44))
		}
		if row.button != "" {
			w += r.width(fc.button, row.button) + r.s(44+12)
		}
		return w
	case ctlButton, ctlDanger:
		return r.width(fc.button, row.button) + r.s(44)
	case ctlDays:
		w, gap := r.dayChip()
		return 7*w + 6*gap
	}
	return 0
}

// toggle draws a switch ending at right, centered on cy, and returns its left edge.
func (r *paint) toggle(right, cy int, on bool) int {
	half, rad := r.s(17), r.sf(17)
	track := image.Rect(right-r.s(66), cy-half, right, cy+half)
	if on {
		r.roundFill(track, rad, shift(amber, 10), shift(amber, -14))
	} else {
		r.roundFill(track, rad, surface(6), surface(5))
		r.roundStroke(track, rad, r.sk(), ember)
	}
	kx := float64(track.Min.X + half)
	if on {
		kx = float64(track.Max.X - half)
	}
	kh := r.s(13)
	knob := image.Rect(int(kx)-kh, cy-kh, int(kx)+kh, cy+kh)
	r.roundShadow(knob, r.sf(13), r.sf(5), r.s(2), 0.45)
	r.roundFill(knob, r.sf(13), shift(cream, 12), shift(cream, -6))
	return track.Min.X
}

// stepper draws − value + ending at right, and returns where its two buttons are.
func (r *paint) stepper(right, cy int, value string) (minusAt, plusAt image.Rectangle) {
	fc := r.faces()
	bw, half, gap := r.s(44), r.s(20), r.s(24)
	plus := image.Rect(right-bw, cy-half, right, cy+half)
	vw := max(r.width(fc.value, value), r.s(80))
	minus := image.Rect(plus.Min.X-vw-gap-bw, cy-half, plus.Min.X-vw-gap, cy+half)
	for _, b := range []image.Rectangle{minus, plus} {
		r.roundShadow(b, r.sf(12), r.sf(6), r.s(2), shadowAlpha()*0.7)
		r.roundFill(b, r.sf(12), surface(7), surface(5))
		r.roundHighlight(b, r.sf(12))
	}
	k := r.sk()
	mx, px := float64(minus.Min.X+r.s(22)), float64(plus.Min.X+r.s(22))
	r.aaLine(mx-k*8, float64(cy), mx+k*8, float64(cy), k*2.6, cream)
	r.aaLine(px-k*8, float64(cy), px+k*8, float64(cy), k*2.6, cream)
	r.aaLine(px, float64(cy)-k*8, px, float64(cy)+k*8, k*2.6, cream)
	r.text(fc.value, value, minus.Max.X+r.s(12)+(vw-r.width(fc.value, value))/2, cy+r.s(9), cream)
	return minus, plus
}

// choice draws a value in a pill with a chevron, the way to a list of options; returns its left edge.
func (r *paint) choice(right, cy int, value string) int {
	fc := r.faces()
	w := r.width(fc.value, value) + r.s(58)
	pill := image.Rect(right-w, cy-r.s(20), right, cy+r.s(20))
	k := r.sk()
	r.roundFill(pill, r.sf(20), surface(5), surface(4))
	r.roundStroke(pill, r.sf(20), k, ember)
	r.text(fc.value, value, pill.Min.X+r.s(20), cy+r.s(9), cream)
	x, y := float64(pill.Max.X-r.s(22)), float64(cy)
	r.aaLine(x-k*4, y-k*7, x+k*3, y, k*2.4, dim)
	r.aaLine(x+k*3, y, x-k*4, y+k*7, k*2.4, dim)
	return pill.Min.X
}

type buttonStyle int

const (
	btnPrimary   buttonStyle = iota // the page's main action, filled in the accent
	btnSecondary                    // a row's action, quiet
	btnDanger                       // an action to think twice about
)

// danger is the color of an action to think twice about, whatever the theme.
var danger = color.RGBA{0xe5, 0x48, 0x4d, 0xff}

// roundButton fills a rounded button in one color, lit and shadowed the way every raised thing on
// these screens is. Separate from buttonFace because a few answers carry a color of their own that
// means something — the phone's red and green — rather than taking the theme's accent.
func (r *paint) roundButton(b image.Rectangle, rad float64, fill color.RGBA) {
	r.roundShadow(b, rad, r.sf(8), r.s(3), shadowAlpha()*0.8)
	r.roundFill(b, rad, shift(fill, 14), shift(fill, -14))
	r.roundHighlight(b, rad)
}

// buttonFace draws a button's shape and returns the color its label should be drawn in.
//
// Size and radius are the caller's, because a button is the same thing whether it is the pill on a
// settings row or one of the two large answers on the setup page. Drawing them from one place is
// what keeps them looking like the same control: the Show's answers used to be square beveled
// boxes and looked like they belonged to another program.
func (r *paint) buttonFace(b image.Rectangle, rad float64, style buttonStyle) color.RGBA {
	switch style {
	case btnPrimary:
		r.roundButton(b, rad, r.pressFill(b, amber, onAccent()))
		return onAccent()
	case btnSecondary:
		r.roundShadow(b, rad, r.sf(6), r.s(2), shadowAlpha()*0.5)
		r.roundFill(b, rad, r.pressFill(b, surface(6), cream), r.pressFill(b, surface(4), cream))
		r.roundStroke(b, rad, r.sk(), ember)
		r.roundHighlight(b, rad)
	case btnDanger:
		r.roundFill(b, rad, r.pressFill(b, surface(4), danger), r.pressFill(b, surface(3), danger))
		r.roundStroke(b, rad, r.sk()*1.6, danger)
		return danger
	}
	return cream
}

// pillButton draws an action ending at right and returns its left edge.
func (r *paint) pillButton(right, cy int, label string, style buttonStyle) int {
	fc := r.faces()
	w := r.width(fc.button, label) + r.s(44)
	half := r.s(20)
	b := image.Rect(right-w, cy-half, right, cy+half)
	fg := r.buttonFace(b, float64(half), style)
	r.text(fc.button, label, b.Min.X+r.s(22), cy+r.s(8), fg)
	return b.Min.X
}

// labelButton draws the program's button in b, a pill as tall as the box, with label centered in it.
// For a box a page has measured for itself; pillButton measures its own.
func (r *paint) labelButton(b image.Rectangle, label string, style buttonStyle) {
	r.buttonLabel(b, label, r.buttonFace(b, float64(b.Dy())/2, style))
}

// buttonLabel writes label centered in b in the sheet's button face, on pillButton's baseline.
func (r *paint) buttonLabel(b image.Rectangle, label string, col color.RGBA) {
	face := r.faces().button
	r.text(face, label, b.Min.X+(b.Dx()-r.width(face, label))/2, b.Min.Y+b.Dy()/2+r.s(8), col)
}

// icon is a category's line drawing, about 26 Show 5 pixels across (k scales it to the panel),
// centered on (cx, cy).
func (r *paint) icon(c category, cx, cy int, col color.RGBA) {
	x, y, k := float64(cx), float64(cy), r.sk()
	w := k * 2.6
	switch c {
	case catDisplay: // the sun of brightness
		r.aaRing(x, y, k*5.5, w, 0, 2*math.Pi, col)
		for i := range 8 {
			a := float64(i) * math.Pi / 4
			r.aaLine(x+k*9*math.Cos(a), y+k*9*math.Sin(a), x+k*12.5*math.Cos(a), y+k*12.5*math.Sin(a), w, col)
		}
	case catSound: // a microphone
		r.roundStrokeF(x-k*5, y-k*12, x+k*5, y+k*4, k*5, w, col)
		r.aaRing(x, y-k*2, k*9, w, 0.12*math.Pi, 0.88*math.Pi, col)
		r.aaLine(x, y+k*7, x, y+k*12, w, col)
		r.aaLine(x-k*5, y+k*12.5, x+k*5, y+k*12.5, w, col)
	case catAlarms: // a clock
		r.aaRing(x, y, k*11.5, w, 0, 2*math.Pi, col)
		r.aaLine(x, y, x, y-k*6.5, w, col)
		r.aaLine(x, y, x+k*5, y+k*2, w, col)
	case catConnections: // Wi-Fi
		for _, rad := range []float64{5, 10.5, 16} {
			r.aaRing(x, y+k*9, k*rad, w, -0.75*math.Pi, -0.25*math.Pi, col)
		}
		r.aaDisc(x, y+k*9, k*2.4, col)
	case catSecurity: // a padlock
		r.roundStrokeF(x-k*10, y-k*2, x+k*10, y+k*12, k*3.5, w, col)
		r.aaRing(x, y-k*6, k*6, w, math.Pi, 2*math.Pi, col)
		r.aaLine(x-k*6, y-k*6, x-k*6, y-k*2, w, col)
		r.aaLine(x+k*6, y-k*6, x+k*6, y-k*2, w, col)
	case catGeneral: // sliders
		for i, knob := range []float64{4, -5, 2} {
			ly := y - k*8 + k*float64(i)*8
			r.aaLine(x-k*12, ly, x+k*12, ly, w-k*0.4, col)
			r.aaDisc(x+k*knob, ly, k*3.4, col)
		}
	}
}

// surface is the ground raised by level steps: lighter on a dark theme, darker on a light one.
// When the skin pack in force gives a card color of its own, surface(3) returns it.
func surface(level int) color.RGBA {
	if level == 3 {
		if p := skinPack(); p != nil && p.Colors.CardSet {
			return rgb(p.Colors.Card)
		}
	}
	if dark() {
		return shift(walnut, 6*level)
	}
	return shift(walnut, -4*level)
}

func shadowAlpha() float64 {
	if dark() {
		return 0.6
	}
	return 0.22
}

// contrastOnAccent measures the weakest contrast across the accent's shaded
// and lit edges. The settings rail uses a 16-step gradient.
func contrastOnAccent(ink color.RGBA) float64 {
	return min(colorContrast(ink, shift(amber, 16)), colorContrast(ink, shift(amber, -16)))
}

// colorContrast is the WCAG contrast ratio of two opaque sRGB colors.
func colorContrast(a, b color.RGBA) float64 {
	channel := func(v uint8) float64 {
		c := float64(v) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	light := func(c color.RGBA) float64 {
		return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
	}
	la, lb := light(a), light(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

// onAccent chooses legible ink from the actual theme palette. A custom Light
// theme may have dark text AND a dark accent. Prefer palette ink with at least
// 4.5:1 contrast across the gradient, else use the clearer black/white ink.
func onAccent() color.RGBA {
	ink := shift(walnut, -8)
	if contrastOnAccent(cream) > contrastOnAccent(ink) {
		ink = cream
	}
	if contrastOnAccent(ink) >= 4.5 {
		return ink
	}
	black := color.RGBA{0, 0, 0, 255}
	white := color.RGBA{255, 255, 255, 255}
	if contrastOnAccent(black) >= contrastOnAccent(white) {
		return black
	}
	return white
}

// ---- anti-aliased drawing ------------------------------------------------------------------------

// clamp01 and rrDist use the built-in min and max: math.Min and math.Max handle NaN and signed
// zeros, which these never see, at several times the cost, and they run for every pixel drawn.
func clamp01(v float64) float64 { return max(0, min(1, v)) }

func lerp(a, b color.RGBA, t float64) color.RGBA {
	f := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*t + 0.5) }
	return color.RGBA{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B), 255}
}

// blendAt lays c over the pixel at (x, y) with coverage a.
func (r *paint) blendAt(x, y int, c color.RGBA, a float64) {
	if a <= 0 || !(image.Point{x, y}).In(r.dst.Rect) {
		return
	}
	i := r.dst.PixOffset(x, y)
	p := r.dst.Pix[i : i+4 : i+4]
	if a >= 1 {
		// Covered whole, the blend below works out to c itself (c + 0.5, truncated), so it is
		// written as it is: most of what is blended is inside a shape, not on its edge.
		p[0], p[1], p[2], p[3] = c.R, c.G, c.B, 255
		return
	}
	p[0] = uint8(float64(p[0])*(1-a) + float64(c.R)*a + 0.5)
	p[1] = uint8(float64(p[1])*(1-a) + float64(c.G)*a + 0.5)
	p[2] = uint8(float64(p[2])*(1-a) + float64(c.B)*a + 0.5)
	p[3] = 255
}

// rrDist is the signed distance from (px, py) to the rounded rectangle x0..x1, y0..y1 of radius
// rad: negative inside.
func rrDist(px, py, x0, y0, x1, y1, rad float64) float64 {
	qx := math.Abs(px-(x0+x1)/2) - ((x1-x0)/2 - rad)
	qy := math.Abs(py-(y0+y1)/2) - ((y1-y0)/2 - rad)
	ox, oy := max(qx, 0), max(qy, 0)
	return math.Sqrt(ox*ox+oy*oy) + min(max(qx, qy), 0) - rad
}

func rectF(b image.Rectangle) (float64, float64, float64, float64) {
	return float64(b.Min.X), float64(b.Min.Y), float64(b.Max.X), float64(b.Max.Y)
}

func (r *paint) vgradient(b image.Rectangle, top, bottom color.RGBA) {
	for y := b.Min.Y; y < b.Max.Y; y++ {
		r.span(y, b.Min.X, b.Max.X, lerp(top, bottom, float64(y-b.Min.Y)/float64(max(b.Dy()-1, 1))))
	}
}

// span paints x0 up to x1 on row y in c, solid.
func (r *paint) span(y, x0, x1 int, c color.RGBA) {
	if y < r.dst.Rect.Min.Y || y >= r.dst.Rect.Max.Y {
		return
	}
	x0, x1 = max(x0, r.dst.Rect.Min.X), min(x1, r.dst.Rect.Max.X)
	if x0 >= x1 {
		return
	}
	row := r.dst.Pix[r.dst.PixOffset(x0, y):r.dst.PixOffset(x1, y)]
	for i := 0; i < len(row); i += 4 {
		row[i], row[i+1], row[i+2], row[i+3] = c.R, c.G, c.B, 255
	}
}

// roundFill fills a rounded rectangle with a vertical gradient from top to bottom.
func (r *paint) roundFill(b image.Rectangle, rad float64, top, bottom color.RGBA) {
	x0, y0, x1, y1 := rectF(b)
	// Only the corners are worked out a pixel at a time; between them each row is solid. The rows
	// just outside the top and bottom edges are left alone: no pixel center there is covered.
	corner := min(int(math.Ceil(rad))+1, b.Dx()/2)
	// The rows between the curves of the corners (rrDist's qy not positive) cover each pixel by its
	// column alone: past the straight side, rrDist is qx - rad whatever the row, and inside it, at
	// most -rad, which with a radius of half a pixel or more is covered whole whatever the row. So
	// those rows' edges are worked out once, at the first of them, and kept for the rest: the same
	// coverage, without a square root for each pixel of a card's sides on every row.
	var keep [2 * 64]float64
	band := keep[:0]
	if 2*(corner+2) > len(keep) {
		band = nil // a corner too large to keep: every row works its own out
	}
	banded := false
	// Only the rows on the canvas: a tile of a long page scrolled off it paints nothing, and its
	// corners need not be worked out (a dashboard draws every section, seen or not).
	if b.Max.X+1 <= r.dst.Rect.Min.X || b.Min.X-1 >= r.dst.Rect.Max.X {
		return
	}
	if band != nil && rad >= 0.5 {
		if m := roundMaskFor(b.Dx(), b.Dy(), rad, corner); m != nil {
			r.roundFillMasked(b, top, bottom, corner, m)
			return
		}
	}
	for y := max(b.Min.Y, r.dst.Rect.Min.Y); y < min(b.Max.Y, r.dst.Rect.Max.Y); y++ {
		c := lerp(top, bottom, clamp01((float64(y)-y0)/(y1-y0)))
		py := float64(y) + 0.5
		inBand := band != nil && rad >= 0.5 && math.Abs(py-(y0+y1)/2)-((y1-y0)/2-rad) <= 0
		if inBand && !banded {
			for x := b.Min.X - 1; x < b.Min.X+corner; x++ {
				band = append(band, clamp01(0.5-rrDist(float64(x)+0.5, py, x0, y0, x1, y1, rad)))
			}
			for x := b.Max.X - corner; x <= b.Max.X; x++ {
				band = append(band, clamp01(0.5-rrDist(float64(x)+0.5, py, x0, y0, x1, y1, rad)))
			}
			banded = true
		}
		i := 0
		for x := b.Min.X - 1; x < b.Min.X+corner; x++ {
			if inBand {
				r.blendAt(x, y, c, band[i])
				i++
				continue
			}
			r.blendAt(x, y, c, clamp01(0.5-rrDist(float64(x)+0.5, py, x0, y0, x1, y1, rad)))
		}
		for x := b.Max.X - corner; x <= b.Max.X; x++ {
			if inBand {
				r.blendAt(x, y, c, band[i])
				i++
				continue
			}
			r.blendAt(x, y, c, clamp01(0.5-rrDist(float64(x)+0.5, py, x0, y0, x1, y1, rad)))
		}
		r.span(y, b.Min.X+corner, b.Max.X-corner, c)
	}
}

// A page's tiles and badges are drawn again at every step of a finger scrolling it, each at a new
// place, but of a few sizes only; and roundFill's corners, worked out a pixel at a time with a square
// root each, were half of a frame of a Smart Display 8's dashboard (a badge, a circle, is corner
// whole). Their coverage does not depend on where the shape is: rrDist takes each pixel's center
// from the shape's own, both halves of whole numbers, so the difference, and all that follows from
// it, is the same bits at any place. Nor on which corner: the four mirror each other exactly. So it
// is worked out once for a size and radius (roundMask) and looked up after: the same coverage, the
// same pixels.

// roundMask is the coverage of the left corner columns of a rounded rectangle's rows, as roundFill
// works them out: rows[j][k] for row j from its top edge, column k from a pixel left of its left
// edge. The bottom rows mirror the top ones; the last row kept, when the rows between the corners'
// curves are reached, stands for all of them (roundFill's band).
type roundMask struct {
	rows [][]float64
}

type roundMaskKey struct {
	w, h int
	rad  float64
}

// roundMaskMost is the most masks kept; past it they are let go together. A page has a few sizes.
const roundMaskMost = 256

var roundMasks struct {
	mu sync.Mutex
	m  map[roundMaskKey]*roundMask
}

// roundMaskFor is the mask of a w-by-h rounded rectangle of radius rad (corner as roundFill works
// it out), worked out once.
func roundMaskFor(w, h int, rad float64, corner int) *roundMask {
	if w <= 0 || h <= 0 || corner < 0 {
		return nil
	}
	key := roundMaskKey{w, h, rad}
	roundMasks.mu.Lock()
	defer roundMasks.mu.Unlock()
	if m := roundMasks.m[key]; m != nil {
		return m
	}
	x0, y0, x1, y1 := 0.0, 0.0, float64(w), float64(h)
	m := &roundMask{}
	for j := 0; j < (h+1)/2; j++ {
		py := float64(j) + 0.5
		row := make([]float64, 0, corner+1)
		for x := -1; x < corner; x++ {
			row = append(row, clamp01(0.5-rrDist(float64(x)+0.5, py, x0, y0, x1, y1, rad)))
		}
		m.rows = append(m.rows, row)
		if math.Abs(py-(y0+y1)/2)-((y1-y0)/2-rad) <= 0 {
			break // between the curves: this row's coverage is every such row's
		}
	}
	if roundMasks.m == nil || len(roundMasks.m) >= roundMaskMost {
		roundMasks.m = map[roundMaskKey]*roundMask{}
	}
	roundMasks.m[key] = m
	return m
}

// roundFillMasked is roundFill's rows with the corners' coverage looked up in m.
func (r *paint) roundFillMasked(b image.Rectangle, top, bottom color.RGBA, corner int, m *roundMask) {
	_, y0, _, y1 := rectF(b)
	h := b.Dy()
	for y := max(b.Min.Y, r.dst.Rect.Min.Y); y < min(b.Max.Y, r.dst.Rect.Max.Y); y++ {
		c := lerp(top, bottom, clamp01((float64(y)-y0)/(y1-y0)))
		j := y - b.Min.Y
		row := m.rows[min(j, h-1-j, len(m.rows)-1)]
		for k, a := range row {
			r.blendAt(b.Min.X-1+k, y, c, a)
		}
		for k := corner; k >= 0; k-- {
			r.blendAt(b.Max.X-k, y, c, row[k])
		}
		r.span(y, b.Min.X+corner, b.Max.X-corner, c)
	}
}

// roundStroke draws a rounded rectangle's outline, width w, inside its edge.
func (r *paint) roundStroke(b image.Rectangle, rad, w float64, c color.RGBA) {
	x0, y0, x1, y1 := rectF(b)
	r.roundStrokeF(x0, y0, x1, y1, rad, w, c)
}

func (r *paint) roundStrokeF(x0, y0, x1, y1, rad, w float64, c color.RGBA) {
	// Only the pixels near the edge can be covered by a stroke w wide inside it. Each row skips the
	// middle stretch whose pixels are all deeper inside than w and a pixel and a half (strokeSkip),
	// where the coverage below works out to nothing and the pixel is left alone anyway: the same
	// pixels as working every one out, at the cost of the edge rather than of the whole card.
	// Only the rows on the canvas: nothing off it is painted.
	for y := max(int(y0)-1, r.dst.Rect.Min.Y); y <= min(int(y1)+1, r.dst.Rect.Max.Y-1); y++ {
		skipFrom, skipTo := strokeSkip(float64(y)+0.5, x0, y0, x1, y1, rad, w)
		for x := int(x0) - 1; x <= int(x1)+1; x++ {
			if x == skipFrom && skipTo >= skipFrom {
				x = skipTo
				continue
			}
			d := rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
			r.blendAt(x, y, c, clamp01(0.5-(math.Abs(d+w/2)-w/2)))
		}
	}
}

// strokeSkip is the run of pixels x, skipFrom up to and including skipTo, on the row whose pixel
// centers are at py, that lie deeper inside the rounded rectangle than w and a pixel and a half
// (rrDist at most -(w+1.5)), so that a stroke w wide inside its edge covers none of them; skipFrom is
// past skipTo when there is no such run. Where qy (rrDist's) is not positive, the distance is
// max(qx, qy) - rad for any qx; where it is positive, only for qx not positive: so a pixel is that
// deep when qx and qy are both at most rad - (w+1.5), and one of them is not positive.
func strokeSkip(py, x0, y0, x1, y1, rad, w float64) (skipFrom, skipTo int) {
	if w < 0 || math.IsNaN(w) || math.IsNaN(rad) {
		return 1, 0
	}
	limit := rad - (w + 1.5)
	qy := math.Abs(py-(y0+y1)/2) - ((y1-y0)/2 - rad)
	if qy > limit {
		return 1, 0
	}
	lx := limit
	if qy > 0 {
		lx = min(limit, 0)
	}
	// qx at most lx: |px - cx| at most m.
	m := (x1-x0)/2 - rad + lx
	if !(m >= 0) { // NaN too
		return 1, 0
	}
	cx := (x0 + x1) / 2
	// px = x + 0.5 within [cx-m, cx+m]; a whole pixel short at each end, so rounding cannot take in
	// one that is covered.
	return int(math.Ceil(cx-m-0.5)) + 1, int(math.Floor(cx+m-0.5)) - 1
}

// roundHighlight is the light catching a raised surface's top edge.
func (r *paint) roundHighlight(b image.Rectangle, rad float64) {
	x0, y0, x1, y1 := rectF(b)
	hl := color.RGBA{255, 255, 255, 255}
	for y := b.Min.Y; y < b.Min.Y+int(rad)+2 && y < b.Max.Y; y++ {
		fall := 1 - clamp01((float64(y)-y0)/(rad+2))
		// Along the row's straight stretch the distance is the row's alone (shadowFlat), and so is
		// the light: below the top edge it is none, and that stretch, most of a wide card's row, is
		// passed over rather than worked out a pixel at a time.
		flatFrom, flatTo := shadowFlat(float64(y)+0.5, x0, y0, x1, y1, rad)
		flatA := 0.0
		if flatFrom <= flatTo {
			d := rrDist(float64(flatFrom)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
			flatA = clamp01(0.5-(math.Abs(d+0.6)-0.6)) * fall * 0.22
		}
		for x := b.Min.X; x < b.Max.X; x++ {
			if x >= flatFrom && x <= flatTo {
				if flatA <= 0 {
					x = flatTo
					continue
				}
				r.blendAt(x, y, hl, flatA)
				continue
			}
			d := rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
			edge := clamp01(0.5 - (math.Abs(d+0.6) - 0.6))
			r.blendAt(x, y, hl, edge*fall*0.22)
		}
	}
}

// roundShadow is the soft shadow a rounded rectangle casts, blur pixels wide and dropped dy. The
// rectangle is always filled over it after, so the shadow under its solid middle is not drawn.
func (r *paint) roundShadow(b image.Rectangle, rad, blur float64, dy int, alpha float64) {
	r.roundShadowIn(b, rad, blur, dy, alpha, r.dst.Rect, nil)
}

// roundShadowIn is roundShadow drawn only inside clip, and where mask is given, only as much as it
// says at each pixel (0 to 1): the shadow laid on one thing drawn after it.
func (r *paint) roundShadowIn(b image.Rectangle, rad, blur float64, dy int, alpha float64, clip image.Rectangle, mask func(x, y int) float64) {
	pad := int(blur) + 1
	covered := b.Inset(int(rad) + 2)
	area := image.Rect(b.Min.X-pad, b.Min.Y+dy-pad, b.Max.X+pad, b.Max.Y+dy+pad).Intersect(clip)
	// A clip that starts past the covered middle's left edge never jumps it, and draws it, and one that
	// ends inside it draws the pixel the jump lands on: those are worked out a pixel at a time, as is a
	// masked shadow.
	cut := covered.Min.X < covered.Max.X && (area.Min.X > covered.Min.X || area.Max.X <= covered.Max.X)
	if mask == nil && !cut {
		if m := shadowMaskFor(b.Dx(), b.Dy(), rad, blur, dy); m != nil {
			r.roundShadowMasked(b, pad, dy, alpha, area, m)
			return
		}
	}
	r.roundShadowEach(b, rad, blur, dy, alpha, area, mask)
}

// roundShadowEach is roundShadowIn worked out at each pixel of area.
func (r *paint) roundShadowEach(b image.Rectangle, rad, blur float64, dy int, alpha float64, area image.Rectangle, mask func(x, y int) float64) {
	x0, y0, x1, y1 := rectF(b.Add(image.Pt(0, dy)))
	black := color.RGBA{0, 0, 0, 255}
	covered := b.Inset(int(rad) + 2)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		// Along the straight stretch of the row the distance is the row's alone (shadowFlat): it is
		// worked out once, by rrDist at the stretch's first pixel, rather than at every pixel of it.
		flatFrom, flatTo := shadowFlat(float64(y)+0.5, x0, y0, x1, y1, rad)
		flatD := 0.0
		if flatFrom <= flatTo {
			flatD = rrDist(float64(flatFrom)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
		}
		for x := area.Min.X; x < area.Max.X; x++ {
			if y >= covered.Min.Y && y < covered.Max.Y && x == covered.Min.X {
				x = covered.Max.X // jump the covered middle of the row
			}
			var d float64
			if x >= flatFrom && x <= flatTo {
				d = flatD
			} else {
				d = rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
			}
			f := 1 - clamp01((d+blur*0.3)/(blur*1.3))
			a := alpha * f * f
			if mask != nil {
				a *= mask(x, y)
			}
			r.blendAt(x, y, black, a)
		}
	}
}

// A shadow, like a rounded fill's corners (roundMask), depends only on its shape's size, radius, blur
// and drop, the same bits wherever it is drawn: rrDist and shadowFlat take each pixel's center from
// the shape's own, both halves of whole numbers. The radio drawer's panel cast one of 560 by 840
// pixels, 22 ms of each frame of a finger scrolling it on a Smart Display 8, and its rows' buttons as
// much again between them. So a shadow's falloff is worked out once for a shape (shadowMask) and only
// laid on after: the same pixels.

// shadowMask is a shadow's falloff, f in roundShadowIn, for each pixel of the w+2*pad by h+2*pad
// area round its shape that roundShadowIn draws: row j of the area, from its top, holds the pixels
// left of skip (from the area's left) and those from skipTo on; the covered middle between is not
// drawn.
type shadowMask struct {
	w    int
	rows []shadowMaskRow
}

type shadowMaskRow struct {
	skip, skipTo int
	f            []float64 // the pixels left of skip, then those from skipTo on
}

type shadowMaskKey struct {
	w, h, dy  int
	rad, blur float64
}

// shadowMaskMost is the most masks kept, and shadowMaskPixels the most pixels among them; past either
// they are let go together. A page casts shadows of a few sizes.
const (
	shadowMaskMost   = 256
	shadowMaskPixels = 4 << 20
)

var shadowMasks struct {
	mu     sync.Mutex
	m      map[shadowMaskKey]*shadowMask
	pixels int
}

// shadowMaskFor is the falloff of a w-by-h shape's shadow, worked out once; nil for a shape too large
// to keep.
func shadowMaskFor(w, h int, rad, blur float64, dy int) *shadowMask {
	if w <= 0 || h <= 0 || math.IsNaN(rad) || math.IsNaN(blur) || blur > 512 {
		return nil
	}
	key := shadowMaskKey{w, h, dy, rad, blur}
	shadowMasks.mu.Lock()
	defer shadowMasks.mu.Unlock()
	if m := shadowMasks.m[key]; m != nil {
		return m
	}
	pad := int(blur) + 1
	b := image.Rect(0, 0, w, h)
	x0, y0, x1, y1 := rectF(b.Add(image.Pt(0, dy)))
	covered := b.Inset(int(rad) + 2)
	area := image.Rect(-pad, dy-pad, w+pad, h+dy+pad)
	if area.Dx()*area.Dy() > shadowMaskPixels {
		return nil
	}
	m := &shadowMask{w: area.Dx()}
	n := 0
	for y := area.Min.Y; y < area.Max.Y; y++ {
		flatFrom, flatTo := shadowFlat(float64(y)+0.5, x0, y0, x1, y1, rad)
		flatD := 0.0
		if flatFrom <= flatTo {
			flatD = rrDist(float64(flatFrom)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
		}
		row := shadowMaskRow{skip: area.Dx(), skipTo: area.Dx()}
		if y >= covered.Min.Y && y < covered.Max.Y {
			row.skip, row.skipTo = covered.Min.X-area.Min.X, max(covered.Max.X, covered.Min.X)-area.Min.X
		}
		row.f = make([]float64, 0, area.Dx()-(row.skipTo-row.skip))
		for x := area.Min.X; x < area.Max.X; x++ {
			if x-area.Min.X == row.skip {
				x = row.skipTo + area.Min.X
				if x >= area.Max.X {
					break
				}
			}
			var d float64
			if x >= flatFrom && x <= flatTo {
				d = flatD
			} else {
				d = rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
			}
			row.f = append(row.f, 1-clamp01((d+blur*0.3)/(blur*1.3)))
		}
		n += len(row.f)
		m.rows = append(m.rows, row)
	}
	if shadowMasks.m == nil || len(shadowMasks.m) >= shadowMaskMost || shadowMasks.pixels+n > shadowMaskPixels {
		shadowMasks.m, shadowMasks.pixels = map[shadowMaskKey]*shadowMask{}, 0
	}
	shadowMasks.m[key] = m
	shadowMasks.pixels += n
	return m
}

// roundShadowMasked lays the shadow of b, its falloff m, on the pixels of area (within the area m
// covers), as roundShadowIn's blend to black does.
func (r *paint) roundShadowMasked(b image.Rectangle, pad, dy int, alpha float64, area image.Rectangle, m *shadowMask) {
	area = area.Intersect(r.dst.Rect)
	ox, oy := b.Min.X-pad, b.Min.Y+dy-pad
	for y := area.Min.Y; y < area.Max.Y; y++ {
		row := &m.rows[y-oy]
		lo, hi := area.Min.X-ox, area.Max.X-ox
		r.shadowRun(y, ox, lo, min(hi, row.skip), row.f, 0, alpha)
		r.shadowRun(y, ox, max(lo, row.skipTo), hi, row.f, row.skip-row.skipTo, alpha)
	}
}

// shadowRun blends the pixels from lo up to hi (from ox) of row y to black, f[k+at] each's falloff.
func (r *paint) shadowRun(y, ox, lo, hi int, f []float64, at int, alpha float64) {
	if lo >= hi {
		return
	}
	i := r.dst.PixOffset(ox+lo, y)
	p := r.dst.Pix[i : i+4*(hi-lo) : i+4*(hi-lo)]
	f = f[lo+at : hi+at]
	for k, v := range f {
		a := alpha * v * v
		if a <= 0 {
			continue
		}
		q := p[4*k : 4*k+4 : 4*k+4]
		if a >= 1 {
			q[0], q[1], q[2], q[3] = 0, 0, 0, 255
			continue
		}
		// blendAt's blend to black: its c*a terms are nothing.
		q[0] = uint8(float64(q[0])*(1-a) + 0.5)
		q[1] = uint8(float64(q[1])*(1-a) + 0.5)
		q[2] = uint8(float64(q[2])*(1-a) + 0.5)
		q[3] = 255
	}
}

// shadowFlat is the run of pixels x, flatFrom up to and including flatTo, on the row whose pixel
// centers are at py, where rrDist is the same for every pixel: where qx is at most qy and at most 0,
// ox is 0 and max(qx, qy) is qy, so rrDist works out the very same expression on the row's qy at every
// x. A pixel short at each end, so a rounding of qx at the edge of the run cannot take in one where it
// is not. flatFrom is past flatTo when the row has no such run.
func shadowFlat(py, x0, y0, x1, y1, rad float64) (flatFrom, flatTo int) {
	if math.IsNaN(rad) {
		return 1, 0
	}
	qy := math.Abs(py-(y0+y1)/2) - ((y1-y0)/2 - rad)
	m := (x1-x0)/2 - rad + min(qy, 0) - 1
	if m < 0 || math.IsNaN(m) {
		return 1, 0
	}
	cx := (x0 + x1) / 2
	return int(math.Ceil(cx-m-0.5)) + 1, int(math.Floor(cx+m-0.5)) - 1
}

// rule is a thin horizontal line in the rules color.
func (r *paint) rule(x0, x1, y int, alpha float64) {
	for x := x0; x < x1; x++ {
		r.blendAt(x, y, ember, alpha)
	}
}

// aaLine is a stroke of width w with round ends.
func (r *paint) aaLine(x0, y0, x1, y1, w float64, c color.RGBA) {
	dx, dy := x1-x0, y1-y0
	l2 := dx*dx + dy*dy
	for y := int(math.Min(y0, y1) - w - 1); y <= int(math.Max(y0, y1)+w+1); y++ {
		for x := int(math.Min(x0, x1) - w - 1); x <= int(math.Max(x0, x1)+w+1); x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			t := 0.0
			if l2 > 0 {
				t = clamp01(((px-x0)*dx + (py-y0)*dy) / l2)
			}
			d := math.Hypot(px-(x0+t*dx), py-(y0+t*dy)) - w/2
			r.blendAt(x, y, c, clamp01(0.5-d))
		}
	}
}

// aaRing is an arc of a circle of radius rad and width w, from angle a0 to a1 (y points down).
//
// Only pixels whose centers lie within half a pixel of the band get any coverage, and blendAt leaves
// the rest alone, so each row is walked only across the band (ringSpans), and a partial arc only over
// the box round its sector (sectorBox): the same pixels at the same coverage as walking the whole
// square round the circle, an angle for every one, which on the Spot cost the settings screen's
// scroll thumb, an arc a quarter of the way round the edge, 140 ms of a 200 ms frame.
func (r *paint) aaRing(cx, cy, rad, w, a0, a1 float64, c color.RGBA) {
	full := a1-a0 >= 2*math.Pi-1e-9
	x0, y0 := int(cx-rad-w-1), int(cy-rad-w-1)
	x1, y1 := int(cx+rad+w+1), int(cy+rad+w+1)
	// A pixel the ring covers at all has its center nearer than this to the circle; the margin past
	// the half pixel is slack for the rounding of the spans below, never a pixel more blended.
	reach := w/2 + 1.5
	if !full {
		bx0, by0, bx1, by1 := sectorBox(max(rad-reach, 0), rad+reach, a0, a1)
		x0, y0 = max(x0, int(math.Floor(cx+bx0))-2), max(y0, int(math.Floor(cy+by0))-2)
		x1, y1 = min(x1, int(math.Ceil(cx+bx1))+2), min(y1, int(math.Ceil(cy+by1))+2)
	}
	for y := y0; y <= y1; y++ {
		py := float64(y) + 0.5 - cy
		for _, sp := range ringSpans(cx, py, rad+reach, rad-reach) {
			for x := max(sp[0], x0); x <= min(sp[1], x1); x++ {
				px := float64(x) + 0.5 - cx
				d := math.Abs(math.Hypot(px, py)-rad) - w/2
				if d >= 0.5 {
					continue // clamp01(0.5-d) is 0: nothing to blend
				}
				if !full {
					a := math.Atan2(py, px)
					for a < a0 {
						a += 2 * math.Pi
					}
					for a > a0+2*math.Pi {
						a -= 2 * math.Pi
					}
					if a > a1 {
						continue
					}
				}
				r.blendAt(x, y, c, clamp01(0.5-d))
			}
		}
	}
}

// ringSpans is the stretch of the row at py (from the center, y down) that lies between the circles of
// radius inner and outer about a center at cx: one span where the row passes outside the hole, two
// where it crosses it (one again if the hole is too narrow for two), none where it misses the ring.
// Each end is a pixel wide of the exact edge.
func ringSpans(cx, py, outer, inner float64) [][2]int {
	if math.Abs(py) >= outer {
		return nil
	}
	xo := math.Sqrt(outer*outer - py*py)
	left, right := int(math.Floor(cx-xo))-1, int(math.Ceil(cx+xo))+1
	if inner <= 0 || math.Abs(py) >= inner {
		return [][2]int{{left, right}}
	}
	xi := math.Sqrt(inner*inner - py*py)
	leftEnd, rightStart := int(math.Ceil(cx-xi))+1, int(math.Floor(cx+xi))-1
	if leftEnd >= rightStart {
		// A hole narrower than the slack: the two spans would overlap, and the pixels they share
		// would be blended twice. They make one span between them.
		return [][2]int{{left, right}}
	}
	return [][2]int{{left, leftEnd}, {rightStart, right}}
}

// sectorBox bounds the sector from angle a0 to a1 (radians, y down, a1 at most a full turn past a0)
// between radii inner and outer about the origin: its four corners, and the outer circle wherever
// the sector crosses one of the axes.
func sectorBox(inner, outer, a0, a1 float64) (x0, y0, x1, y1 float64) {
	x0, y0, x1, y1 = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	take := func(rr, a float64) {
		x, y := rr*math.Cos(a), rr*math.Sin(a)
		x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
	}
	for _, a := range []float64{a0, a1} {
		take(inner, a)
		take(outer, a)
	}
	for k := math.Ceil(a0 / (math.Pi / 2)); k*math.Pi/2 <= a1; k++ {
		take(outer, k*math.Pi/2)
	}
	return x0, y0, x1, y1
}

func (r *paint) aaDisc(cx, cy, rad float64, c color.RGBA) {
	for y := int(cy - rad - 1); y <= int(cy+rad+1); y++ {
		for x := int(cx - rad - 1); x <= int(cx+rad+1); x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy) - rad
			r.blendAt(x, y, c, clamp01(0.5-d))
		}
	}
}

// Keys are presentation only; categoryNames remain stable for API lookups.
var categoryNameKeys = [categories]string{"ui_display", "ui_sound", "ui_alarms", "ui_connections", "ui_privacy", "ui_general"}
var categoryTitleKeys = [categories]string{"ui_display", "ui_sound_voice", "ui_alarms_timers", "ui_connections", "ui_privacy_security", "ui_general"}
var categoryBlurbKeys = [categories]string{"ui_brightness_night_theme_home_screen_and_weather", "ui_volume_voice_quiet_hours_and_music", "ui_alarms_on_this_device_and_how_they_ring", "ui_wi_fi_bluetooth_and_the_bluetooth_proxy", "ui_remote_access_and_how_this_device_is_reached", "ui_name_weather_updates_and_restart"}
