//go:build !dot

package display

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg" // an add-on's JPEGs
	_ "image/png"  // and PNGs
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/image/font"
	_ "golang.org/x/image/webp" // and WebPs

	"github.com/HuskerMinion/techo5/echod/internal/lib/mdi"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// An add-on's scene (stage 2 of the add-on API, docs/addon-api.md), laid out and drawn by the display in
// its own theme, fonts and colors: the add-on sends blocks, never pixels but its images, and nothing in a
// block names a color, a place or a size in pixels. This is the part the Show and the Spot share, and the
// fake daemon's PNG of a scene too (RenderAddonScene): the layout of a scene into boxes, drawing them, and
// finding what a finger is on. Where a page or a card goes on each screen, and the name bar over a page,
// are each screen's (addon_screen.go, addon_screen_spot.go).
//
// A layout is made once for a scene as it is (its revision, its images' generation, its room and the
// fonts) and kept, so a frame that draws a page only draws it: nothing is measured, wrapped or decoded
// per frame. Images are decoded and scaled away from drawing (addonPics), and a frame draws the ones
// ready and leaves the others' places empty.

// sceneMetrics are a scene's sizes on the screen in hand: its four text sizes, the four spacings, and
// the parts' heights and paddings.
type sceneMetrics struct {
	text   [4]int // small, body, title, huge
	gap    [4]int // none, small, normal, large
	label  int    // a button's or a chip's words
	pad    int    // inside a card
	button int    // a button's height
	chip   int    // a chip's height
	padX   int    // either side of a button's or a chip's words
	icon   int    // an icon on a button or a chip
	bar    int    // a progress bar's thickness
	stripe int    // a card's accent stripe
	dot    int    // a page dot's room across: a place to tap, so never under minTap
	dotR   [2]int // a page dot's radius, and the lit one's
}

// minTap is the least a place to tap is given either way, in pixels on any screen: a list's tappable
// item is as tall at the least (listItemHeight), and a page dot as wide and as tall.
const minTap = 48

// sceneMetrics are the Show 5's sizes scaled to the screen, or the Spot's own, a step smaller, for the
// round panel.
func (p *paint) sceneMetrics() sceneMetrics {
	if p.round {
		return sceneMetrics{text: [4]int{19, 24, 31, 54}, gap: [4]int{0, 6, 12, 22}, label: 22, pad: 14,
			button: 50, chip: 40, padX: 16, icon: 24, bar: 8, stripe: 5, dot: minTap, dotR: [2]int{4, 7}}
	}
	s := p.s
	// A page dot's room across and its sizes are the device's own page dots' (the deck's): a small dot,
	// the lit one larger, each in a place wider than a finger.
	return sceneMetrics{text: [4]int{s(22), s(28), s(38), s(72)}, gap: [4]int{0, s(8), s(16), s(28)}, label: s(25),
		pad: s(18), button: s(60), chip: s(46), padX: s(22), icon: s(28), bar: s(10), stripe: s(6),
		dot: max(s(56), minTap), dotR: [2]int{s(5), s(8)}}
}

// sceneSize is a text size's place in sceneMetrics.text.
func sceneSize(size string) int {
	switch size {
	case addonapi.SizeSmall:
		return 0
	case addonapi.SizeTitle:
		return 2
	case addonapi.SizeHuge:
		return 3
	}
	return 1
}

// sceneGap is a spacing's room.
func (m sceneMetrics) sceneGap(spacing string) int {
	switch spacing {
	case "none":
		return m.gap[0]
	case "small":
		return m.gap[1]
	case "large":
		return m.gap[3]
	}
	return m.gap[2]
}

// sceneFaceKey is a face of a scene's: the fonts, the size and the weight.
type sceneFaceKey struct {
	k    fontKey
	px   int
	bold bool
}

// sceneFaces keeps the faces scenes are drawn in, made once each: a face is not cheap to make.
var sceneFaces struct {
	mu sync.Mutex
	m  map[sceneFaceKey]font.Face
}

// sceneFace is the screen's font at px pixels, regular or bold, at the text size in force.
func sceneFace(k fontKey, px int, bold bool) font.Face {
	key := sceneFaceKey{k, px, bold}
	sceneFaces.mu.Lock()
	defer sceneFaces.mu.Unlock()
	if f, ok := sceneFaces.m[key]; ok {
		return f
	}
	if len(sceneFaces.m) > 48 {
		sceneFaces.m = nil // another font or text size: the faces of the last go
	}
	for old := range sceneFaces.m {
		if old.k.gen != k.gen {
			delete(sceneFaces.m, old)
		}
	}
	if sceneFaces.m == nil {
		sceneFaces.m = map[sceneFaceKey]font.Face{}
	}
	f := k.face(bold, float64(px))
	sceneFaces.m[key] = f
	return f
}

// sceneBox is one block where the layout put it. A box in a list has its place in the list's content,
// from the top of the list's view, which is scrolled by the list's offset when it is drawn.
type sceneBox struct {
	b         *addonapi.Block
	r         image.Rectangle
	list      int // 1 and up: the list it is in; 0 for none
	item      bool
	lines     []string // a text's lines, a button's or a chip's one
	face      font.Face
	tap       string          // what a tap on it sends: a button's or a chip's id, or a list item's
	step      int             // a stepper's − (-1) or + (1), or a page dot's number (dot)
	dot       bool            // one of a dots block's dots: a tap on it lights it
	pic       scenePic        // an image's
	head      bool            // a list's section heading
	headColor string          // a list section heading's named color (addonapi.SectionColors)
	rule      bool            // a rule between a list's items
	label     image.Rectangle // a progress tied to a timer: where its time is written; a stepper's number
	clip      image.Rectangle // the room it was laid out in, which nothing of it is drawn outside
	lead      bool            // a list row's icon at its start
	whole     bool            // a list row's picture at its start: shown, in a scroll, only whole
	in        image.Rectangle // in a list, the item it belongs to, in the list's content: shown with it, whole
	hit       bool            // only takes a tap, drawn as nothing: a canvas image slot's (Slot.Press, look2)
	// Canvas text slot fields (look1, addon_canvas.go).
	canvasText   bool       // text slot inside a canvas: checked at 4.5:1 against background
	hasTextColor bool       // explicit #rrggbb color on a canvas text slot
	textColor    color.RGBA // parsed slot.Color
}

// scenePic is an image's bytes and the key that names them, and the size it was laid out at.
type scenePic struct {
	data  []byte
	key   string
	cover bool
	// slot is the image block's id, when it has one: while a new picture for it is being made, the
	// block goes on showing the one it showed last (addonPictures.shown) rather than an empty box.
	slot string
}

// sceneList is a list's view on the page, and how tall its content is: how far it can scroll.
type sceneList struct {
	view    image.Rectangle
	content int
}

// sceneLayout is a scene laid out.
type sceneLayout struct {
	boxes []sceneBox
	lists []sceneList
	// height is how tall the laid-out scene is: a card is as tall as what it holds. room is where it was
	// laid out, which nothing of it is drawn outside.
	height int
	room   image.Rectangle
	// width is how wide a line card's scene is (addonapi.FormLine): as wide as what it holds, at most
	// room's width. 0 for anything else, which is as wide as its room.
	width int
	// rev is the scene's revision it was laid out from (serve.Scene.Rev), which a tap found in it is
	// sent with, so a tap on a layout older than a change to what it hit is not sent for what is there
	// now.
	rev uint64
	// thumbClear is a place drawn over the scene that a list's thumb keeps below: the way out of a full
	// page (screen.full), in its corner, which the thumb at the right edge would otherwise run under.
	thumbClear image.Rectangle
	// Canvas fields (look1, addon_canvas.go): canvas is true for a BlockCanvas root, bg is its
	// background picture drawn cover over room, and font is the fontKey used to lay it out.
	canvas bool
	bg     scenePic
	font   fontKey
}

// sceneImages answers an image block's bytes and their key (addonhost.Host.Image); false while there are
// none yet.
type sceneImages func(b *addonapi.Block) ([]byte, string, bool)

// sceneLayouter lays out one scene.
type sceneLayouter struct {
	p      *paint
	m      sceneMetrics
	k      fontKey
	card   bool
	line   bool // a line card's: each text one line
	imgs   sceneImages
	out    *sceneLayout
	list   int // the list being laid out, 1 and up
	imageH int // the tallest an image is laid out by itself
	// clip is the room the block being laid out has, its column's, its row's, the scene's: what does not
	// fit whole in it is left out (add), never drawn over its neighbors or cut through its words. Inside a
	// list, which scrolls, it is unbounded.
	clip image.Rectangle
}

// unbounded is a clip that leaves nothing out: a list's content, which scrolls.
var unbounded = image.Rect(-1<<20, -1<<20, 1<<20, 1<<20)

// layoutScene lays a scene out in room: a page's whole content, or a card's width (its height is what it
// holds, at most room's).
func (p *paint) layoutScene(root *addonapi.Block, room image.Rectangle, card bool, imgs sceneImages) *sceneLayout {
	return p.layoutSceneAs(root, room, card, false, imgs)
}

