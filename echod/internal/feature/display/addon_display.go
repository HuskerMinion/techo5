//go:build !dot

package display

import (
	"image"
	"image/color"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	"github.com/HuskerMinion/techo5/echod/internal/lib/keepawake"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"golang.org/x/image/font"
)

// The add-on screen's part the Show and the Spot share (addon_screen.go, addon_screen_spot.go): what is
// kept between frames, what the host is told and when, and the name bar over a page.

// addonUI is the add-on screen between frames, under d.mu.
type addonUI struct {
	page   string    // the add-on whose page is up, "" for none
	name   string    // its name, for its name bar
	opened time.Time // when it was opened, to tell a page put up during a voice turn from one already up
	// voiced is the page having been put up by its add-on (screen.open, screen.hold) while a turn was
	// under way or its answer was still up: in answer to somebody, so the turns after it (a follow-up
	// question about it, above all) draw over it too, until it is put away. A page opened by hand waits
	// behind the next turn.
	voiced bool
	// keeps is the page being of an add-on somebody goes on talking to (listen.longer): every turn is laid
	// over it, however it was opened and however long after the last, so that asking for the next step of
	// a recipe never covers the recipe. An answer's page still gives way to a new request.
	keeps bool
	// answer is the page having been opened for an answer (screen.open after answer.entities): during a
	// turn it has the screen to itself, with the turn's light but no picture and no words, and a new
	// request takes the screen from it (changed).
	answer  bool
	touched time.Time // when it was opened or last touched
	scrolls [maxSceneLists]int
	// scrollSet is the scene (serve.Scene.Set) the scrolls are of: a new scene.set starts its lists at
	// their tops, as its lists are others.
	scrollSet uint64
	// shownPage and shownCard are what the add-ons were last told is in view; framePage and frameCard
	// what this frame shows, settled as it ends (addonSettle). A card is the add-on's id and the scene
	// it was set as, so a card cleared and set again between two frames is said to be in view again.
	shownPage, shownCard addonShown
	framePage, frameCard addonShown
	// card is the card over the clock as last taken (addonCardNow), held to a change every
	// addonCardEvery, or addonCardNightEvery over the night clock.
	card addonCardKept
	// changed is what a tap made the add-ons' steppers, toggles and page dots, shown at once, ahead of the add-on,
	// until the add-on's scene says otherwise; changedGen goes up with every change to it.
	changed    map[addonChangedKey]addonChanged
	changedGen uint64
	panel      addonPanelUI

	// Home face state (addon_face.go): scroll offsets for the face's lists, fallback wait tracking,
	// and what this frame decided vs. what was last reported in face.state.
	faceScrolls   [maxSceneLists]int
	faceScrollID  string
	faceScrollSet uint64
	faceDueID     string
	faceDueSince  time.Time
	faceDueLogged bool
	faceDueTimer  *time.Timer
	frameFace     addonFaceFrame
	shownFace     addonFaceFrame

	// standin is the page.show last sent for a stand-in page (addon_standin.go).
	standin standinUI
}

// addonChangedKey is one block of an add-on's page or card.
type addonChangedKey struct{ addon, on, block string }

// addonChanged is a stepper's number, a toggle's state or the dot lit a tap made it (value), what the add-on's scene
// said when the first such tap came (base), and the scene.set it was in: kept while the scene still says
// base, so the add-on's own patch (to agree, or to set it otherwise) takes over, and a new scene drops it.
type addonChanged struct {
	base, value any
	set         uint64
}

// changeValue is a stepper's number, a toggle's state or the page dot lit, as a change event carries it.
func changeValue(b *addonapi.Block) any {
	if b.Type == addonapi.BlockToggle {
		return b.On
	}
	if b.Value != nil {
		return *b.Value
	}
	return nil
}

// setChangeValue gives a stepper a number, a toggle a state or page dots the one lit.
func setChangeValue(b *addonapi.Block, v any) {
	switch x := v.(type) {
	case bool:
		b.On = x
	case float64:
		b.Value = &x
	}
}

// addonChangedIn puts into sc what taps made the add-on's steppers and toggles on that surface, dropping
// what the scene has moved on from, and answers the generation for the layout. A copy of the scene's root
// is changed, never the server's.
func (d *Display) addonChangedIn(id, on string, sc *hostScene) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	var mine map[string]any
	for k, c := range d.addon.changed {
		if k.addon != id || k.on != on {
			continue
		}
		b, ok := sc.Root.Find(k.block)
		if !ok || !addonapi.Changes(b.Type) || sc.Set != c.set || changeValue(b) != c.base || !heldFits(b, c.value) {
			delete(d.addon.changed, k)
			d.addon.changedGen++
			continue
		}
		if mine == nil {
			mine = map[string]any{}
		}
		mine[k.block] = c.value
	}
	if len(mine) > 0 {
		root := sc.Root.Clone()
		for block, v := range mine {
			if b, ok := root.Find(block); ok {
				setChangeValue(b, v)
			}
		}
		sc.Root = root
	}
	return d.addon.changedGen
}

// heldFits is whether a value a tap made, not yet answered, is still one the block can show. A patch may
// take page dots away while one of them is held lit: past the last dot it would leave none lit, so it is
// dropped and the add-on's own value shown, as for any patch the scene has moved on with.
func heldFits(b *addonapi.Block, v any) bool {
	if b.Type != addonapi.BlockDots {
		return true
	}
	x, ok := v.(float64)
	if !ok {
		return false
	}
	_, ok = b.Dot(x)
	return ok
}

// addonChange is a tap on one of the add-on's steppers, toggles or page dots, found in lay: the number it
// makes the stepper (step −1 or 1), the state it makes the toggle, or the dot it lights (step its number),
// shown at once and sent to the add-on, which may set it otherwise. A − at the min, a + at the max or a
// tap on the dot lit already does nothing.
func (d *Display) addonChange(h screenHost, id, on string, lay *sceneLayout, b *addonapi.Block, step int) {
	var v any
	switch b.Type {
	case addonapi.BlockStepper:
		if step == 0 || b.Value == nil {
			return
		}
		n := b.Stepped(step)
		if n == *b.Value {
			return
		}
		v = n
	case addonapi.BlockToggle:
		v = !b.On
	case addonapi.BlockDots:
		// The dot tapped, unless it is the one lit already.
		if b.Value == nil || float64(step) == *b.Value {
			return
		}
		v = float64(step)
	default:
		return
	}
	if !h.Change(id, on, b.ID, lay.rev, v) {
		return
	}
	sc, ok := h.Scene(id, on)
	if !ok {
		return
	}
	orig, ok := sc.Root.Find(b.ID)
	if !ok {
		return
	}
	k := addonChangedKey{id, on, b.ID}
	d.mu.Lock()
	if d.addon.changed == nil {
		d.addon.changed = map[addonChangedKey]addonChanged{}
	}
	base := changeValue(orig)
	if c, ok := d.addon.changed[k]; ok && c.set == sc.Set {
		base = c.base
	}
	d.addon.changed[k] = addonChanged{base: base, value: v, set: sc.Set}
	d.addon.changedGen++
	d.mu.Unlock()
	d.wake()
}

