//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// The two home pages that aren't clocks: the music and the shopping list. They join the swipe and
// the auto-cycle as any face does (style_cycle.go) and draw within the style's box like the Agenda
// does: the time above, the page's own words under it. The weather corner, the alert badge and the
// strips stay where they are, as on any style.

// musicSlideView is the music page's frame: what to say about the music, and how far into it the
// device is.
type musicSlideView struct {
	label string // Playing or Paused with the station, or that nothing plays at all
	title string // the song, or the station when nothing has a title yet
	sub   string // the artist, empty for a station or a live stream
	pos   time.Duration
	dur   time.Duration // 0 when there is no bar to draw
}

// musicSlide is the frame's music as the page says it: the song over the station it plays on, or
// the station alone when that is all there is, and nothing at all when nothing plays.
func musicSlide(s scene) musicSlideView {
	rd := s.radio
	starting := radioStarting(rd)
	station := rd.Now
	if station == "" {
		station = rd.Chosen
	}
	if station == "" {
		station = tr("drawer_radio")
	}
	if starting != "" {
		return musicSlideView{title: starting, label: tr("ui_starting")}
	}
	if !s.playing && !s.paused && rd.Title == "" {
		return musicSlideView{label: tr("music_nothing_playing")}
	}
	label := tr("drawer_playing")
	if s.paused {
		label = tr("drawer_paused")
	}
	m := musicSlideView{label: label}
	if rd.Title != "" {
		// A song: the source joins the label, the song takes the middle.
		m.label += "  ·  " + station
		m.title, m.sub = rd.Title, rd.Artist
	} else {
		// A station, or nothing with a title yet: the station is the page's word, not the label's.
		m.title = station
	}
	if p := s.musicPosition; p.Dur > 0 {
		m.pos, m.dur = p.Now(s.now), p.Dur
	}
	return m
}

// musicStyle is the music page: the song's cover worn as the player wears it, the time, what plays
// and from where, and how far into it the device is. It is the player's look without its buttons:
// a tap on the page is the way back to the player, as the footer's word is.
func (r *renderer) musicStyle(s scene, box image.Rectangle) {
	m := musicSlide(s)
	// The cover behind the words, as the player lays it: the picture full across the page under a
	// wash of the ground's color, so the words stay legible and the cover stays recognizable.
	var pic image.Image
	if m.title != "" {
		if s.radio.Art != nil {
			pic = s.radio.Art
		} else {
			pic = stripPicture(s.radio)
		}
	}
	if pic != nil {
		xdraw.ApproxBiLinear.Scale(r.dst, box, pic, pic.Bounds(), draw.Over, nil)
		washOver(r.dst, box, washOf(walnut, 150))
	}
	// The time and the date at the top right, as the player wears them, and the weather at the
	// left where the player puts it once the time has the corner.
	r.cornerClockDated(s)
	r.weatherCornerAt(s, false)
	room := box.Dx()
	y := box.Min.Y + r.s(46)
	if y > box.Max.Y {
		setMusicAt(image.Rect(box.Min.X, box.Min.Y, box.Max.X, y))
		return
	}
	r.text(r.small, r.clipTo(r.small, m.label, room), box.Min.X, y, amber)
	if m.title == "" {
		setMusicAt(image.Rect(box.Min.X, box.Min.Y, box.Max.X, y))
		return
	}
	y += r.s(28)
	tf := r.styleFace(true, 64)
	if w := r.width(tf, m.title); w > room {
		tf = r.styleFace(true, max(32, 64*room/w))
	}
	if y+capHeight(tf) > box.Max.Y {
		setMusicAt(image.Rect(box.Min.X, box.Min.Y, box.Max.X, y))
		return
	}
	titleBase := y + capHeight(tf)
	r.text(tf, r.clipTo(tf, m.title, room), box.Min.X, titleBase, cream)
	// Under the title's own descenders (a "g" would sit on the artist's words otherwise).
	y = titleBase + tf.Metrics().Descent.Ceil() + r.s(8) + capHeight(r.small)
	if m.sub != "" {
		if y > box.Max.Y {
			setMusicAt(image.Rect(box.Min.X, box.Min.Y, box.Max.X, titleBase))
			return
		}
		r.text(r.small, r.clipTo(r.small, m.sub, room), box.Min.X, y, dim)
		y += r.s(40)
	}
	if m.dur > 0 && y+r.s(20) <= box.Max.Y {
		// The bar: the whole width, the part gone lit. The times stand at its ends, each as wide as
		// the longest of them, so the bar does not move as the song goes on.
		total := musicTime(m.dur)
		w := r.width(r.tiny, total)
		bar := image.Rect(box.Min.X+w+r.s(16), y+r.s(6), box.Max.X-w-r.s(16), y+r.s(12))
		r.roundRect(bar, bar.Dy()/2, ember)
		if fill := seekFill(bar.Dx(), m.pos, m.dur); fill > 0 {
			r.roundRect(image.Rect(bar.Min.X, bar.Min.Y, bar.Min.X+fill, bar.Max.Y), bar.Dy()/2, amber)
		}
		r.text(r.tiny, musicTime(m.pos), box.Min.X, y+r.s(10), dim)
		r.text(r.tiny, total, box.Max.X-w, y+r.s(10), dim)
		y += r.s(24)
	}
	setMusicAt(image.Rect(box.Min.X, box.Min.Y, box.Max.X, y))
}