// layoutSceneAs is layoutScene for a line card as well (line, addonapi.FormLine): each of its texts one
// line, and the layout as wide as what it holds (sceneLayout.width), for the line to be no wider.
func (p *paint) layoutSceneAs(root *addonapi.Block, room image.Rectangle, card, line bool, imgs sceneImages) *sceneLayout {
	return p.layoutSceneFor(root, room, card, line, canvasSurface{}, imgs)
}

// layoutSceneFor is layoutSceneAs with explicit canvas surface constraints for look1 canvas roots.
func (p *paint) layoutSceneFor(root *addonapi.Block, room image.Rectangle, card, line bool, surf canvasSurface, imgs sceneImages) *sceneLayout {
	if root.Type == addonapi.BlockCanvas {
		return p.layoutCanvasFor(root, room, surf, imgs)
	}
	l := &sceneLayouter{p: p, m: p.sceneMetrics(), k: p.faceKey(), card: card, line: line, imgs: imgs, out: &sceneLayout{font: p.faceKey()}}
	l.imageH = room.Dy() * 6 / 10
	if card {
		l.imageH = room.Dy()
	}
	h := room.Dy()
	if card || (root.Type != addonapi.BlockColumn && root.Type != addonapi.BlockList) {
		h = min(l.size(root, room.Dx()).Y, room.Dy())
	}
	r := image.Rect(room.Min.X, room.Min.Y, room.Max.X, room.Min.Y+h)
	if line {
		// A line is as wide as what it holds, and what it holds is laid out in that, not in all the room:
		// a picture or centered words on their own would otherwise stand off past the line's end.
		l.out.width = min(l.size(root, room.Dx()).X, room.Dx())
		r.Max.X = r.Min.X + l.out.width
	}
	l.clip = r
	l.place(root, r)
	if card {
		// A card is as tall as what it kept: what did not fit whole was left out, and leaves no room.
		h = 0
		for _, b := range l.out.boxes {
			h = max(h, b.r.Max.Y-room.Min.Y)
		}
		h = min(h, room.Dy())
	}
	l.out.height, l.out.room = h, room
	return l.out
}

// face is the face of a text block of size, regular or bold.
func (l *sceneLayouter) face(size string, bold bool) font.Face {
	return sceneFace(l.k, l.m.text[sceneSize(size)], bold)
}

func (l *sceneLayouter) labelFace() font.Face { return sceneFace(l.k, l.m.label, true) }

// lineH is a face's line height.
func lineH(f font.Face) int {
	if f == nil {
		return 0
	}
	return f.Metrics().Height.Ceil()
}

// textLines is a text block's words in lines of at most w, line breaks kept, held to its max_lines
// (on a card, to addonapi.MaxCardLines), the last cut with an ellipsis when words are left over.
func (l *sceneLayouter) textLines(b *addonapi.Block, f font.Face, w int) []string {
	most := b.MaxLines
	if l.card && (most == 0 || most > addonapi.MaxCardLines) {
		most = addonapi.MaxCardLines
	}
	if l.line {
		most = 1 // a line card's words, as addonapi checks them, are one line each
	}
	return l.p.wrapBlockText(b, f, w, most)
}

// wrapBlockText wraps b.Text into lines at most w pixels wide in f, preserving explicit newlines
// and capping to most lines (when most > 0) with an ellipsis on the last line.
func (p *paint) wrapBlockText(b *addonapi.Block, f font.Face, w, most int) []string {
	var lines []string
	for _, para := range strings.Split(b.Text, "\n") {
		if strings.TrimSpace(para) == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, p.wrapLines(f, para, max(w, 1))...)
	}
	if most > 0 && len(lines) > most {
		rest := strings.Join(lines[most-1:], " ")
		lines = append(lines[:most-1], p.fit(f, rest+" …", w))
	}
	for i, ln := range lines {
		lines[i] = p.fit(f, ln, w)
	}
	return lines
}

// widest is the widest of lines in f.
func (l *sceneLayouter) widest(f font.Face, lines []string) int {
	w := 0
	for _, ln := range lines {
		w = max(w, l.p.width(f, ln))
	}
	return w
}

// pressWidth is a button's or a chip's natural width: its icon and its words, padded, at most w.
func (l *sceneLayouter) pressWidth(b *addonapi.Block, w int) int {
	n := 2 * l.m.padX
	if b.Icon != "" {
		n += l.m.icon
	}
	if b.Label != "" {
		if b.Icon != "" {
			n += l.m.gap[1]
		}
		n += l.p.width(l.labelFace(), b.Label)
	}
	return min(n, w)
}

// pressStart is where a button's or a chip's icon starts in r (its words, when it has no icon), given
// whether it has an icon and how wide its words are as drawn. The icon and the words are centered
// together, so one that a weight (or a stretched row) makes wider than they are keeps them in its middle,
// as an icon-only one always was, and one at its own width (pressWidth) starts them at its padding as
// before. Words cut to fit start at the padding too, their ellipsis at the end, rather than moving by
// the bit of room the cut left over.
func pressStart(r image.Rectangle, m sceneMetrics, icon bool, words int, cut bool) int {
	if cut {
		return r.Min.X + m.padX
	}
	n := words
	if icon {
		n += m.icon
		if words > 0 {
			n += m.gap[1]
		}
	}
	return r.Min.X + (r.Dx()-n)/2
}