// addonShown is an add-on's page or card in view, and the scene.set it shows.
type addonShown struct {
	id  string
	set uint64
}

// addonCardKept is the card a frame last drew, when it was taken, how often it may change, and the
// frame asked for when it may change next.
type addonCardKept struct {
	view  *addonCardView
	at    time.Time
	newAt time.Time // when a new scene.set was last drawn at once
	every time.Duration
	timer *time.Timer
}

// addonCardUnpainted leaves the card out of a frame that still makes room for it: for a test to see what
// the clock draws where the card goes (nothing).
var addonCardUnpainted = false

// addonCardEvery and addonCardNightEvery are how often the card over the clock may be drawn anew, at
// most, by day and over the night clock: an add-on patching its card ten times a second (a changing
// picture, say) would keep a core drawing the clock all night. The page, which somebody is looking at,
// keeps the server's ten a second.
const (
	addonCardEvery      = time.Second
	addonCardNightEvery = 5 * time.Second
)

// maxSceneLists is how many lists of a page keep a scroll of their own; past them a list is not
// scrolled.
const maxSceneLists = 8

// addonPageView is the add-on's page as a frame draws it.
type addonPageView struct {
	id, name string
	icon     string // its mark, from its catalog entry; "" for its initials
	sc       hostScene
	has      bool   // false: the add-on has set no page yet, and the page says it is waited for
	held     bool   // true: the add-on holds the screen on its page (no way out on the bar, no swipes)
	full     bool   // true: the page has the whole screen, its way out a × over it in a corner (screen.full)
	local    uint64 // the generation of the steppers' and toggles' values shown ahead of the add-on, in sc
	scrolls  [maxSceneLists]int
	images   sceneImages
	pics     scenePics
}

// addonCardView is the add-on's card over the clock as a frame draws it.
type addonCardView struct {
	id, name string
	icon     string // its mark, from its catalog entry; "" for none
	sc       hostScene
	local    uint64 // as addonPageView's
	images   sceneImages
	pics     scenePics
}

// addonLaid is a layout and what it was made for.
type addonLaid struct {
	key addonLayKey
	lay *sceneLayout
}

type addonLayKey struct {
	id              string
	rev, img, local uint64
	room            image.Rectangle
	font            fontKey
	card            bool
	night           bool
	line            bool
	canvas          canvasSurface
}

// laid is the layout of sc in room, made again only when something it was made for changed.
func (r *paint) laid(kept *addonLaid, id string, sc hostScene, local uint64, room image.Rectangle, card bool, imgs sceneImages) *sceneLayout {
	return r.laidAtFor(kept, id, sc, local, room, card, false, canvasSurface{}, imgs)
}

// laidCanvas is laid with explicit canvas surface constraints (face / full / showTime) for look1
// canvas roots.
func (r *paint) laidCanvas(kept *addonLaid, id string, sc hostScene, local uint64, room image.Rectangle, surf canvasSurface, imgs sceneImages) *sceneLayout {
	return r.laidAtFor(kept, id, sc, local, room, false, false, surf, imgs)
}

// laidAt is laid for a card over the night clock as well (night): laid out without what can be
// pressed (withoutPressable), as nothing on it takes a finger.
//
// local is the generation of the numbers the screen shows for its steppers ahead of the add-on
// (addonUI.steppers), which sc has in it already: a tap's new number is laid out at once.
func (r *paint) laidAt(kept *addonLaid, id string, sc hostScene, local uint64, room image.Rectangle, card, night bool, imgs sceneImages) *sceneLayout {
	return r.laidAtFor(kept, id, sc, local, room, card, night, canvasSurface{}, imgs)
}

func (r *paint) laidAtFor(kept *addonLaid, id string, sc hostScene, local uint64, room image.Rectangle, card, night bool, surf canvasSurface, imgs sceneImages) *sceneLayout {
	line := card && sc.Form == addonapi.FormLine
	k := addonLayKey{id, sc.Rev, sc.Images, local, room, r.faceKey(), card, night, line, surf}
	if kept.lay == nil || kept.key != k {
		root := sc.Root
		if night {
			root = withoutPressable(root)
		}
		kept.key, kept.lay = k, r.layoutSceneFor(&root, room, card, line, surf, imgs)
		// A tap found in this layout is a tap on this revision of the scene (serve.Server.Touch).
		kept.lay.rev = sc.Rev
	}
	return kept.lay
}

// withoutPressable is b with every block that can be pressed taken out (buttons, chips, and a list's
// items with an id), and every row, column or card that held only those: what a card over the night
// clock shows. It takes no finger, and a button that does nothing when pressed is one the device's own
// screens never show. The scene is the add-on's, kept by the server: this is a copy.
func withoutPressable(b addonapi.Block) addonapi.Block {
	if len(b.Children) > 0 {
		kids := make([]addonapi.Block, 0, len(b.Children))
		for _, c := range b.Children {
			if addonapi.Pressable(c.Type) {
				continue
			}
			c = withoutPressable(c)
			if emptied(c) {
				continue
			}
			kids = append(kids, c)
		}
		b.Children = kids
	}
	if len(b.Sections) > 0 {
		secs := make([]addonapi.Section, 0, len(b.Sections))
		for _, sec := range b.Sections {
			items := make([]addonapi.Block, 0, len(sec.Items))
			for _, it := range sec.Items {
				if it.ID != "" || addonapi.Pressable(it.Type) {
					continue
				}
				if it = withoutPressable(it); !emptied(it) {
					items = append(items, it)
				}
			}
			sec.Items = items
			secs = append(secs, sec)
		}
		b.Sections = secs
	}
	if addonapi.Pressable(b.Type) {
		return addonapi.Block{Type: addonapi.BlockColumn}
	}
	return b
}

// emptied is a row, a column or a card left with nothing in it once what can be pressed is taken out.
func emptied(b addonapi.Block) bool {
	switch b.Type {
	case addonapi.BlockRow, addonapi.BlockColumn, addonapi.BlockCard:
		for _, c := range b.Children {
			if c.Type != addonapi.BlockSpacer && c.Type != addonapi.BlockDivider {
				return false
			}
		}
		return true
	}
	return false
}

// addonBarH is the name bar's height on the Show, before scaling.
const addonBarH = 60