// musicAt is where the music page last drew its words and cover: kept like the World style's
// zones, since a tap lands between frames.
var musicAt struct {
	sync.Mutex
	rect image.Rectangle
}

func setMusicAt(b image.Rectangle) {
	musicAt.Lock()
	musicAt.rect = b
	musicAt.Unlock()
}

// musicTapped is whether a tap at p landed on the music page's words or cover, as last drawn.
func musicTapped(p image.Point) bool {
	musicAt.Lock()
	defer musicAt.Unlock()
	return !musicAt.rect.Empty() && p.In(musicAt.rect)
}

// musicRect is the music page's words and cover as last drawn, for the press to light up.
func musicRect() image.Rectangle {
	musicAt.Lock()
	defer musicAt.Unlock()
	return musicAt.rect
}

// shoppingRowsKept is the most items of one list the page takes in: whoever can write to a list
// can fill it, and every item is measured on each frame that draws it.
const shoppingRowsKept = 50

// shoppingRow is one line of the shopping page: a list's name, a note standing in for its items,
// or one item.
type shoppingRow struct {
	heading string // a list's name, "" for an item or a note
	note    string // a list still loading, or one with nothing on it, said in place of items
	item    hass.TodoItem
}

// shoppingRows are the lists shown as the page's lines, each under its name; a list not read yet
// says it is loading rather than looking empty, and an empty one says so. What is done is not
// shown: Home Assistant already keeps it out of the list, and this says so again.
func shoppingRows(sections []todoSection) []shoppingRow {
	var out []shoppingRow
	for _, sec := range sections {
		out = append(out, shoppingRow{heading: sec.name})
		var pend []hass.TodoItem
		for _, it := range sec.items {
			if !it.Done {
				pend = append(pend, it)
			}
		}
		switch {
		case !sec.read:
			out = append(out, shoppingRow{note: tr("ui_loading")})
		case len(pend) == 0:
			out = append(out, shoppingRow{note: tr("drawer_todo_empty")})
		}
		for i, it := range pend {
			if i >= shoppingRowsKept {
				break
			}
			out = append(out, shoppingRow{item: it})
		}
	}
	return out
}

// shoppingStyle is the shopping page: the time, and the lists under it, each item with its box.
func (r *renderer) shoppingStyle(s scene, box image.Rectangle) {
	tf := r.styleFace(true, 72)
	base := box.Min.Y + r.s(12) + capHeight(tf)
	r.text(tf, clockHM(s.now), box.Min.X, base, cream)
	if suffix := clockSuffix(s.now); suffix != "" {
		step := max(r.s(32), r.s(6)+capHeight(r.ampm))
		r.text(r.ampm, suffix, box.Min.X, base+step, r.ampmInk())
		base += step
	}
	rows := shoppingRows(s.todo)
	if len(rows) == 0 {
		if y := base + r.s(60); y <= box.Max.Y {
			r.text(r.small, tr("drawer_no_todo"), box.Min.X, y, dim)
		}
		return
	}
	y := base + r.s(44)
	head := r.styleFace(false, 26)
	body := r.styleFace(false, 34)
	side := capHeight(body)
	for _, row := range rows {
		switch {
		case row.heading != "":
			if y+r.s(30) > box.Max.Y {
				return
			}
			r.text(head, r.clipTo(head, row.heading, box.Dx()), box.Min.X, y, dim)
			y += r.s(34)
		case row.note != "":
			if y+r.s(30) > box.Max.Y {
				return
			}
			r.text(body, row.note, box.Min.X, y, dim)
			y += r.s(44)
		default:
			if y+side+r.s(12) > box.Max.Y {
				return
			}
			b := image.Rect(box.Min.X, y-side, box.Min.X+side, y)
			r.boxOutline(b, dim)
			text := r.clipTo(body, row.item.Summary, box.Dx()-side-r.s(16))
			r.text(body, text, b.Max.X+r.s(16), y, cream)
			y += side + r.s(12)
		}
	}
}

// boxOutline is an unchecked box: a frame of dim lines, drawn as four so it reads on any ground.
func (r *renderer) boxOutline(b image.Rectangle, c color.Color) {
	t := max(1, b.Dx()/10)
	r.fillRect(image.Rect(b.Min.X, b.Min.Y, b.Max.X, b.Min.Y+t), c)
	r.fillRect(image.Rect(b.Min.X, b.Max.Y-t, b.Max.X, b.Max.Y), c)
	r.fillRect(image.Rect(b.Min.X, b.Min.Y, b.Min.X+t, b.Max.Y), c)
	r.fillRect(image.Rect(b.Max.X-t, b.Min.Y, b.Max.X, b.Max.Y), c)
}