// picOf is an image block's bytes and their source size, when there are any yet.
func (l *sceneLayouter) picOf(b *addonapi.Block) (scenePic, image.Point, bool) {
	if l.imgs == nil {
		return scenePic{}, image.Point{}, false
	}
	data, key, ok := l.imgs(b)
	if !ok {
		return scenePic{}, image.Point{}, false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || addonapi.ImageSize(cfg.Width, cfg.Height) != nil {
		return scenePic{}, image.Point{}, false
	}
	return scenePic{data: data, key: key, cover: b.Fit == "cover", slot: b.ID}, image.Pt(cfg.Width, cfg.Height), true
}

// imageSize is an image's natural size in w: its own pixels at the screen's scale, at most w wide and
// imageH tall, its shape kept; one not there yet is a 16:9 place.
func (l *sceneLayouter) imageSize(b *addonapi.Block, w int) image.Point {
	_, src, ok := l.picOf(b)
	if !ok {
		pw := min(w, l.p.s(320))
		return image.Pt(pw, min(pw*9/16, l.imageH))
	}
	iw, ih := l.p.s(src.X), l.p.s(src.Y)
	if l.p.round {
		iw, ih = src.X, src.Y
	}
	if b.Fit == "cover" && iw < w {
		ih, iw = ih*w/max(iw, 1), w
	}
	if iw > w {
		ih, iw = ih*w/max(iw, 1), w
	}
	if ih > l.imageH {
		iw, ih = iw*l.imageH/max(ih, 1), l.imageH
	}
	return image.Pt(max(iw, 1), max(ih, 1))
}

// size is a block's natural size in w: as wide as it needs, at most w, and as tall as that makes it.
func (l *sceneLayouter) size(b *addonapi.Block, w int) image.Point {
	m := l.m
	switch b.Type {
	case addonapi.BlockText:
		f := l.face(b.Size, b.Bold)
		lines := l.textLines(b, f, w)
		return image.Pt(l.widest(f, lines), len(lines)*lineH(f))
	case addonapi.BlockButton:
		return image.Pt(l.pressWidth(b, w), m.button)
	case addonapi.BlockChip:
		return image.Pt(l.pressWidth(b, w), m.chip)
	case addonapi.BlockToggle:
		return image.Pt(min(w, l.p.width(l.face(addonapi.SizeBody, false), b.Label)+m.gap[2]+l.toggleW()), m.button)
	case addonapi.BlockStepper:
		lw := 0
		if b.Label != "" {
			lw = l.p.width(l.face(addonapi.SizeBody, false), b.Label) + m.gap[2]
		}
		return image.Pt(min(w, lw+l.stepperControls(b)), l.stepperSide(b))
	case addonapi.BlockDots:
		return image.Pt(min(w, b.Count*m.dot), l.dotsH())
	case addonapi.BlockProgress:
		h := m.bar
		if b.Timer != "" {
			h = max(h, lineH(l.face(addonapi.SizeBody, false)))
		}
		return image.Pt(w, h)
	case addonapi.BlockDivider:
		return image.Pt(w, 2*m.gap[1]+1)
	case addonapi.BlockSpacer:
		return image.Pt(m.gap[2], m.gap[2])
	case addonapi.BlockImage:
		return l.imageSize(b, w)
	case addonapi.BlockList:
		pad := m.sceneGap(b.Spacing)
		h := 0
		for si := range b.Sections {
			h += l.sectionHeight(&b.Sections[si], pad, w)
		}
		return image.Pt(w, h)
	case addonapi.BlockCard:
		inner := l.columnSize(b.Children, b.Spacing, w-2*m.pad-m.stripe)
		return image.Pt(w, inner.Y+2*m.pad)
	case addonapi.BlockRow:
		lead := l.leadW(b)
		widths, h := l.rowWidths(b, w-lead)
		total := lead
		for _, x := range widths {
			total += x
		}
		if side := l.leadSide(b); side > 0 {
			h = max(h, side)
		}
		return image.Pt(min(w, total+m.sceneGap(b.Spacing)*max(len(widths)-1, 0)), h)
	case addonapi.BlockColumn:
		return l.columnSize(b.Children, b.Spacing, w)
	}
	return image.Point{}
}

// toggleW is how wide a toggle's switch is.
func (l *sceneLayouter) toggleW() int { return l.m.chip * 7 / 4 }

// leadSide is the side of a list row's picture or icon square: button-sized for a thumbnail, icon-sized
// for an MDI glyph so checkbox or status rows stay compact; 0 when the row has neither.
func (l *sceneLayouter) leadSide(b *addonapi.Block) int {
	if b.Type != addonapi.BlockRow {
		return 0
	}
	if _, ok := b.Thumb(); ok {
		return l.m.button
	}
	if b.Icon != "" {
		return l.m.icon
	}
	return 0
}

// leadW is the room a list row's picture or icon takes at its start, gap and all; 0 for a row with
// neither.
func (l *sceneLayouter) leadW(b *addonapi.Block) int {
	side := l.leadSide(b)
	if side == 0 {
		return 0
	}
	return side + l.m.sceneGap(b.Spacing)
}

// stepperSide is how tall a stepper is, and how wide and tall its round − and +: a button's height, or a
// chip's for a small one (#720), whose page needs the room for other things. A chip is a finger's size
// already, and a tap on − or + reaches past its edge as on a chip, so neither is too small to hit.
func (l *sceneLayouter) stepperSide(b *addonapi.Block) int {
	if b.Size == addonapi.SizeSmall {
		return l.m.chip
	}
	return l.m.button
}

// stepperControls is how wide a stepper's − number unit + is: two round buttons and, between them, room
// for the widest its number can be with its unit, so the buttons do not move as it changes.
func (l *sceneLayouter) stepperControls(b *addonapi.Block) int {
	f := l.face(addonapi.SizeBody, true)
	w := 0
	for _, v := range []*float64{b.Min, b.Max, b.Value} {
		if v != nil {
			c := *b
			c.Value = v
			w = max(w, l.p.width(f, stepperValue(&c)))
		}
	}
	return 2*l.stepperSide(b) + 2*l.m.gap[2] + w
}

// stepperValue is a stepper's number as it is drawn, with its unit: as many decimal places as it has.
func stepperValue(b *addonapi.Block) string {
	v := 0.0
	if b.Value != nil {
		v = *b.Value
	}
	out := strconv.FormatFloat(v, 'f', -1, 64)
	if b.Unit != "" {
		out += " " + b.Unit
	}
	return out
}

// columnSize is children one under another in w.
func (l *sceneLayouter) columnSize(children []addonapi.Block, spacing string, w int) image.Point {
	gap := l.m.sceneGap(spacing)
	var out image.Point
	for i := range children {
		s := l.size(&children[i], w)
		out.X = max(out.X, s.X)
		out.Y += s.Y
		if i > 0 {
			out.Y += gap
		}
	}
	return out
}

// listItemHeight is a list item's height, padding included: tappable items are at least 48 px tall (and
// at least as tall as a chip) so spacing "none" or "small" still leaves room for a finger (#720).
func (l *sceneLayouter) listItemHeight(it *addonapi.Block, h, pad int) int {
	ih := h + 2*pad
	if it.ID != "" {
		ih = max(ih, l.m.chip, minTap)
	}
	return ih
}

// sectionHeight is a list's section: its heading, and its items with a rule between each two.
func (l *sceneLayouter) sectionHeight(s *addonapi.Section, pad, w int) int {
	h := 0
	if s.Heading != "" {
		h += lineH(l.face(addonapi.SizeSmall, true)) + max(pad, l.m.gap[1])
	}
	for i := range s.Items {
		h += l.listItemHeight(&s.Items[i], l.size(&s.Items[i], w).Y, pad) + 1
	}
	return h
}

// flexible is a row's child that gives up room when the row has too little: words, which wrap.
func flexible(b *addonapi.Block) bool {
	switch b.Type {
	case addonapi.BlockText, addonapi.BlockColumn, addonapi.BlockCard, addonapi.BlockList, addonapi.BlockImage:
		return true
	}
	return false
}

// rowWidths is how wide each of a row's children is in w, and how tall the row is: the children with no
// weight at their own width, giving room up from the words when there is too little; those with one
// sharing what is left by their weights.
func (l *sceneLayouter) rowWidths(b *addonapi.Block, w int) ([]int, int) {
	n := len(b.Children)
	widths := make([]int, n)
	if n == 0 {
		return widths, 0
	}
	room := w - l.m.sceneGap(b.Spacing)*(n-1)
	fixed, flex, weights := 0, 0, 0.0
	for i := range b.Children {
		c := &b.Children[i]
		if c.Weight > 0 {
			weights += c.Weight
			continue
		}
		widths[i] = l.size(c, max(room, 1)).X
		if flexible(c) {
			flex += widths[i]
		} else {
			fixed += widths[i]
		}
	}
	if over := fixed + flex - room; over > 0 && flex > 0 {
		// The words give up room: the ones that need no more than an even share keep theirs, and the
		// rest share what is left evenly, so a short word beside a long paragraph stays whole.
		left := max(room-fixed, 0)
		var wide []int
		for i := range b.Children {
			if c := &b.Children[i]; c.Weight == 0 && flexible(c) {
				wide = append(wide, i)
			}
		}
		for len(wide) > 0 {
			share := left / len(wide)
			kept := wide[:0]
			for _, i := range wide {
				if widths[i] <= share {
					left -= widths[i]
				} else {
					kept = append(kept, i)
				}
			}
			if len(kept) == len(wide) {
				for _, i := range kept {
					widths[i] = share
				}
				break
			}
			wide = kept
		}
		fixed, flex = room, 0
	} else if over > 0 {
		// Nothing to wrap: the buttons and chips give up room alike, their words cut to fit.
		n := 0
		for i := range b.Children {
			if c := &b.Children[i]; c.Weight == 0 && addonapi.Pressable(c.Type) {
				n++
			}
		}
		if n > 0 {
			cut := (over + n - 1) / n
			for i := range b.Children {
				if c := &b.Children[i]; c.Weight == 0 && addonapi.Pressable(c.Type) {
					widths[i] = max(widths[i]-cut, l.m.button)
				}
			}
		}
	}
	if weights > 0 {
		left := max(room-fixed-flex, 0)
		for i := range b.Children {
			if c := &b.Children[i]; c.Weight > 0 {
				widths[i] = int(float64(left) * c.Weight / weights)
			}
		}
	}
	h := 0
	for i := range b.Children {
		c := &b.Children[i]
		if c.Type == addonapi.BlockSpacer && c.Weight == 0 {
			continue
		}
		h = max(h, l.size(c, max(widths[i], 1)).Y)
	}
	return widths, h
}

// add is a box laid out.
//
// A block that does not fit whole in the room it was given (l.clip) is left out, words, buttons, chips,
// steppers and toggles alike, so nothing is drawn over the block below it or cut through its middle, and
// nothing half seen takes a finger. A picture, and a card's ground, are cut cleanly at the room's edge
// instead, as they can be.
func (l *sceneLayouter) add(box sceneBox) {
	box.list = l.list
	box.clip = l.clip
	if !box.r.In(l.clip) && !box.r.Empty() {
		surface := box.b != nil && (box.b.Type == addonapi.BlockImage || box.b.Type == addonapi.BlockCard) && box.tap == ""
		if !surface || !box.r.Overlaps(l.clip) {
			return
		}
	}
	l.out.boxes = append(l.out.boxes, box)
}

// within lays out what f lays out in r, inside the room it has so far: a column's, a row's or a card's
// blocks are held to it.
func (l *sceneLayouter) within(r image.Rectangle, f func()) {
	was := l.clip
	l.clip = l.clip.Intersect(r)
	f()
	l.clip = was
}

// place lays a block out in r.
func (l *sceneLayouter) place(b *addonapi.Block, r image.Rectangle) {
	m := l.m
	switch b.Type {
	case addonapi.BlockText:
		f := l.face(b.Size, b.Bold)
		l.add(sceneBox{b: b, r: r, lines: l.textLines(b, f, r.Dx()), face: f})
	case addonapi.BlockButton, addonapi.BlockChip:
		f := l.labelFace()
		label := ""
		if b.Label != "" {
			room := r.Dx() - 2*m.padX
			if b.Icon != "" {
				room -= m.icon + m.gap[1]
			}
			label = l.p.fit(f, b.Label, max(room, 1))
		}
		l.add(sceneBox{b: b, r: r, lines: []string{label}, face: f, tap: b.ID})
	case addonapi.BlockToggle:
		// Its label from the start and its switch at the end; a tap anywhere on it flips it.
		f := l.face(addonapi.SizeBody, false)
		label := l.p.fit(f, b.Label, max(r.Dx()-l.toggleW()-m.gap[2], 1))
		sw := min(l.toggleW(), r.Dx())
		h := min(m.chip, r.Dy())
		top := r.Min.Y + (r.Dy()-h)/2
		l.add(sceneBox{b: b, r: r, lines: []string{label}, face: f, tap: b.ID,
			label: image.Rect(r.Max.X-sw, top, r.Max.X, top+h)})
	case addonapi.BlockStepper:
		// Its label from the start, and its − number unit + at the end, − and + round buttons as tall
		// as the stepper (a button, or a chip for a small one) and as wide, so a finger finds them.
		f := l.face(addonapi.SizeBody, false)
		ctl := min(l.stepperControls(b), r.Dx())
		label := ""
		if room := r.Dx() - ctl - m.gap[2]; b.Label != "" && room >= l.p.width(f, "W…") {
			label = l.p.fit(f, b.Label, room) // no room for a letter of it: none, rather than a lone "…"
		}
		side := min(l.stepperSide(b), r.Dy())
		if full := l.stepperControls(b); full > r.Dx() {
			// Narrower than − number +: the buttons shrink (to two thirds of a button at the least, which a
			// small one, a chip's size, stays above more of) before they would overlap the number or each
			// other; past that the number gives up its room (cut with "…").
			least := min(side, min(m.button, r.Dy())*2/3)
			side = max(min(side, side-(full-r.Dx()+1)/2), least)
			side = min(side, r.Dx()/2)
		}
		top := r.Min.Y + (r.Dy()-side)/2
		plus := image.Rect(r.Max.X-side, top, r.Max.X, top+side)
		left := max(r.Max.X-ctl, r.Min.X)
		minus := image.Rect(left, top, min(left+side, plus.Min.X), top+side)
		l.add(sceneBox{b: b, r: r, lines: []string{label, stepperValue(b)}, face: f,
			label: image.Rect(minus.Max.X, r.Min.Y, plus.Min.X, r.Max.Y)})
		l.add(sceneBox{b: b, r: minus, tap: b.ID, step: -1})
		l.add(sceneBox{b: b, r: plus, tap: b.ID, step: 1})
	case addonapi.BlockDots:
		l.placeDots(b, r)
	case addonapi.BlockProgress:
		box := sceneBox{b: b, r: r, face: l.face(addonapi.SizeBody, false)}
		if b.Timer != "" {
			tw := l.p.width(box.face, "00:00")
			box.label = image.Rect(r.Max.X-tw, r.Min.Y, r.Max.X, r.Max.Y)
		}
		l.add(box)
	case addonapi.BlockDivider, addonapi.BlockSpacer:
		l.add(sceneBox{b: b, r: r})
	case addonapi.BlockImage:
		pic, src, ok := l.picOf(b)
		box := sceneBox{b: b, r: r, pic: pic}
		if ok && !pic.cover {
			box.r = containPart(image.Rect(0, 0, src.X, src.Y), r)
		}
		l.add(box)
	case addonapi.BlockCard:
		l.add(sceneBox{b: b, r: r})
		inner := image.Rect(r.Min.X+m.pad+m.stripe, r.Min.Y+m.pad, r.Max.X-m.pad, r.Max.Y-m.pad)
		l.within(inner, func() { l.placeColumn(b.Children, b.Spacing, inner) })
	case addonapi.BlockColumn:
		l.within(r, func() { l.placeColumn(b.Children, b.Spacing, r) })
	case addonapi.BlockRow:
		if lead := l.leadW(b); lead > 0 {
			// A list row's picture or icon, a small square at its start, and the rest after it.
			side := min(l.leadSide(b), r.Dy())
			sq := image.Rect(r.Min.X, r.Min.Y+(r.Dy()-side)/2, r.Min.X+side, r.Min.Y+(r.Dy()-side)/2+side)
			if thumb, ok := b.Thumb(); ok {
				t := &thumb
				pic, _, _ := l.picOf(t)
				l.add(sceneBox{b: t, r: sq, pic: pic, whole: true})
			} else {
				l.add(sceneBox{b: b, r: sq, lead: true})
			}
			r.Min.X += lead
		}
		l.within(r, func() { l.placeRow(b, r) })
	case addonapi.BlockList:
		l.placeList(b, r)
	}
}

// dotsH is how tall page dots are: a chip's height, so they sit in a row of chips without making it
// taller, and never under minTap.
func (l *sceneLayouter) dotsH() int { return max(l.m.chip, minTap) }

// placeDots lays page dots out in the middle of r, each in a place a finger finds (sceneMetrics.dot wide,
// dotsH tall): a tap on one lights it. With more dots than r has room for, it
// shows as many as fit, around the one lit, as the device's own page dots do, but never fewer than three
// then, so the lit dot always has a neighbor to tap on either side short of the ends; with room for fewer
// (or fewer than two when all fit), none, as one dot says nothing.
func (l *sceneLayouter) placeDots(b *addonapi.Block, r image.Rectangle) {
	each := l.m.dot
	n := min(b.Count, r.Dx()/each)
	if n < addonapi.MinDots || (n < b.Count && n < 3) || b.Value == nil {
		return
	}
	lit, _ := b.Dot(*b.Value)
	from := min(max(lit-n/2, 0), b.Count-n)
	h := min(r.Dy(), l.dotsH())
	top := r.Min.Y + (r.Dy()-h)/2
	x := r.Min.X + (r.Dx()-n*each)/2
	for i := from; i < from+n; i++ {
		l.add(sceneBox{b: b, r: image.Rect(x, top, x+each, top+h), tap: b.ID, step: i, dot: true})
		x += each
	}
}

// placeColumn lays children out one under another in r: each at its own height, but the ones with a
// weight (and a list, which has one of 1 unless it says otherwise) share what height is left by their
// weights. A button, a chip or an image keeps its own width; the rest take r's.
func (l *sceneLayouter) placeColumn(children []addonapi.Block, spacing string, r image.Rectangle) {
	gap := l.m.sceneGap(spacing)
	heights := make([]int, len(children))
	fixed, weights := 0, 0.0
	weightOf := func(c *addonapi.Block) float64 {
		if c.Weight > 0 {
			return c.Weight
		}
		if c.Type == addonapi.BlockList {
			return 1
		}
		return 0
	}
	for i := range children {
		c := &children[i]
		if wt := weightOf(c); wt > 0 {
			weights += wt
			continue
		}
		heights[i] = l.size(c, r.Dx()).Y
		fixed += heights[i]
	}
	fixed += gap * max(len(children)-1, 0)
	if over := fixed - r.Dy(); over > 0 && len(children) > 1 {
		// Too little room: the gaps narrow first, and then the pictures shrink (to a third at the
		// least), before a page's column scrolls or a card leaves anything out (add).
		n := len(children) - 1
		cut := min(gap, (over+n-1)/n)
		gap -= cut
		fixed -= cut * n
	}
	if over := fixed - r.Dy(); over > 0 {
		pics := 0
		for i := range children {
			if c := &children[i]; c.Type == addonapi.BlockImage && weightOf(c) == 0 {
				pics += heights[i]
			}
		}
		if pics > 0 {
			keep := max(pics-over, pics/3)
			for i := range children {
				if c := &children[i]; c.Type == addonapi.BlockImage && weightOf(c) == 0 {
					was := heights[i]
					heights[i] = was * keep / pics
					fixed -= was - heights[i]
				}
			}
		}
	}
	if fixed > r.Dy() && !l.card && l.list == 0 && len(l.out.lists) < maxSceneLists && !holdsList(children) {
		// On a page, a column with more than its room even so scrolls, as a list does: every control on
		// a page must stay where a finger can reach it. (A card, a glance, leaves out what does not fit.)
		l.scrollColumn(children, heights, gap, r)
		return
	}
	if weights > 0 {
		left := max(r.Dy()-fixed, 0)
		for i := range children {
			if wt := weightOf(&children[i]); wt > 0 {
				heights[i] = int(float64(left) * wt / weights)
			}
		}
	}
	l.stackColumn(children, heights, gap, r, r.Min.Y)
}

// stackColumn places children one under another in r's width from y, at heights, gap apart: a button,
// a chip or an image at its own width, the rest at r's.
func (l *sceneLayouter) stackColumn(children []addonapi.Block, heights []int, gap int, r image.Rectangle, y int) int {
	for i := range children {
		c := &children[i]
		box := image.Rect(r.Min.X, y, r.Max.X, y+heights[i])
		switch c.Type {
		case addonapi.BlockButton, addonapi.BlockChip:
			box.Max.X = r.Min.X + l.size(c, r.Dx()).X
		case addonapi.BlockImage:
			if c.Weight == 0 {
				w := l.size(c, r.Dx()).X
				box.Min.X = r.Min.X + (r.Dx()-w)/2
				box.Max.X = box.Min.X + w
			}
		}
		l.place(c, box)
		y += heights[i] + gap
	}
	return y
}

// scrollColumn lays a page's column with more than its room r out as a list is: its blocks at their own
// heights in a content of their own, seen through r and scrolled by the daemon (sceneLayout.lists), cut
// cleanly at r's edges, with a tap only on what is seen.
func (l *sceneLayouter) scrollColumn(children []addonapi.Block, heights []int, gap int, r image.Rectangle) {
	for i := range children {
		if heights[i] == 0 {
			heights[i] = l.size(&children[i], r.Dx()).Y // one with a weight, at its own height here
		}
	}
	l.out.lists = append(l.out.lists, sceneList{view: r.Intersect(l.clip)})
	// Its blocks keep clear of the thumb at its right edge (scrollHints), so the thumb is never drawn
	// over one, nor a finger meant for the thumb's place taken by one.
	inner := r
	inner.Max.X -= scrollGutter(l.p)
	for i := range children {
		if children[i].Type != addonapi.BlockImage {
			heights[i] = l.size(&children[i], inner.Dx()).Y
		}
	}
	was, wasClip := l.list, l.clip
	l.list, l.clip = len(l.out.lists), unbounded
	end := l.stackColumn(children, heights, gap, inner, 0)
	l.out.lists[l.list-1].content = max(end-gap, 0)
	l.list, l.clip = was, wasClip
}

// scrollGutter is the room a scrolling column leaves at its right edge for its thumb.
func scrollGutter(p *paint) int { return p.s(22) }

// holdsList is whether a list is among blocks, or in them: a column that holds one gives it the room
// left, and does not scroll itself.
func holdsList(blocks []addonapi.Block) bool {
	for i := range blocks {
		if blocks[i].Type == addonapi.BlockList || holdsList(blocks[i].Children) {
			return true
		}
	}
	return false
}

// placeRow lays a row's children out start to end in r, each at its width (rowWidths), centered top to
// bottom, but cards and columns, which take the row's height.
func (l *sceneLayouter) placeRow(b *addonapi.Block, r image.Rectangle) {
	widths, _ := l.rowWidths(b, r.Dx())
	gap := l.m.sceneGap(b.Spacing)
	x := r.Min.X
	for i := range b.Children {
		c := &b.Children[i]
		box := image.Rect(x, r.Min.Y, x+widths[i], r.Max.Y)
		if c.Type == addonapi.BlockToggle || c.Type == addonapi.BlockStepper {
			// Beside others in a row, a toggle's switch and a stepper's − number + stay by its label, at its
			// own width from the start of its share: spread to the end of a wide share, a switch stood
			// beside the next block and read as that block's.
			box.Max.X = min(box.Max.X, box.Min.X+l.size(c, max(widths[i], 1)).X)
		}
		switch c.Type {
		case addonapi.BlockCard, addonapi.BlockColumn, addonapi.BlockList:
		default:
			h := min(l.size(c, max(widths[i], 1)).Y, r.Dy())
			box.Min.Y = r.Min.Y + (r.Dy()-h)/2
			box.Max.Y = box.Min.Y + h
		}
		l.place(c, box)
		x += widths[i] + gap
	}
}

// placeList lays a list out: its view is r, and its content, each section's heading and its items with a
// rule between, is laid out from the view's top, to be scrolled by the daemon.
func (l *sceneLayouter) placeList(b *addonapi.Block, r image.Rectangle) {
	// A list in a column with too little room for it is seen only in the room it has, and scrolls.
	l.out.lists = append(l.out.lists, sceneList{view: r.Intersect(l.clip)})
	was, wasClip := l.list, l.clip
	l.list, l.clip = len(l.out.lists), unbounded
	defer func() { l.list, l.clip = was, wasClip }()
	m := l.m
	pad := m.sceneGap(b.Spacing)
	y := 0
	head := l.face(addonapi.SizeSmall, true)
	for si := range b.Sections {
		s := &b.Sections[si]
		if s.Heading != "" {
			hb := image.Rect(r.Min.X, y, r.Max.X, y+lineH(head))
			l.add(sceneBox{b: b, r: hb, lines: []string{l.p.fit(head, upper(s.Heading), r.Dx())}, face: head, head: true, headColor: s.Color})
			y = hb.Max.Y + max(pad, m.gap[1])
		}
		for i := range s.Items {
			it := &s.Items[i]
			h := l.size(it, r.Dx()).Y
			ih := l.listItemHeight(it, h, pad)
			ib := image.Rect(r.Min.X, y, r.Max.X, y+ih)
			top := y + (ih-h)/2
			whole := image.Rect(r.Min.X, top, r.Max.X, top+h)
			if it.ID != "" {
				// Taken by a finger only while the item is shown, as its blocks are (shown).
				l.add(sceneBox{b: it, r: ib, tap: it.ID, item: true, in: whole})
			}
			n := len(l.out.boxes)
			l.place(it, whole)
			// What the item holds is in the list's content as it is, and is shown as the item is: all of it
			// or none, so a row's words never show without its picture or icon.
			for j := n; j < len(l.out.boxes); j++ {
				l.out.boxes[j].list = l.list
				l.out.boxes[j].in = whole
			}
			y = ib.Max.Y
			l.add(sceneBox{b: b, r: image.Rect(r.Min.X, y, r.Max.X, y+1), rule: true})
			y++
		}
	}
	l.out.lists[l.list-1].content = y
}

// maxScroll is how far list i (from 0) can scroll.
func (s *sceneLayout) maxScroll(i int) int {
	if i < 0 || i >= len(s.lists) {
		return 0
	}
	return max(s.lists[i].content-s.lists[i].view.Dy(), 0)
}

// at is box i's place on the screen, the whole scene moved by off and its lists scrolled as scrolls says,
// and the part of it that can be seen: a box in a list is cut to the list's view.
func (s *sceneLayout) at(i int, scrolls []int, off image.Point) (image.Rectangle, image.Rectangle) {
	b := s.boxes[i]
	if b.list == 0 {
		r := b.r.Add(off)
		return r, r
	}
	lv := s.lists[b.list-1].view.Add(off)
	by := 0
	if b.list-1 < len(scrolls) {
		by = min(max(scrolls[b.list-1], 0), s.maxScroll(b.list-1))
	}
	r := b.r.Add(image.Pt(off.X, lv.Min.Y-by))
	return r, r.Intersect(lv)
}

// shown is at, but nothing seen of a block in a list or a scrolling column that is only partly in its
// view: words, a button, a chip, a stepper, a toggle, and a list row's icon or picture is drawn, and takes
// a finger, only whole, so a scroll leaves no sliver of a line or a glyph at the view's edge; a picture of
// its own, the rule between items and an item's whole are cut at the edge, a picture only while a third
// of it is seen.
func (s *sceneLayout) shown(i int, scrolls []int, off image.Point) (image.Rectangle, image.Rectangle) {
	r, seen := s.at(i, scrolls, off)
	b := s.boxes[i]
	if b.list == 0 || b.rule || seen.Empty() {
		return r, seen
	}
	view := s.lists[b.list-1].view.Add(off)
	if !b.in.Empty() {
		// A list item's block, or the item itself: shown when its whole item is (or the item is taller
		// than the view, and so never whole in it), cut only by the view's own edge then.
		in := b.in.Add(r.Min.Sub(b.r.Min))
		if in.In(view) || in.Dy() >= view.Dy() {
			return r, seen
		}
		return r, image.Rectangle{}
	}
	if seen == r || r.Dy() >= view.Dy() {
		return r, seen // whole, or taller than the view and so never whole in it: seen cut rather than never
	}
	if b.b != nil && b.b.Type == addonapi.BlockImage && !b.whole && seen.Dy()*3 >= r.Dy() {
		return r, seen
	}
	return r, image.Rectangle{}
}

// tapAt is the id a tap at pt sends, if it is on something that can be tapped: the innermost, so a button
// in a list's item is the button's, and anywhere else on the item the item's.
func (s *sceneLayout) tapAt(pt image.Point, slop int, scrolls []int, off image.Point) string {
	id, _, _ := s.tapStepAt(pt, slop, scrolls, off)
	return id
}

// tapStepAt is tapAt, and for a stepper's − or + which it is (-1, 1), for a page dot its number (from 0),
// 0 for anything else, and the block.
func (s *sceneLayout) tapStepAt(pt image.Point, slop int, scrolls []int, off image.Point) (string, int, *addonapi.Block) {
	for i := len(s.boxes) - 1; i >= 0; i-- {
		if s.boxes[i].tap == "" {
			continue
		}
		if s.boxes[i].item && s.boxes[i].b != nil && s.boxes[i].b.Type == addonapi.BlockDots {
			// Page dots that are a list's item are tapped on their dots only: the rest of the row is no
			// dot, and would be taken for the first.
			continue
		}
		_, seen := s.shown(i, scrolls, off)
		if seen.Empty() {
			continue
		}
		reach := seen.Inset(-slop)
		if s.boxes[i].dot {
			// Page dots touch, with no gap between them: a dot takes the slop only on a side with no dot
			// of its own block beside it, so a tap near the edge between two is the dot it is on, not the
			// later one found first.
			if i > 0 && s.boxes[i-1].dot && s.boxes[i-1].b == s.boxes[i].b {
				reach.Min.X = seen.Min.X
			}
			if i+1 < len(s.boxes) && s.boxes[i+1].dot && s.boxes[i+1].b == s.boxes[i].b {
				reach.Max.X = seen.Max.X
			}
		}
		if l := s.boxes[i].list; l > 0 {
			if s.boxes[i].step == 0 && !s.boxes[i].dot && seen.Dy() >= minTap {
				reach.Min.Y, reach.Max.Y = seen.Min.Y, seen.Max.Y
			}
			reach = reach.Intersect(s.lists[l-1].view.Add(off))
		}
		if pt.In(reach) {
			return s.boxes[i].tap, s.boxes[i].step, s.boxes[i].b
		}
	}
	return "", 0, nil
}

// listAt is the list a finger at pt is on, or the first when it is on none; -1 with no list.
func (s *sceneLayout) listAt(pt image.Point, off image.Point) int {
	for i, l := range s.lists {
		if pt.In(l.view.Add(off)) {
			return i
		}
	}
	if len(s.lists) > 0 {
		return 0
	}
	return -1
}

// scenePalette is what a scene is drawn in: the theme's, or the night clock's dim one.
type scenePalette struct {
	ground, text, dim, accent, rules, onAccent color.RGBA
	surface                                    func(int) color.RGBA
}

// themePalette is the theme in force.
func themePalette() scenePalette {
	return scenePalette{ground: walnut, text: cream, dim: dim, accent: amber, rules: ember, onAccent: onAccent(), surface: surface}
}

// sectionHues are the six named colors a list section's heading may ask for (addonapi.SectionColors),
// the same hues the calendar uses (calendarColors).
var sectionHues = map[string]color.RGBA{
	"amber":  {224, 164, 72, 255},
	"sky":    {88, 160, 214, 255},
	"green":  {118, 186, 112, 255},
	"rose":   {214, 108, 112, 255},
	"violet": {168, 128, 210, 255},
	"teal":   {92, 190, 178, 255},
}

// sectionColor is the ink for a list section's heading: the theme's accent when none is named, its dim
// for "dim", or the named hue moved toward white or black only as far as it needs to read at 4.5:1 on
// the theme's ground.
func (pal scenePalette) sectionColor(name string) color.RGBA {
	if name == "dim" {
		return pal.dim
	}
	c, ok := sectionHues[name]
	if !ok {
		return pal.accent
	}
	if colorContrast(c, pal.ground) >= 4.5 {
		return c
	}
	toward := color.RGBA{255, 255, 255, 255}
	if colorContrast(color.RGBA{0, 0, 0, 255}, pal.ground) > colorContrast(toward, pal.ground) {
		toward = color.RGBA{0, 0, 0, 255}
	}
	const steps = 40
	for step := 1; step <= steps; step++ {
		if try := lerp(c, toward, float64(step)/steps); colorContrast(try, pal.ground) >= 4.5 {
			return try
		}
	}
	return toward
}

// sceneTimers answers one of the add-on's timers by its id: how much is left of how much.
type sceneTimers func(id string) (left, total time.Duration, ok bool)

// scenePics answers an image's pixels at the size it is drawn, or nil while they are not ready.
type scenePics func(p scenePic, w, h int) *image.RGBA

// drawScene draws a laid-out scene moved by off: each box in turn, a list's cut to its view and scrolled
// by scrolls.
func (p *paint) drawScene(s *sceneLayout, scrolls []int, off image.Point, pal scenePalette, timers sceneTimers, pics scenePics) {
	m := p.sceneMetrics()
	screen := p.dst
	defer func() { p.dst = screen }()
	// Nothing of a scene is drawn outside its room: what does not fit is cut at its edge, never drawn
	// over the name bar, the way out or the device's own parts of the screen.
	room := s.room.Add(off).Intersect(screen.Rect)
	var bgImg *image.RGBA
	if s.canvas && s.bg.key != "" && pics != nil && !room.Empty() {
		bgImg = pics(s.bg, room.Dx(), room.Dy())
		if bgImg != nil {
			draw.Draw(screen, room, bgImg, bgImg.Rect.Min, draw.Over)
		}
	}
	var clip image.RGBA
	for i := range s.boxes {
		r, seen := s.shown(i, scrolls, off)
		if seen.Empty() {
			continue
		}
		view := room
		if c := s.boxes[i].clip; s.boxes[i].list == 0 && !c.Empty() {
			view = view.Intersect(c.Add(off))
		}
		if l := s.boxes[i].list; l > 0 {
			// Drawn on the screen as seen through the list's view: nothing of it past the view's edges.
			view = s.lists[l-1].view.Add(off).Intersect(room)
		}
		if view.Empty() || !seen.Overlaps(view) {
			continue
		}
		clip = *screen
		clip.Rect = view
		clip.Pix = screen.Pix[screen.PixOffset(view.Min.X, view.Min.Y):]
		p.dst = &clip
		p.drawBox(&s.boxes[i], r, room, s.font, m, pal, timers, pics, bgImg)
	}
	p.dst = screen
	// A list with more than its view holds says so: its edges fade, and a thumb says where the view is.
	for i, l := range s.lists {
		most := s.maxScroll(i)
		if most == 0 {
			continue
		}
		by := 0
		if i < len(scrolls) {
			by = min(max(scrolls[i], 0), most)
		}
		view := l.view.Add(off)
		if c := s.thumbClear; !c.Empty() && c.Max.X > view.Max.X-p.s(24) && c.Min.X < view.Max.X && view.Min.Y < c.Max.Y && c.Max.Y < view.Max.Y {
			view.Min.Y = c.Max.Y
		}
		p.scrollHints(view, by, most, pal.ground)
	}
}

// drawBox draws one box at r.
func (p *paint) drawBox(box *sceneBox, r, room image.Rectangle, fk fontKey, m sceneMetrics, pal scenePalette, timers sceneTimers, pics scenePics, bgImg *image.RGBA) {
	if box.hit {
		return
	}
	b := box.b
	// Its parts' places (a timer's time, a stepper's number, a toggle's switch) moved as the box was, as
	// a list or a scrolling column moves it.
	lbl := box.label.Add(r.Min.Sub(box.r.Min))
	switch {
	case box.rule:
		for x := r.Min.X; x < r.Max.X; x++ {
			p.blendAt(x, r.Min.Y, pal.rules, 0.8)
		}
		return
	case box.head:
		p.text(box.face, box.lines[0], r.Min.X, r.Min.Y+box.face.Metrics().Ascent.Ceil(), pal.sectionColor(box.headColor))
		return
	case box.item:
		return // the item's own blocks are drawn as they come
	case box.lead:
		// A list row's icon, in the theme's accent; one this build has no glyph for is drawn as nothing.
		if addonHasIcon(b.Icon) {
			side := min(r.Dx(), r.Dy())
			c := image.Pt(r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()/2)
			p.mdiIconIn(b.Icon, image.Rect(c.X-side/2, c.Y-side/2, c.X+side/2, c.Y+side/2), p.unscaled(side), pal.accent)
		}
		return
	}
	switch b.Type {
	case addonapi.BlockText:
		if box.canvasText {
			p.drawCanvasText(box, r, room, pal, bgImg)
			return
		}
		col := pal.text
		if b.Size == addonapi.SizeSmall {
			col = pal.dim
		}
		lh, asc := lineH(box.face), box.face.Metrics().Ascent.Ceil()
		for i, ln := range box.lines {
			w := p.width(box.face, ln)
			x := r.Min.X
			switch b.Align {
			case "center":
				x += (r.Dx() - w) / 2
			case "end":
				x = r.Max.X - w
			}
			p.text(box.face, ln, x, r.Min.Y+i*lh+asc, col)
		}
	case addonapi.BlockToggle:
		f := box.face
		base := r.Min.Y + r.Dy()/2 + (f.Metrics().Ascent.Ceil()-f.Metrics().Descent.Ceil())/2
		p.text(f, box.lines[0], r.Min.X, base, pal.text)
		// The switch: a track, filled with the accent when on, and its knob at the end it is at.
		sw := lbl
		rad := float64(sw.Dy()) / 2
		knob := sw.Dy() - 2*max(sw.Dy()/10, 2)
		pad := (sw.Dy() - knob) / 2
		kx := sw.Min.X + pad
		if b.On {
			p.roundFill(sw, rad, shift(pal.accent, 10), shift(pal.accent, -10))
			kx = sw.Max.X - pad - knob
		} else {
			p.roundFill(sw, rad, pal.surface(4), pal.surface(4))
			p.roundStroke(sw, rad, 1, pal.rules)
		}
		ink := pal.text
		if b.On {
			ink = pal.onAccent
		}
		p.aaDisc(float64(kx)+float64(knob)/2, float64(sw.Min.Y)+float64(sw.Dy())/2, float64(knob)/2, ink)
	case addonapi.BlockStepper:
		if box.step == 0 {
			// Its label at the start, its number between − and +.
			f := box.face
			base := r.Min.Y + r.Dy()/2 + (f.Metrics().Ascent.Ceil()-f.Metrics().Descent.Ceil())/2
			if box.lines[0] != "" {
				p.text(f, box.lines[0], r.Min.X, base, pal.text)
			}
			if fk == (fontKey{}) {
				fk = p.faceKey()
			}
			bold := sceneFace(fk, m.text[1], true)
			v := p.fit(bold, box.lines[1], max(lbl.Dx(), 1))
			p.text(bold, v, lbl.Min.X+(lbl.Dx()-p.width(bold, v))/2, base, pal.text)
			return
		}
		// − or +, a round button, drawn faint where it would go past the range.
		end := (box.step < 0 && b.Value != nil && b.Min != nil && *b.Value <= *b.Min) ||
			(box.step > 0 && b.Value != nil && b.Max != nil && *b.Value >= *b.Max)
		rad := float64(r.Dy()) / 2
		ink := pal.text
		if end {
			p.roundFill(r, rad, pal.surface(2), pal.surface(2))
			p.roundStroke(r, rad, 1, pal.rules)
			ink = pal.dim
		} else {
			p.roundFill(r, rad, shift(pal.surface(5), 4), pal.surface(3))
			p.roundStroke(r, rad, 1, lerp(pal.rules, pal.surface(5), 0.3))
		}
		cx, cy := float64(r.Min.X)+float64(r.Dx())/2, float64(r.Min.Y)+float64(r.Dy())/2
		arm, pen := float64(r.Dy())*0.2, max(float64(r.Dy())/16, 2)
		p.aaLine(cx-arm, cy, cx+arm, cy, pen, ink)
		if box.step > 0 {
			p.aaLine(cx, cy-arm, cx, cy+arm, pen, ink)
		}
	case addonapi.BlockDots:
		// A dot in the middle of its place, the lit one larger and in the accent, the others small and
		// faint: which page is up reads by its size as well as by the theme's colors.
		rad, ink := m.dotR[0], lerp(pal.dim, pal.text, 0.3)
		if b.Value != nil && float64(box.step) == *b.Value {
			rad, ink = m.dotR[1], pal.accent
		}
		p.aaDisc(float64(r.Min.X)+float64(r.Dx())/2, float64(r.Min.Y)+float64(r.Dy())/2, float64(rad), ink)
	case addonapi.BlockButton, addonapi.BlockChip:
		rad := float64(r.Dy()) / 2
		ink := pal.text
		if b.Type == addonapi.BlockButton {
			p.roundFill(r, rad, shift(pal.surface(5), 4), pal.surface(3))
			p.roundStroke(r, rad, 1, lerp(pal.rules, pal.surface(5), 0.3))
		} else if b.Selected {
			p.roundFill(r, rad, shift(pal.accent, 10), shift(pal.accent, -10))
			ink = pal.onAccent
		} else {
			p.roundFill(r, rad, pal.surface(2), pal.surface(2))
			p.roundStroke(r, rad, 1, pal.rules)
		}
		label := ""
		if len(box.lines) > 0 {
			label = box.lines[0]
		}
		x := pressStart(r, m, b.Icon != "", p.width(box.face, label), label != b.Label)
		if b.Icon != "" {
			p.mdiIconIn(b.Icon, image.Rect(x, r.Min.Y, x+m.icon, r.Max.Y), p.unscaled(m.icon), ink)
			x += m.icon + m.gap[1]
		}
		if label != "" {
			mid := r.Min.Y + r.Dy()/2
			base := mid + (box.face.Metrics().Ascent.Ceil()-box.face.Metrics().Descent.Ceil())/2
			p.text(box.face, label, x, base, ink)
		}
	case addonapi.BlockProgress:
		v := 0.0
		bar := r
		if b.Value != nil {
			v = *b.Value
		}
		if b.Timer != "" {
			bar.Max.X = lbl.Min.X - m.gap[2]
			if left, total, ok := timers.get(b.Timer); ok {
				if total > 0 {
					v = float64(left) / float64(total)
				}
				// Its time at the end; past an hour it is longer than the room kept for it, and the bar
				// gives up what it needs.
				t := sceneTime(left)
				x := lbl.Max.X - p.width(box.face, t)
				bar.Max.X = min(bar.Max.X, x-m.gap[2])
				p.text(box.face, t, x, r.Min.Y+r.Dy()/2+box.face.Metrics().Ascent.Ceil()/2-p.s(2), pal.text)
			}
		}
		mid := (bar.Min.Y + bar.Max.Y) / 2
		track := image.Rect(bar.Min.X, mid-m.bar/2, bar.Max.X, mid-m.bar/2+m.bar)
		rad := float64(m.bar) / 2
		p.roundFill(track, rad, pal.surface(4), pal.surface(4))
		if fill := int(float64(track.Dx()) * max(0, min(1, v))); fill > m.bar {
			f := track
			f.Max.X = f.Min.X + fill
			p.roundFill(f, rad, pal.accent, pal.accent)
		}
	case addonapi.BlockDivider:
		mid := (r.Min.Y + r.Max.Y) / 2
		for x := r.Min.X; x < r.Max.X; x++ {
			p.blendAt(x, mid, pal.rules, 1)
		}
	case addonapi.BlockImage:
		rad := float64(p.s(12))
		if box.pic.key == "" || pics == nil {
			p.roundFill(r, rad, pal.surface(2), pal.surface(2))
			return
		}
		img := pics(box.pic, r.Dx(), r.Dy())
		if img == nil {
			p.roundFill(r, rad, pal.surface(2), pal.surface(2))
			return
		}
		draw.Draw(p.dst, r, img, img.Rect.Min, draw.Over)
	case addonapi.BlockCard:
		rad := float64(p.s(18))
		p.cardTwo(r, rad, pal.surface(2), pal.surface(1))
		col := pal.rules
		switch b.Accent {
		case "accent":
			col = pal.accent
		case "dim":
			col = pal.dim
		case "":
			return
		}
		stripe := image.Rect(r.Min.X+m.pad/2, r.Min.Y+m.pad, r.Min.X+m.pad/2+m.stripe, r.Max.Y-m.pad)
		p.roundFill(stripe, float64(m.stripe)/2, col, col)
	}
}

// get is the timer's time left and its length, with no timers known as none.
func (t sceneTimers) get(id string) (time.Duration, time.Duration, bool) {
	if t == nil {
		return 0, 0, false
	}
	return t(id)
}

// sceneTime is a countdown's time: m:ss, or h:mm:ss past an hour.
func sceneTime(d time.Duration) string {
	s := int(max(d, 0).Round(time.Second) / time.Second)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// unscaled is a size already scaled to the screen as mdiIconIn takes it, which scales it again.
func (p *paint) unscaled(px int) int {
	if p.sDen == 0 || p.sNum == p.sDen {
		return px
	}
	return px * p.sDen / p.sNum
}

// addonInitials is an add-on's mark on its tile and its name bar when its catalog entry gives it no icon:
// up to two capitals of its name. Never an icon the add-on chooses: a picture it picked could pass for one
// of the device's own. The icon there is, is the catalog reviewer's (catalog.Version.Icon).
func addonInitials(name string) string {
	out := ""
	for _, w := range strings.FieldsFunc(name, func(r rune) bool { return r == ' ' || r == '-' || r == '_' }) {
		if r, _ := utf8.DecodeRuneInString(w); r != utf8.RuneError && utf8.RuneLen(r) > 0 && utf8.RuneCountInString(out) < 2 {
			out += upper(string(r))
		}
	}
	if out == "" {
		out = "?"
	}
	return out
}

// addonMark draws an add-on's mark in a disc of the accent, centered on cx, cy: the icon its catalog entry
// gives it, or without one (or one this build has no glyph for) its initials.
func (p *paint) addonMark(name, icon string, cx, cy, rad int, pal scenePalette, f font.Face) {
	p.aaDisc(float64(cx), float64(cy), float64(rad), pal.accent)
	if addonHasIcon(icon) {
		side := rad * 13 / 10
		p.mdiIconIn(icon, image.Rect(cx-side/2, cy-side/2, cx+side/2, cy+side/2), p.unscaled(side), pal.onAccent)
		return
	}
	in := addonInitials(name)
	w := p.width(f, in)
	asc := f.Metrics().Ascent.Ceil() - f.Metrics().Descent.Ceil()
	p.text(f, in, cx-w/2, cy+asc/2, pal.onAccent)
}

// addonHasIcon is whether icon is one to draw as an add-on's mark: one the catalog gave it (a check made
// again here, as the catalog was), with a glyph in this build's font.
func addonHasIcon(icon string) bool {
	if !strings.HasPrefix(icon, "mdi:") {
		return false
	}
	_, ok := mdi.Rune(icon)
	return ok
}

// addonPicKey is an image as it is kept: its bytes' key, which begins with its add-on's id
// (serve.imageKey), at a size, filled or fitted.
type addonPicKey struct {
	key   string
	w, h  int
	cover bool
}

// addonPicSlot is an image block as it is drawn: its add-on, its id and its size.
type addonPicSlot struct {
	addon, id string
	w, h      int
}

// addonPicsShown is how many blocks' last pictures are held at most; past it they are all let go, and
// each is held again as it is next drawn.
const addonPicsShown = 64

// addon is the add-on whose image it is.
func (k addonPicKey) addon() string {
	id, _, _ := strings.Cut(k.key, "/")
	return id
}

// addonPictures keeps add-ons' images decoded and scaled to the size they are drawn at, made one at a
// time on a goroutine of their own: a frame draws what is kept, and never waits for one. What is kept is
// held to addonPicsBytes all together, the least recently drawn going first; an add-on's own 8 MB is
// the server's to hold (its bytes), this is the screen's copy of what it shows. Each add-on's pictures
// are its own (their keys begin with its id), go when it does (drop), and are made at most
// addonPicBurst at once and addonPicsPerSecond a second after that, so an add-on that keeps changing
// its pictures cannot keep a core decoding.
type addonPictures struct {
	mu      sync.Mutex
	kept    map[addonPicKey]*addonPic
	bytes   int
	asked   map[addonPicKey]bool
	failed  map[addonPicKey]time.Time
	budgets map[string]*addonPicBudget // by add-on
	// shown is the picture each image block with an id showed last, by add-on, id and size: drawn in
	// its place while the next one is made, so an add-on that changes a block's picture faster than
	// pictures are made, or more of them than are kept, never has the block blink empty between them
	// (a flashing screen). Never another add-on's, and gone with the add-on.
	shown   map[addonPicSlot]*image.RGBA
	later   *time.Timer // a frame drawn when a picture held back may be made
	work    chan addonPicJob
	changed func() // a picture is ready: draw again
	// scale decodes and scales one picture; nil uses scaledPicture.
	scale func(data []byte, w, h int, cover bool) (*image.RGBA, error)
}

type addonPic struct {
	img  *image.RGBA
	used time.Time
}

type addonPicJob struct {
	k    addonPicKey
	data []byte
}

// addonPicBudget is how many pictures an add-on may have made now: up to addonPicBurst, one more every
// second / addonPicsPerSecond.
type addonPicBudget struct {
	left float64
	at   time.Time
}

const (
	// addonPicsBytes is the most the screen keeps of add-ons' images, decoded and scaled: two pages'
	// worth of photos on a Show 8.
	addonPicsBytes = 12 << 20
	// addonPicRetry is how long an image that would not decode is left before it is tried again, and
	// addonPicsFailed how many of those are remembered, the oldest forgotten first.
	addonPicRetry   = time.Minute
	addonPicsFailed = 256
	// addonPicBurst and addonPicsPerSecond bound an add-on's decoding: that many pictures at once (a
	// page of thumbnails), then that many a second. One that waits is asked for again by the frame drawn
	// when it may be made.
	addonPicBurst      = 8
	addonPicsPerSecond = 2
)

// addonPics are the screen's add-on images.
var addonPics = &addonPictures{}

// picture is the image at w by h, if it is ready; otherwise it is made, and meanwhile the picture the
// same block showed last, if it has an id and showed one at this size, or nil.
func (a *addonPictures) picture(p scenePic, w, h int) *image.RGBA {
	if p.key == "" || w <= 0 || h <= 0 {
		return nil
	}
	k := addonPicKey{p.key, w, h, p.cover}
	slot := addonPicSlot{k.addon(), p.slot, w, h}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.work == nil {
		a.kept, a.asked, a.failed = map[addonPicKey]*addonPic{}, map[addonPicKey]bool{}, map[addonPicKey]time.Time{}
		a.budgets, a.shown = map[string]*addonPicBudget{}, map[addonPicSlot]*image.RGBA{}
		a.work = make(chan addonPicJob, 32)
		go a.worker()
	}
	if pic, ok := a.kept[k]; ok {
		pic.used = time.Now()
		if p.slot != "" {
			delete(a.shown, slot)
			if len(a.shown) >= addonPicsShown || a.shownBytes()+len(pic.img.Pix) > addonPicsBytes {
				// Held to a count and to the bytes kept for pictures, so an add-on cycling through
				// many blocks cannot hold more of the daemon's memory here than the cache itself.
				clear(a.shown)
			}
			a.shown[slot] = pic.img
		}
		return pic.img
	}
	a.makeLocked(k, p.data)
	if p.slot == "" {
		return nil
	}
	return a.shown[slot]
}

// shownBytes is how much the pictures held in shown take. The caller holds a.mu.
func (a *addonPictures) shownBytes() int {
	n := 0
	for _, img := range a.shown {
		n += len(img.Pix)
	}
	return n
}

// makeLocked has the picture made, unless it is on its way, would not decode a moment ago, or its
// add-on has made as many as it may for now. a.mu is held.
func (a *addonPictures) makeLocked(k addonPicKey, data []byte) {
	if a.asked[k] {
		return
	}
	if at, ok := a.failed[k]; ok {
		if time.Since(at) < addonPicRetry {
			return
		}
		delete(a.failed, k)
	}
	if !a.takeLocked(k.addon()) {
		return
	}
	select {
	case a.work <- addonPicJob{k, data}:
		a.asked[k] = true
	default: // asked for again by the next frame, and not counted
		a.budgets[k.addon()].left++
	}
}

// takeLocked spends one of the add-on's pictures to make, and says whether there was one; with none
// left, a frame is drawn when there is. a.mu is held.
func (a *addonPictures) takeLocked(id string) bool {
	now := time.Now()
	b := a.budgets[id]
	if b == nil {
		b = &addonPicBudget{left: addonPicBurst, at: now}
		a.budgets[id] = b
	}
	b.left = min(addonPicBurst, b.left+now.Sub(b.at).Seconds()*addonPicsPerSecond)
	b.at = now
	if b.left >= 1 {
		b.left--
		return true
	}
	if a.later == nil && a.changed != nil {
		changed := a.changed
		a.later = time.AfterFunc(time.Duration((1-b.left)/addonPicsPerSecond*float64(time.Second)), func() {
			a.mu.Lock()
			a.later = nil
			a.mu.Unlock()
			changed()
		})
	}
	return false
}

// drop lets go of everything of the add-on's: its pictures, those on their way (which are not kept when
// they are made), and those that would not decode.
func (a *addonPictures) drop(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, p := range a.kept {
		if k.addon() == id {
			a.bytes -= len(p.img.Pix)
			delete(a.kept, k)
		}
	}
	for k := range a.asked {
		if k.addon() == id {
			delete(a.asked, k)
		}
	}
	for k := range a.failed {
		if k.addon() == id {
			delete(a.failed, k)
		}
	}
	for k := range a.shown {
		if k.addon == id {
			delete(a.shown, k)
		}
	}
	delete(a.budgets, id)
}

// failLocked notes a picture that would not decode, forgetting those whose time is up and, past
// addonPicsFailed, the oldest. a.mu is held.
func (a *addonPictures) failLocked(k addonPicKey) {
	if len(a.failed) >= addonPicsFailed {
		for x, at := range a.failed {
			if time.Since(at) >= addonPicRetry {
				delete(a.failed, x)
			}
		}
		for len(a.failed) >= addonPicsFailed {
			var oldest addonPicKey
			var first time.Time
			for x, at := range a.failed {
				if first.IsZero() || at.Before(first) {
					oldest, first = x, at
				}
			}
			delete(a.failed, oldest)
		}
	}
	a.failed[k] = time.Now()
}

func (a *addonPictures) worker() {
	for j := range a.work {
		a.mu.Lock()
		scale := a.scale
		a.mu.Unlock()
		if scale == nil {
			scale = scaledPicture
		}
		img, err := scale(j.data, j.k.w, j.k.h, j.k.cover)
		a.mu.Lock()
		if !a.asked[j.k] {
			a.mu.Unlock()
			continue // its add-on went meanwhile (drop)
		}
		delete(a.asked, j.k)
		if err != nil {
			a.failLocked(j.k)
			a.mu.Unlock()
			continue
		}
		a.kept[j.k] = &addonPic{img: img, used: time.Now()}
		a.bytes += len(img.Pix)
		for a.bytes > addonPicsBytes && len(a.kept) > 1 {
			var oldest addonPicKey
			var at time.Time
			for k, p := range a.kept {
				if k != j.k && (at.IsZero() || p.used.Before(at)) {
					oldest, at = k, p.used
				}
			}
			a.bytes -= len(a.kept[oldest].img.Pix)
			delete(a.kept, oldest)
		}
		changed := a.changed
		a.mu.Unlock()
		if changed != nil {
			changed()
		}
	}
}

// errPictureSize is an image whose pixels are not what its header said, past the API's limits.
var errPictureSize = errors.New("an add-on's image is larger than its header said")

// scaledPicture decodes an add-on's image and scales it to w by h: all of it, its shape kept, or filling
// it and cut at the edges (cover). Its header is held to the API's limits before anything is decoded,
// and its pixels to what the header said.
func scaledPicture(data []byte, w, h int, cover bool) (*image.RGBA, error) {
	if err := addonapi.ImageBytes(data); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if err := addonapi.ImageSize(src.Bounds().Dx(), src.Bounds().Dy()); err != nil {
		return nil, fmt.Errorf("%w: %w", errPictureSize, err)
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	sr := src.Bounds()
	if cover {
		sr = coverPart(sr, out.Rect)
	}
	picscale.CatmullRom.Scale(out, out.Rect, src, sr, draw.Src)
	return out, nil
}

// containPart is the part of dst that src fills scaled to fit inside it, its shape kept, in the middle.
func containPart(src, dst image.Rectangle) image.Rectangle {
	w, h := dst.Dx(), src.Dy()*dst.Dx()/max(src.Dx(), 1)
	if h > dst.Dy() {
		w, h = src.Dx()*dst.Dy()/max(src.Dy(), 1), dst.Dy()
	}
	x, y := dst.Min.X+(dst.Dx()-w)/2, dst.Min.Y+(dst.Dy()-h)/2
	return image.Rect(x, y, x+max(w, 1), y+max(h, 1))
}

// coverPart is the middle of src with dst's shape: what fills dst, cut at the edges.
func coverPart(src, dst image.Rectangle) image.Rectangle {
	sw, sh, dw, dh := src.Dx(), src.Dy(), dst.Dx(), dst.Dy()
	if sw <= 0 || sh <= 0 || dw <= 0 || dh <= 0 {
		return src
	}
	if sw*dh > sh*dw {
		w := max(1, sh*dw/dh)
		x := src.Min.X + (sw-w)/2
		return image.Rect(x, src.Min.Y, x+w, src.Max.Y)
	}
	hh := max(1, sw*dh/dw)
	y := src.Min.Y + (sh-hh)/2
	return image.Rect(src.Min.X, y, src.Max.X, y+hh)
}

// picturesNow decodes an image at once, for the fake daemon's PNG and the previews, where nothing waits
// on a frame.
func picturesNow(p scenePic, w, h int) *image.RGBA {
	img, err := scaledPicture(p.data, w, h, p.cover)
	if err != nil {
		return nil
	}
	return img
}