// addonPageRooms is where a page's parts go: its name bar, its way out, and its content. On the Show the
// bar runs along the top with the way out at its end; on the round face the bar is a band across the
// top of the circle, the way out a round button at its foot, and the content inside the circle.
func (p *paint) addonPageRooms() (bar, close, content image.Rectangle) {
	if p.round {
		c := p.w / 2
		return image.Rect(0, 0, p.w, 96), image.Rect(c-26, p.h-62, c+26, p.h-10), image.Rect(70, 106, p.w-70, p.h-74)
	}
	bar = image.Rect(0, 0, p.w, p.s(addonBarH))
	in, side := p.s(cardInBase), p.s(44)
	close = image.Rect(p.w-in-side, (bar.Dy()-side)/2, p.w-in, (bar.Dy()+side)/2)
	content = image.Rect(in, bar.Max.Y+in, p.w-in, p.h-in)
	return bar, close, content
}

// addonFullRooms are a whole-screen page's (screen.full) way out and content: the content the screen
// less its margins, the way out over it, in the top right corner on the Show and at the foot of the
// circle on the Spot, where the page's way out always is there.
func (p *paint) addonFullRooms() (close, content image.Rectangle) {
	if p.round {
		c := p.w / 2
		return image.Rect(c-26, p.h-62, c+26, p.h-10), image.Rect(76, 56, p.w-76, p.h-74)
	}
	in, side := p.s(cardInBase), p.s(44)
	return image.Rect(p.w-in-side, in, p.w-in, in+side), image.Rect(in, in, p.w-in, p.h-in)
}

// addonTopEdge is how near the top a swipe down starts to leave a whole-screen page: as tall as the name
// bar it has in place of, so the finger that would have reached for the bar's way out finds one there.
func (p *paint) addonTopEdge() int {
	if p.round {
		return 96
	}
	return p.s(addonBarH)
}

// addonPageRoomsFor is the page's rooms as it is drawn: under its name bar, or on the whole screen
// (full) with no bar.
func (p *paint) addonPageRoomsFor(full bool) (bar, close, content image.Rectangle) {
	if full {
		close, content = p.addonFullRooms()
		return image.Rectangle{}, close, content
	}
	return p.addonPageRooms()
}

// addonBarChips lays out a page's bar chips (addonapi.Block.Bar), and says where the rest of the page
// goes. They go in the name bar after the add-on's name when the name and all of them fit there whole,
// at their own widths, short of the way out: then the page keeps its whole content. Otherwise (a long name,
// a narrow screen, the Spot's round face, whose bar is a band with no room beside the name) they are a
// row at the top of the content, as the add-on would have put them, and the page starts under it, as far
// below as the root's spacing. They go all to one place, so the picked one is never the one left out.
//
// The device's own pill (the microphone off, a lost connection) keeps its place at the end of the bar
// while it is up, and the chips stay beside it only if they all still fit there whole, before it: a chip
// cut to a letter or two ("Sho…", "P…") no longer says which view it is. Otherwise they are the row at the
// top for as long as the pill shows, every one of them whole: a page must never lose its way between its
// views, and moving down a chip-tall row while the pill is up is the smaller cost.
//
// A whole-screen page (screen.full) has no name bar: its chips are always that row. On a Show it is at the
// top of the screen, short of the way out in the corner and of the pill beside it, which are drawn over the
// scene, when they all fit there whole; otherwise it starts under that corner, at the screen's whole width,
// so neither covers a chip and none is cut.
//
// end, when not 0, is where the pill begins. The layout answered is nil when the page has no bar chips.
func (r *paint) addonBarChips(kept *addonLaid, id, name string, sc hostScene, bar, closeAt, content image.Rectangle, end int) (*sceneLayout, image.Rectangle) {
	chips := sc.Root.Bar
	if len(chips) == 0 {
		kept.lay = nil
		return nil, content
	}
	m := r.sceneMetrics()
	l := &sceneLayouter{p: r, m: m, k: r.faceKey()}
	gap := m.gap[1]
	want := gap * (len(chips) - 1)
	for i := range chips {
		want += l.pressWidth(&chips[i], content.Dx())
	}
	row := addonapi.Block{Type: addonapi.BlockRow, Spacing: "small", Children: chips}
	var room image.Rectangle
	inBar := false
	if !r.round && !bar.Empty() {
		in, rad := r.s(cardInBase), r.s(18)
		f := sceneFace(r.faceKey(), m.text[1], true)
		x := bar.Min.X + in + 2*rad + r.s(14) + r.width(f, name) + r.s(24)
		stop := bar.Max.X - in
		if !closeAt.Empty() {
			stop = closeAt.Min.X - r.s(14)
		}
		if end > 0 {
			stop = min(stop, end-r.s(14))
		}
		if inBar = x+want <= stop; inBar {
			top := bar.Min.Y + (bar.Dy()-m.chip)/2
			room = image.Rect(x, top, stop, top+m.chip)
		}
	}
	if !inBar {
		// A row at the top of the content: on the round face in its middle, where the circle is widest,
		// and on the Show from its start, as the add-on's own row was.
		room = image.Rect(content.Min.X, content.Min.Y, content.Max.X, content.Min.Y+m.chip)
		if bar.Empty() && !r.round {
			// A whole-screen page: beside the way out and the pill when all of them fit there whole,
			// and otherwise under the corner they are in, the content's whole width.
			stop := room.Max.X
			if !closeAt.Empty() {
				stop = min(stop, closeAt.Min.X-r.s(14))
			}
			if end > 0 {
				stop = min(stop, end-r.s(14))
			}
			if room.Min.X+want <= stop {
				room.Max.X = stop
			} else if stop < room.Max.X {
				corner, _ := r.addonFullRooms()
				if below := corner.Max.Y + gap; below > room.Min.Y {
					room = room.Add(image.Pt(0, below-room.Min.Y))
				}
			}
		}
		if r.round && want < content.Dx() {
			room.Min.X = content.Min.X + (content.Dx()-want)/2
			room.Max.X = room.Min.X + want
		}
		below := m.gap[2]
		if sc.Root.Type == addonapi.BlockColumn {
			below = m.sceneGap(sc.Root.Spacing)
		}
		content.Min.Y = min(room.Max.Y+below, content.Max.Y)
	}
	barSc := sc
	barSc.Root = row
	return r.laid(kept, id, barSc, 0, room, false, nil), content
}

