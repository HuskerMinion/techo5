//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/draw"
	"strconv"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vapick"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
)

// The picker page: what was searched, a × to put it away, and the rows to tap (pick.go). In the
// Show 5's pixels, as every page is; r.s scales them to the panel.

const (
	pickRowH    = 82
	pickTVRowH  = 36 // a channel row is words, not a poster: they pack tighter
	pickPosterW = 54
	pickPosterH = 80
	pickTop     = 140 // the first row's top, under the title and the words that were said
	pickFoot    = 44  // the counter's line along the foot
	pickClose   = 56  // the × 's side
)

// pickZone is one row as it was last drawn, and the row of the list it is.
type pickZone struct {
	r   image.Rectangle
	row int
}

// pickRows is how many rows fit between the top and the counter's line.
func (r *renderer) pickRows() int {
	if n := (r.h - r.s(pickTop) - r.s(pickFoot)) / r.s(pickRowH); n > 0 {
		return n
	}
	return 1
}

// pickTVRows is how many channel rows fit: a channel is words, not a poster,
// so they pack tighter — the list is long and nobody should swipe much.
func (r *renderer) pickTVRows() int {
	if n := (r.h - r.s(pickTop) - r.s(pickFoot)) / r.s(pickTVRowH); n > 0 {
		return n
	}
	return 1
}

// pickPage draws the list from pickFrom, and remembers where every row and the × ended up, for the
// next tap.
func (r *renderer) pickPage(s scene) {
	d := s.pick
	r.text(r.title, tr("ui_video_assistant"), r.margin, r.s(72), amber)
	line := fmt.Sprintf("%q", d.Query)
	if n := len(d.Items); n > 0 {
		line += fmt.Sprintf(" · %d", n)
	}
	r.text(r.small, r.fit(r.small, line, r.w-2*r.margin-r.s(pickClose)-r.s(16)), r.margin, r.s(112), dim)

	closeBtn := image.Rect(r.w-r.margin-r.s(pickClose), r.s(64), r.w-r.margin, r.s(64)+r.s(pickClose))
	r.labelButton(closeBtn, "×", btnSecondary)

	from, visible := s.pickFrom, r.pickRows()
	rowH := r.s(pickRowH)
	if len(d.Items) > 0 && d.Items[0].Kind == "channel" {
		visible, rowH = r.pickTVRows(), r.s(pickTVRowH)
	}
	to := from + visible
	if to > len(d.Items) {
		to = len(d.Items)
	}

	var zones []pickZone
	y := r.s(pickTop)
	for i := from; i < to; i++ {
		it := d.Items[i]
		row := image.Rect(r.margin, y, r.w-r.margin, y+rowH-r.s(6))
		if it.Kind == "channel" {
			r.pickTVRow(row, it)
		} else {
			r.pickRow(row, it)
		}
		zones = append(zones, pickZone{r: row, row: i})
		y += rowH
	}

	r.zmu.Lock()
	r.pickZones, r.pickCloseAt = zones, closeBtn
	r.zmu.Unlock()

	foot := r.h - r.s(pickFoot) + r.s(10)
	switch line := pickNote(d.Note); {
	case line != "":
		r.text(r.small, line, (r.w-r.width(r.small, line))/2, foot, amber)
	case len(d.Items) > visible:
		said := fmt.Sprintf(tr("ui_pick_showing"), from+1, to, len(d.Items))
		r.text(r.tiny, said, (r.w-r.width(r.tiny, said))/2, foot, dim)
	}
}

// pickNote is the line for what went wrong since the list went up, named by the picker; empty for
// none, which is the usual case.
func pickNote(note string) string {
	switch note {
	case vapick.NoteCantStart:
		return tr("ui_pick_could_not_start")
	}
	return ""
}

// pickRow draws one row: the poster where it has come, the title and what it is beside it.
func (r *renderer) pickRow(b image.Rectangle, it vapick.Item) {
	poster := image.Rect(b.Min.X, b.Min.Y, b.Min.X+r.s(pickPosterW), b.Min.Y+r.s(pickPosterH))
	if it.Poster != nil {
		picscale.CatmullRom.Scale(r.dst, poster, it.Poster, coverPart(it.Poster.Bounds(), poster), draw.Src)
	} else {
		r.roundFill(poster, float64(r.s(8)), shift(walnut, 10), shift(walnut, 6))
	}
	tx := poster.Max.X + r.s(16)
	room := b.Max.X - tx
	r.text(r.body, r.fit(r.body, it.Title, room), tx, b.Min.Y+r.s(12), cream)
	r.text(r.small, r.fit(r.small, pickSub(it), room), tx, b.Min.Y+r.s(44), dim)
}

// pickTVRow draws one channel row: no poster — the number it has on the
// remote, the name, and what the guide says is on at this minute.
func (r *renderer) pickTVRow(b image.Rectangle, it vapick.Item) {
	num := "—"
	if it.Number > 0 {
		num = strconv.Itoa(it.Number)
	}
	nw := r.width(r.small, "000")
	r.text(r.small, num, b.Min.X+r.s(8), b.Min.Y+r.s(9), amber)
	tx := b.Min.X + r.s(8) + nw + r.s(12)
	room := b.Max.X - tx - r.s(8)
	r.text(r.body, r.fit(r.body, it.Title, room), tx, b.Min.Y+r.s(1), cream)
	if it.Now != "" {
		r.text(r.tiny, r.fit(r.tiny, it.Now, room), tx, b.Min.Y+r.s(20), dim)
	}
}

// pickSub is the row's second line: a film's year, an episode's place in its series, a series' word.
func pickSub(it vapick.Item) string {
	switch it.Kind {
	case "episode":
		said := fmt.Sprintf("S%02dE%02d", it.Season, it.Episode)
		if it.Show != "" {
			said += " · " + it.Show
		}
		return said
	case "show":
		return tr("ui_pick_series")
	}
	return it.Year
}

// pickTapped is where a tap landed on the list as it was last drawn: the × , or the row of the list
// the finger is on, or neither.
func (r *renderer) pickTapped(x, y int) (closeBtn bool, row int) {
	at := image.Pt(x, y)
	r.zmu.Lock()
	defer r.zmu.Unlock()
	if at.In(r.pickCloseAt.Inset(-r.s(6))) {
		return true, -1
	}
	for _, z := range r.pickZones {
		if at.In(z.r.Inset(-r.s(6))) {
			return false, z.row
		}
	}
	return false, -1
}