// addonBar is the page's name bar: the add-on's mark (the icon its catalog entry gives it, or its
// initials) and name, and the way out. It is drawn after the scene, over all of it, and nothing in a
// scene can move, cover or color it.
//
// end, when not 0, is where the name must end before, short of the way out: a pill of the device's own
// (the microphone off) drawn in the bar beside it (renderer.headerAt), which the name keeps clear of, so
// both stay readable.
func (r *paint) addonBar(name, icon string, bar, closeAt image.Rectangle, pal scenePalette, end int) {
	r.roundFill(bar, 0, pal.surface(3), pal.surface(2))
	for x := bar.Min.X; x < bar.Max.X; x++ {
		r.blendAt(x, bar.Max.Y-1, pal.rules, 1)
	}
	m := r.sceneMetrics()
	f := sceneFace(r.faceKey(), m.text[1], true)
	in, rad := r.s(cardInBase), r.s(18)
	cx, cy := bar.Min.X+in+rad, bar.Min.Y+bar.Dy()/2
	room := bar.Max.X - (cx + rad + r.s(14)) - in
	if !closeAt.Empty() {
		room = closeAt.Min.X - (cx + rad + r.s(14)) - r.s(14)
	}
	if end > 0 {
		room = min(room, end-(cx+rad+r.s(14))-r.s(14))
	}
	markPx := r.s(18)
	if r.round {
		// On the round face the bar is a band across the top of the circle, its mark and name in the
		// middle of it, where the circle is wide enough; the way out is at the foot (addonPageRoomsSpot).
		rad, markPx = 18, m.text[0]
		room = bar.Dx() - 2*rad - 12 - 2*100
		name := r.fit(f, name, room)
		w := 2*rad + 12 + r.width(f, name)
		cx, cy = (bar.Min.X+bar.Max.X-w)/2+rad, bar.Max.Y-rad-12
	}
	r.addonMark(name, icon, cx, cy, rad, pal, sceneFace(r.faceKey(), markPx, true))
	x := cx + rad + r.s(14)
	if r.round {
		x = cx + rad + 12
	}
	r.text(f, r.fit(f, name, room), x, cy+(f.Metrics().Ascent.Ceil()-f.Metrics().Descent.Ceil())/2, pal.text)
	r.addonClose(closeAt, pal)
}

// addonBarTime is where the time (txt) goes in the page's name bar: at its end, before the way out or, when
// end is not 0, before the device's own pill, which keeps its place. It is empty when the name, whole, and the
// chips in the bar leave no room for it: nothing moves or is cut to fit the time in. The round face's bar has
// no room beside the name.
func (r *paint) addonBarTime(txt, name string, chips *sceneLayout, bar, closeAt image.Rectangle, end int) (font.Face, image.Rectangle) {
	m := r.sceneMetrics()
	f := sceneFace(r.faceKey(), m.text[1], false)
	if r.round || bar.Empty() || txt == "" {
		return f, image.Rectangle{}
	}
	in, gap := r.s(cardInBase), r.s(14)
	stop := bar.Max.X - in
	if !closeAt.Empty() {
		stop = closeAt.Min.X - gap
	}
	if end > 0 {
		stop = min(stop, end-gap)
	}
	from := bar.Min.X + in + 2*r.s(18) + gap + r.width(sceneFace(r.faceKey(), m.text[1], true), name)
	if chips != nil && chips.room.Overlaps(bar) {
		for i := range chips.boxes {
			_, at := chips.at(i, nil, image.Point{})
			from = max(from, at.Max.X)
		}
	}
	at := image.Rect(stop-r.width(f, txt), bar.Min.Y, stop, bar.Max.Y)
	if at.Min.X < from+r.s(24) {
		return f, image.Rectangle{}
	}
	return f, at
}

// addonBarClock draws the time in the name bar, where there is room for it (addonBarTime).
func (r *paint) addonBarClock(now time.Time, name string, chips *sceneLayout, bar, closeAt image.Rectangle, end int, pal scenePalette) {
	txt := clockText(now)
	if f, at := r.addonBarTime(txt, name, chips, bar, closeAt, end); !at.Empty() {
		cy := bar.Min.Y + bar.Dy()/2
		r.text(f, txt, at.Min.X, cy+(f.Metrics().Ascent.Ceil()-f.Metrics().Descent.Ceil())/2, pal.text)
	}
}

// addonClose is the page's way out, a × in a round button: on the name bar, or over a whole-screen
// page's scene, drawn after it, so nothing in a scene can cover or move it. Nothing for an empty place
// (a held page has none).
func (r *paint) addonClose(closeAt image.Rectangle, pal scenePalette) {
	if !closeAt.Empty() {
		crad := float64(closeAt.Dy()) / 2
		r.roundFill(closeAt, crad, pal.surface(7), pal.surface(5))
		ccx, ccy := float64(closeAt.Min.X)+float64(closeAt.Dx())/2, float64(closeAt.Min.Y)+float64(closeAt.Dy())/2
		arm, pen := r.sf(7), r.sf(26)/10
		r.aaLine(ccx-arm, ccy-arm, ccx+arm, ccy+arm, pen, pal.text)
		r.aaLine(ccx-arm, ccy+arm, ccx+arm, ccy-arm, pen, pal.text)
	}
}

// timersIn answers the add-ons' timers from the frame's list of timers.
func timersIn(list []timer.Countdown) sceneTimers {
	return func(id string) (time.Duration, time.Duration, bool) {
		for _, t := range list {
			if t.ID == id {
				return t.Left, t.Total, true
			}
		}
		return 0, 0, false
	}
}

// The display's side: what it is told, what a frame shows, and what a finger does.

// addonSink is the display as the add-on host's screen (addonhost.ScreenSink). Each call only notes what
// it was told and wakes the frame, which reads the rest.
type addonSink struct{ d *Display }

// PageChanged draws again when the page is the one up (or waited for), or is the chosen home face;
// another's page is not drawn.
func (k addonSink) PageChanged(id string) {
	k.d.mu.Lock()
	up := k.d.addon.page == id
	k.d.mu.Unlock()
	if !up {
		if chosen, ok := addonFaceID(clockStyle()); ok && chosen == id {
			up = true
		}
	}
	if up {
		k.d.wake()
	}
}

// CardChanged draws again when the card may change now, and otherwise when it may (addonCardNow): told
// ten times a second, the clock is drawn once a second for the card, once in five over the night clock.
func (k addonSink) CardChanged(string) {
	d := k.d
	d.mu.Lock()
	c := &d.addon.card
	wait := c.every - time.Since(c.at)
	if wait > 0 {
		d.addonCardLaterLocked(wait)
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	d.wake()
}

// Dropped lets go of the add-on's pictures, decoded for its page and card, as everything else of its is
// gone.
func (k addonSink) Dropped(id string) {
	addonPics.drop(id)
	k.d.wake()
}

// addonCardLaterLocked has a frame drawn after wait, when the card may change: one at a time. d.mu is
// held.
func (d *Display) addonCardLaterLocked(wait time.Duration) {
	c := &d.addon.card
	if c.timer != nil {
		return
	}
	c.timer = time.AfterFunc(wait, func() {
		d.mu.Lock()
		d.addon.card.timer = nil
		d.mu.Unlock()
		d.wake()
	})
}

// Open is the add-on bringing its page up, which the server allows only in answer to somebody (a command,
// a tap). It waits behind whatever is more pressing, as the deck does; at night it lifts the night light,
// as a long press does, since somebody asked for it, and a screen the night put out (Screen at night set
// to off) is turned on for it, as a tap on the dark screen turns it on. Either way the night takes the
// screen back by its own rules: it was touched now, and once the room has been quiet as long after this
// as after a touch, with the page closed or left, the night light or the dark comes back.
func (k addonSink) Open(id string) {
	k.bringUp(id, false)
}

func (k addonSink) OpenAnswer(id string) {
	k.bringUpFor(id, false, true)
}

func (k addonSink) Hold(id string) {
	k.bringUp(id, true)
}

func (k addonSink) Release(id string) {
	d := k.d
	name, keeps := addonName(id), addonKeeps(id)
	d.mu.Lock()
	if d.addon.page != id {
		d.addon.scrolls = [maxSceneLists]int{}
		d.addon.answer = false
	}
	d.addon.page, d.addon.name, d.addon.touched, d.addon.keeps = id, name, time.Now(), keeps
	d.mu.Unlock()
	d.wake()
}

func (k addonSink) bringUp(id string, hold bool) { k.bringUpFor(id, hold, false) }

// bringUpFor is bringUp saying whether the page is an answer's (addonUI.answer).
func (k addonSink) bringUpFor(id string, hold, answer bool) {
	d := k.d
	if hold {
		d.holdAddon(id, addonName(id))
	} else {
		if h := addonHost(); h != nil {
			if held := h.Holding(); held != "" && held != id {
				return
			}
		}
		d.openAddon(id, addonName(id))
	}
	d.mu.Lock()
	if d.addon.page == id {
		d.addon.answer = answer
	}
	// Put up by the add-on in answer to somebody: during a turn, or with its words still up, the turns
	// after it draw over it (addonPageInTurnLocked). Only here, never on a tap in the drawer or on the card.
	if d.addon.page == id && d.turnUnderwayLocked(time.Now()) {
		d.addon.voiced = true
	}
	d.mu.Unlock()
	d.addonAskedAtNight()
}

// addonAskedAtNight lights the screen at night for what somebody asked an add-on for, its page or a camera:
// from the night light as a long press does, and from the dark as a tap does.
func (d *Display) addonAskedAtNight() {
	d.mu.Lock()
	glow := d.nightGlow
	dark := d.nightDark && !d.on
	// Somebody asked for it: the night waits as long after this as after a touch.
	d.touchedAt = time.Now()
	d.mu.Unlock()
	switch {
	case dark:
		go d.addonLightNight()
	case glow:
		go d.addonLiftNight()
	}
}

// addonLightNight turns on a screen the night put out, for a page somebody asked for: as a tap on the dark
// screen does (gesture), but without saving the screen as on, which a tap does as somebody choosing it,
// so nothing is written and the night's dark is not forgotten for good. The night is no longer what
// holds it dark, so the night puts it out again by its own rule (night) once the room is quiet.
func (d *Display) addonLightNight() {
	d.mu.Lock()
	if !d.nightDark || d.on {
		d.mu.Unlock()
		return
	}
	d.nightDark = false
	d.mu.Unlock()
	slog.Info("screen: lit at night for what somebody asked an add-on for")
	d.apply(true, d.ceilingOrDefault(), false)
}

func (k addonSink) Close(id string) {
	d := k.d
	d.mu.Lock()
	up := d.addon.page == id
	if up {
		d.addon.page, d.addon.opened, d.addon.voiced, d.addon.answer, d.addon.keeps = "", time.Time{}, false, false, false
	}
	d.mu.Unlock()
	if up {
		d.wake()
	}
}

// closeAddon puts the page away, by the name bar's way out: the add-on may not bring it straight back
// on what an earlier tap allowed.
func (d *Display) closeAddon() {
	d.mu.Lock()
	id := d.closeAddonLocked()
	d.mu.Unlock()
	addonLeft(id)
	d.wake()
}

// closeAddonLocked takes the add-on's page down, and returns whose it was for addonLeft once
// Display.mu is let go. Under Display.mu.
func (d *Display) closeAddonLocked() string {
	id := d.addon.page
	d.addon.page, d.addon.opened, d.addon.voiced, d.addon.answer, d.addon.keeps = "", time.Time{}, false, false, false
	return id
}

// addonLeft tells add-on id its page was put away, so it does not bring it straight back on what an
// earlier tap or ask allowed; nothing for "".
func addonLeft(id string) {
	if h := addonHost(); h != nil && id != "" {
		h.Left(id)
	}
}

// addonFrameBegin starts a frame's account of what of the add-ons is in view; addonSettle tells each
// add-on what changed once the frame is done, whichever way it ended (a dark panel, first-run, a video
// draw nothing of them).
func (d *Display) addonFrameBegin() {
	chosen, _ := addonFaceID(clockStyle())
	reason := addonapi.FaceReasonUnchosen
	if chosen != "" {
		reason = addonapi.FaceReasonPreempted
	}
	d.mu.Lock()
	d.addon.framePage, d.addon.frameCard = addonShown{}, addonShown{}
	d.addon.frameFace = addonFaceFrame{chosen: chosen, reason: reason}
	d.mu.Unlock()
}

func (d *Display) addonSettle() {
	d.addonFaceSettle()
	h := addonHost()
	if h == nil {
		return
	}
	d.mu.Lock()
	page, card := d.addon.framePage, d.addon.frameCard
	wasPage, wasCard := d.addon.shownPage, d.addon.shownCard
	d.addon.shownPage, d.addon.shownCard = page, card
	d.mu.Unlock()
	d.standinSettle(page.id, time.Now())
	if wasPage.id != page.id {
		if wasPage.id != "" {
			h.Shown(wasPage.id, addonapi.OnPage, false)
		}
		if page.id != "" {
			h.Shown(page.id, addonapi.OnPage, true)
		}
	}
	if wasCard != card {
		if wasCard.id != "" {
			h.Shown(wasCard.id, addonapi.OnCard, false)
		}
		if card.id != "" {
			h.Shown(card.id, addonapi.OnCard, true)
		}
	}
}

// addonStart gives the add-on host the screen, as the display opens: until then, and on a device where
// add-ons do not run, an add-on's screen ops are refused.
func (d *Display) addonStart() {
	d.panelInitBT()
	if !addons.Here {
		return
	}
	addonPics.mu.Lock()
	addonPics.changed = d.wake
	addonPics.mu.Unlock()
	addonhost.Get().SetScreen(addonSink{d})
	d.panelStart()
}

// addonCardNow is the card a frame draws over the clock (night: the night clock): the newest
// (addonNewestCard), changed at most every addonCardEvery (addonCardNightEvery at night).
func (d *Display) addonCardNow(h screenHost, night bool) *addonCardView {
	return d.addonCardNowSkip(h, night, "")
}

// addonCardNowSkip is addonCardNow skipping skipID (an add-on's own card is never drawn over its
// own home face). A change that comes sooner waits, and a frame is drawn for it when it may; a card
// that went goes at once.
func (d *Display) addonCardNowSkip(h screenHost, night bool, skipID string) *addonCardView {
	every := addonCardEvery
	if night {
		every = addonCardNightEvery
	}
	best := addonNewestCard(h, skipID)
	var prevGone bool
	d.mu.Lock()
	prev := d.addon.card.view
	d.mu.Unlock()
	if prev != nil {
		if skipID != "" && prev.id == skipID {
			prevGone = true
		} else {
			// The card held is still there to hold: one that went is not drawn a moment longer.
			_, has := h.Scene(prev.id, addonapi.OnCard)
			prevGone = !has
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := &d.addon.card
	c.every = every
	now := time.Now()
	switch {
	case best == nil:
		c.view = nil
		return nil
	case prev != nil && !prevGone && prev.id == best.id && prev.sc.Rev == best.sc.Rev && prev.sc.Images == best.sc.Images:
		return best // nothing changed
	case prev != nil && !prevGone && prev.id == best.id && prev.sc.Set != best.sc.Set && now.Sub(c.newAt) >= every:
		// A new scene.set (after card.clear, say), whose taps the server takes once it is drawn: shown
		// at once, as the card held would take none. At most once an interval, so an add-on setting its
		// card over and over is drawn no more than twice as often as one patching it.
		c.newAt = now
	case prev != nil && !prevGone && now.Sub(c.at) < every:
		d.addonCardLaterLocked(every - now.Sub(c.at))
		return prev
	}
	c.view, c.at = best, now
	return best
}

// addonNewestCard is the newest of the running add-ons' cards, skipping skipID: of several, the one
// set last shows, and the others keep their place behind it.
func addonNewestCard(h screenHost, skipID string) *addonCardView {
	var best *addonCardView
	for _, t := range addonTiles() {
		if skipID != "" && t.ID == skipID {
			continue
		}
		sc, ok := h.Scene(t.ID, addonapi.OnCard)
		if !ok || (best != nil && !sc.At.After(best.sc.At)) {
			continue
		}
		id := t.ID
		best = &addonCardView{id: id, name: t.Name, icon: t.Icon, sc: sc, pics: addonPics.picture,
			images: func(b *addonapi.Block) ([]byte, string, bool) { return h.Image(id, b) }}
	}
	return best
}

// addonPageNow is the add-on's page as a frame draws it, read from the host.
func (d *Display) addonPageNow(h screenHost, id, name string) *addonPageView {
	sc, has := h.Scene(id, addonapi.OnPage)
	held := h.Holding() == id
	d.mu.Lock()
	if has && sc.Set != d.addon.scrollSet {
		// A new scene: its lists are others, and start at their tops.
		d.addon.scrolls, d.addon.scrollSet = [maxSceneLists]int{}, sc.Set
	}
	scrolls := d.addon.scrolls
	d.addon.framePage = addonShown{id: id}
	d.mu.Unlock()
	local := d.addonChangedIn(id, addonapi.OnPage, &sc)
	return &addonPageView{id: id, name: name, icon: addonIcon(id), sc: sc, has: has, held: held, full: addonFull(id), scrolls: scrolls, local: local,
		images: func(b *addonapi.Block) ([]byte, string, bool) { return h.Image(id, b) }, pics: addonPics.picture}
}

// addonPageGone closes the page of an add-on that stopped, or that was left untouched as long as a
// dashboard opened by hand is (unless it holds the screen or holds the screen awake), and says whether it did.
func (d *Display) addonPageGone(id string, touched time.Time) bool {
	if h := addonHost(); h != nil && h.Holding() == id {
		return false
	}
	after, forgets := config.Get().Dashboard.Return()
	if addonRunning(id) && (!forgets || time.Since(touched) <= after || keepawake.Held()) {
		return false
	}
	d.mu.Lock()
	if d.addon.page == id {
		d.addon.page, d.addon.opened, d.addon.voiced, d.addon.answer, d.addon.keeps = "", time.Time{}, false, false, false
	}
	d.mu.Unlock()
	return true
}

// addonPageInTurnLocked reports whether an add-on's page was opened during the current voice turn
// (after turnBegan) or was put up in answer to an earlier one and is still up (voiced), so a
// page-replacing turn screen draws over it rather than hiding it until the turn ends. Caller holds d.mu.
func (d *Display) addonPageInTurnLocked() bool {
	if d.addon.page == "" {
		return false
	}
	// The forecast, the calendar or an alert over the page: the frame draws that, not the page, so the
	// turn is not laid over a page nobody sees; it takes the screen as before (release review).
	if now := time.Now(); now.Before(d.weatherUntil) || now.Before(d.calUntil) || now.Before(d.alertUntil) {
		return false
	}
	return d.addon.voiced || (d.addon.keeps && !d.addon.answer) || (!d.turnBegan.IsZero() && d.addon.opened.After(d.turnBegan))
}

// voicedFollowUp is how soon after a turn ends the next one counts as following straight on from it
// (a follow-up question opens as the answer finishes), for an add-on page put up in answer to it.
const voicedFollowUp = 4 * time.Second

// turnUnderwayLocked is a voice turn being under way, or its words still being up after it (not put
// away), at now: a page an add-on puts up then was put up in answer to it. Caller holds d.mu.
func (d *Display) turnUnderwayLocked(now time.Time) bool {
	if p := d.view.Phase; p != "" && p != "idle" {
		return true
	}
	return !d.quiet && (d.view.Heard != "" || d.view.Reply != "" || d.view.Failed != "") && now.Sub(d.viewAt) < linger()
}

// addonPageInTurn is addonPageInTurnLocked, also checking that the add-on host is up and the page
// has not timed out or stopped.
func (d *Display) addonPageInTurn() bool {
	if addonHost() == nil {
		return false
	}
	d.mu.Lock()
	id, touched, inTurn := d.addon.page, d.addon.touched, d.addonPageInTurnLocked()
	d.mu.Unlock()
	if !inTurn {
		return false
	}
	return !d.addonPageGone(id, touched)
}

// addonDrawn is what the renderer keeps of the add-on screen between frames: the layouts, made again
// only when their scene, their room or the fonts change, and where the page's and the card's parts were
// last drawn, for the touch goroutine, under zmu.
type addonDrawn struct {
	page, card addonLaid
	// bar is the page's bar chips laid out (addonBarChips), in its name bar or at the top of its content.
	bar addonLaid
	// face and faceBar are the home face's layout and bar chips (addon_face.go).
	face, faceBar addonLaid

	pageAt struct {
		id      string
		lay     *sceneLayout
		bar     *sceneLayout // the bar chips, nil for none
		scrolls [maxSceneLists]int
		close   image.Rectangle
		held    bool
		full    bool // drawn on the whole screen (screen.full): a swipe down from the top edge leaves
	}
	faceAt struct {
		id      string
		lay     *sceneLayout
		bar     *sceneLayout
		scrolls [maxSceneLists]int
	}
	cardAt struct {
		id   string
		lay  *sceneLayout
		box  image.Rectangle
		off  image.Point
		line bool // a line card (addonapi.FormLine), which leaves the date its taps (addonLineYields)
	}
}

// addonForget forgets where the page or the card was drawn, for a frame that draws it no more.
func (p *paint) addonForget(drawn *addonDrawn, page, card bool) {
	p.zmu.Lock()
	defer p.zmu.Unlock()
	if page {
		drawn.pageAt.id, drawn.pageAt.lay, drawn.pageAt.bar = "", nil, nil
	}
	if card {
		drawn.cardAt.id, drawn.cardAt.lay = "", nil
	}
}

// addonForgetFace forgets where the home face was drawn, for a frame that draws it no more.
func (p *paint) addonForgetFace(drawn *addonDrawn, face bool) {
	if !face {
		return
	}
	p.zmu.Lock()
	drawn.faceAt.id, drawn.faceAt.lay, drawn.faceAt.bar = "", nil, nil
	p.zmu.Unlock()
}

// addonCardIn draws an add-on's card in box, along its foot: its name, then what it holds, laid out in
// inner (the room under the name in the tallest card box allows), the card no taller than that needs.
// At night it is drawn in the night clock's tone, and takes no finger: nobody aims at a card on a night
// light. So it shows nothing that looks pressable then (withoutPressable), and its name, which says
// whose card it is, in the brightest the night allows, the clock's own red: the theme's dim, toned,
// was too dark to read across a room.
func (p *paint) addonCardIn(v *addonCardView, box, inner image.Rectangle, drawn *addonDrawn, timers sceneTimers, night bool, buf **image.RGBA) {
	lay := p.laidAt(&drawn.card, v.id, v.sc, v.local, inner, true, night, v.images)
	m := p.sceneMetrics()
	label := sceneFace(p.faceKey(), m.text[0], true)
	box.Min.Y = max(box.Min.Y, box.Max.Y-(lay.height+2*m.pad+lineH(label)+m.gap[1]))
	off := image.Pt(0, box.Min.Y+m.pad+lineH(label)+m.gap[1]-inner.Min.Y)
	rad := float64(m.pad)
	paintCard := func() {
		pal := themePalette()
		crad := p.cardRadius(box, rad)
		p.roundShadow(box, crad, rad*0.8, p.s(3), shadowAlpha()*0.7)
		p.cardTwo(box, rad, pal.surface(3), pal.surface(2))
		nameInk := pal.dim
		if night {
			nameInk = color.RGBA{255, 255, 255, 255} // toned, the night clock's red itself
		}
		x, base := box.Min.X+m.pad, box.Min.Y+m.pad+label.Metrics().Ascent.Ceil()
		room := box.Dx() - 2*m.pad
		if addonHasIcon(v.icon) {
			// The reviewer's icon before the name, the size of its capitals.
			side := lineH(label)
			p.mdiIconIn(v.icon, image.Rect(x, box.Min.Y+m.pad, x+side, box.Min.Y+m.pad+side), p.unscaled(side), nameInk)
			x += side + m.gap[1]
			room -= side + m.gap[1]
		}
		p.text(label, p.fit(label, upper(v.name), room), x, base, nameInk)
		// What it holds from just under its name: the layout was made for the tallest card, and is
		// moved down to where this one's content starts, and drawn inside the card's box only, so
		// nothing of it (a stack of accents, a line past the layout's room) reaches past the card.
		screen := p.dst
		in := box.Intersect(screen.Rect)
		if in.Empty() {
			return
		}
		p.dst = screen.SubImage(in).(*image.RGBA)
		p.drawScene(lay, nil, off, pal, timers, v.pics)
		p.dst = screen
	}
	if night {
		p.toned(buf, box.Inset(-p.s(20)), paintCard)
	} else {
		paintCard()
	}
	p.zmu.Lock()
	drawn.cardAt.id, drawn.cardAt.lay, drawn.cardAt.box, drawn.cardAt.off, drawn.cardAt.line = v.id, lay, box, off, false
	if night {
		drawn.cardAt.id = ""
	}
	p.zmu.Unlock()
}

// A line card (addonapi.FormLine) is the card as one line by the clock, as an ambient screen puts a small
// fact beside its time: the add-on's mark, as on its name bar, where the card has its name, so it is
// still clear whose line it is; then what it holds, its words a line each; small padding round them, no
// box, and no wider than that. Its words stand on whatever is behind them as the clock's own do: on a
// photo with the patch and the edge the clock's small lines get (readable.go), at night in the night
// clock's tone. A tap on it brings the add-on's page up and a swipe across it puts it away, as on the
// card. Where it goes is each screen's (addonLineAt, the Spot's addonCardSpot).

// addonLineMark is the mark's radius on a line card and the face of its initials: the name bar's.
func (p *paint) addonLineMark() (int, font.Face) {
	if p.round {
		return 18, sceneFace(p.faceKey(), p.sceneMetrics().text[0], true)
	}
	return p.s(18), sceneFace(p.faceKey(), p.s(18), true)
}

// addonLineLaid is v's line card laid out to be at most most wide, and how big the line is: its
// padding, its mark, a gap and what it holds. It is as tall as the mark, or as a line of words of the body
// size where the text size in force makes that taller, so its words are never left out for want of room;
// a picture on it is no taller than that.
func (p *paint) addonLineLaid(v *addonCardView, most int, drawn *addonDrawn, night bool) (*sceneLayout, image.Point) {
	m := p.sceneMetrics()
	rad, _ := p.addonLineMark()
	pad, side, gap := m.gap[1], 2*rad, m.gap[2]
	tall := max(side, lineH(sceneFace(p.faceKey(), m.text[1], false)), lineH(sceneFace(p.faceKey(), m.text[1], true)))
	// Laid out from the origin, so the layout is kept wherever the line goes: it is drawn moved there.
	room := image.Rect(0, 0, max(most-2*pad-side-gap, 1), tall)
	lay := p.laidAt(&drawn.card, v.id, v.sc, v.local, room, true, night, v.images)
	return lay, image.Pt(2*pad+side+gap+lay.width, 2*pad+max(side, lay.height))
}

// addonLineIn draws v's line card in box, as big as addonLineLaid said, from lay, its layout: the mark
// and what it holds on the line's middle.
func (p *paint) addonLineIn(v *addonCardView, box image.Rectangle, lay *sceneLayout, drawn *addonDrawn, timers sceneTimers, night bool, buf **image.RGBA) {
	m := p.sceneMetrics()
	rad, face := p.addonLineMark()
	pad, mid := m.gap[1], box.Min.Y+box.Dy()/2
	off := image.Pt(box.Min.X+pad+2*rad+m.gap[2], mid-lay.height/2)
	paintLine := func() {
		pal := themePalette()
		p.addonMark(v.name, v.icon, box.Min.X+pad+rad, mid, rad, pal, face)
		p.drawScene(lay, nil, off, pal, timers, v.pics)
	}
	if night {
		p.toned(buf, box.Inset(-p.s(20)), paintLine)
	} else {
		paintLine()
	}
	p.zmu.Lock()
	drawn.cardAt.id, drawn.cardAt.lay, drawn.cardAt.box, drawn.cardAt.off, drawn.cardAt.line = v.id, lay, box, off, true
	if night {
		drawn.cardAt.id = ""
	}
	p.zmu.Unlock()
}

// line is whether the card is a line card.
func (v *addonCardView) line() bool { return v.sc.Form == addonapi.FormLine }

// toned paints with paint onto a black layer over b and takes what it drew into the night's tone onto
// the screen, as the night clock's own cards are drawn.
func (p *paint) toned(buf **image.RGBA, b image.Rectangle, paint func()) {
	b = b.Intersect(p.dst.Rect)
	if b.Empty() {
		return
	}
	layer := nightLayerFor(buf, b)
	screen := p.dst
	p.dst = layer
	paint()
	p.dst = screen
	nightToneOnto(screen, layer, b)
}

// addonPageShowing is whether the last frame drew an add-on's page: every finger is its then.
func (d *Display) addonPageShowing() bool {
	if d.r == nil {
		return false
	}
	d.r.zmu.Lock()
	defer d.r.zmu.Unlock()
	return d.r.addon.pageAt.id != ""
}

// addonPageHeld is whether the last frame drew an add-on's page with the screen held on it.
func (d *Display) addonPageHeld() bool {
	if d.r == nil {
		return false
	}
	d.r.zmu.Lock()
	defer d.r.zmu.Unlock()
	return d.r.addon.pageAt.id != "" && d.r.addon.pageAt.held
}

// addonGesture is a finger on the add-on's page: the name bar's way out leaves (on a whole-screen page,
// the × over it, and a swipe down from the top edge); a tap on one of its
// buttons, chips (those in the name bar too) or list items goes to the add-on; a swipe up or down scrolls the list under it; a swipe
// in from the left edge is the back gesture, and another left or right swipe the add-on's. While the
// add-on holds the screen, there is no way out on the bar and swipes go nowhere.
func (d *Display) addonGesture(g touch.Gesture) {
	h := addonHost()
	r := d.r
	if h == nil || r == nil {
		return
	}
	r.zmu.Lock()
	at := r.addon.pageAt
	r.zmu.Unlock()
	if at.id == "" {
		return
	}
	pt := image.Pt(g.X, g.Y)
	d.mu.Lock()
	d.addon.touched = time.Now()
	d.mu.Unlock()
	switch g.Kind {
	case touch.Tap:
		if !at.held && !at.close.Empty() && pt.In(at.close.Inset(-r.s(zoneSlop))) {
			d.closeAddon()
			return
		}
		if at.bar != nil {
			// A bar chip is a chip as any other: its tap sends touch with its id.
			if id := at.bar.tapAt(pt, r.s(4), nil, image.Point{}); id != "" {
				h.Touch(at.id, addonapi.OnPage, id, at.bar.rev)
				return
			}
		}
		if at.lay == nil {
			return
		}
		id, step, b := at.lay.tapStepAt(pt, r.s(4), at.scrolls[:], image.Point{})
		switch {
		case b != nil && addonapi.Changes(b.Type):
			d.addonChange(h, at.id, addonapi.OnPage, at.lay, b, step)
		case id != "":
			h.Touch(at.id, addonapi.OnPage, id, at.lay.rev)
		}
	case touch.SwipeUp, touch.SwipeDown:
		if g.Kind == touch.SwipeDown && at.full && !at.held && g.Y < r.addonTopEdge() && !d.addonScrolledAt(at.lay, pt) {
			// A whole-screen page has no bar: a swipe down from the top edge leaves, as the way out does,
			// unless it starts on a list scrolled down, which it scrolls back first (the edge is over the
			// page's own top).
			d.closeAddon()
			return
		}
		if at.held || at.lay == nil {
			return
		}
		i := at.lay.listAt(pt, image.Point{})
		if i < 0 || i >= maxSceneLists {
			return
		}
		by := r.s(notchPx)
		if g.Kind == touch.SwipeDown {
			by = -by
		}
		d.mu.Lock()
		d.addon.scrolls[i] = min(max(d.addon.scrolls[i]+by, 0), at.lay.maxScroll(i))
		d.mu.Unlock()
	case touch.SwipeRight:
		if at.held {
			return
		}
		if g.X < d.addonBackEdge() {
			h.Back(at.id)
			return
		}
		h.Swipe(at.id, addonapi.SwipeRight)
	case touch.SwipeLeft:
		if at.held {
			return
		}
		h.Swipe(at.id, addonapi.SwipeLeft)
	}
}

// addonScrolledAt is whether pt is on one of the page's lists that is scrolled down from its top.
func (d *Display) addonScrolledAt(lay *sceneLayout, pt image.Point) bool {
	if lay == nil {
		return false
	}
	i := lay.listAt(pt, image.Point{})
	if i < 0 || i >= maxSceneLists {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.addon.scrolls[i] > 0
}

// addonCardGesture is a finger on the card over the clock, as last drawn: a tap on one of its chips goes
// to the add-on, a tap anywhere else on it opens the add-on's page, and a swipe across it puts it away.
// A tap on a line card where the date takes taps is the date's (addonLineYields). It says whether the
// finger was the card's.
func (d *Display) addonCardGesture(g touch.Gesture) bool {
	h := addonHost()
	r := d.r
	if h == nil || r == nil {
		return false
	}
	r.zmu.Lock()
	at := r.addon.cardAt
	r.zmu.Unlock()
	pt := image.Pt(g.X, g.Y)
	if at.id == "" || !pt.In(at.box) {
		return false
	}
	switch g.Kind {
	case touch.Tap:
		if at.line && d.addonLineYields(pt) {
			return false
		}
		if at.lay != nil {
			if id, step, b := at.lay.tapStepAt(pt, r.s(4), nil, at.off); id != "" {
				if b != nil && addonapi.Changes(b.Type) {
					d.addonChange(h, at.id, addonapi.OnCard, at.lay, b, step)
				} else {
					h.Touch(at.id, addonapi.OnCard, id, at.lay.rev)
				}
				d.wake()
				return true
			}
		}
		h.Asked(at.id)
		d.openAddon(at.id, addonName(at.id))
	case touch.SwipeLeft, touch.SwipeRight:
		h.DismissCard(at.id)
		d.wake()
	default:
		return false
	}
	return true
}
