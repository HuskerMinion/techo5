//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vapick"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
)

// The picker page: what was searched, a × to put it away, and the rows to tap (pick.go). In the
// Show 5's pixels, as every page is; r.s scales them to the panel.

const (
	pickRowH    = 82
	pickPosterW = 54
	pickPosterH = 80
	pickTop     = 140 // the first row's top, under the title and the words that were said
	pickFoot    = 44  // the counter's line along the foot
	pickClose   = 56  // the × 's side

	// The channel grid: three across, big logos, one card per channel, a
	// page at a time. Fewer per page is the price of a logo you can read.
	pickTVCols  = 3
	pickTVCellH = 200
	pickTVGap   = 12

	// The «what's on» table: a logo column and a program column. The row is
	// two lines tall and both columns center against those two lines.
	pickNowRowH  = 96
	pickNowLogoW = 170

	// Continue-watching wears the same suit but taller: the poster is the
	// point, and two big ones beat four small ones on a Show 5.
	pickContRowH = 145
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

// pickTVGrid is the channel grid: three across, as many rows as fit between
// the title and the counter's line. One swipe turns one whole page of it.
func (r *renderer) pickTVGrid() (cols, rows int) {
	rows = (r.h - r.s(pickTop) - r.s(pickFoot)) / r.s(pickTVCellH)
	if rows < 1 {
		rows = 1
	}
	return pickTVCols, rows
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

	from := s.pickFrom
	var zones []pickZone
	visible := r.pickRows()
	rowH := r.s(pickRowH)
	to := from + visible
	if to > len(d.Items) {
		to = len(d.Items)
	}

	switch {
	case d.TVNow, d.Cont:
		// The table: logo (or poster) on the left, the program and its
		// hours on the right, one channel per row. «Seguir viendo» wears
		// the same suit but taller rows: poster left, title and its line
		// right, and a progress bar under the words.
		h := pickNowRowH
		if d.Cont {
			h = pickContRowH
		}
		visible = r.pickTableRows(h)
		rowH = r.s(h)
		to = from + visible
		if to > len(d.Items) {
			to = len(d.Items)
		}
		y := r.s(pickTop)
		for i := from; i < to; i++ {
			row := image.Rect(r.margin, y, r.w-r.margin, y+rowH-r.s(6))
			r.pickNowRow(row, d.Items[i])
			zones = append(zones, pickZone{r: row, row: i})
			y += rowH
		}
	case len(d.Items) > 0 && d.Items[0].Kind == "channel":
		// The channel grid: three across, as many rows as fit, one card per
		// channel. A page is the whole grid, and a swipe turns pages.
		cols, rows := r.pickTVGrid()
		visible = cols * rows
		to = from + visible
		if to > len(d.Items) {
			to = len(d.Items)
		}
		cw := (r.w - 2*r.margin - (cols-1)*r.s(pickTVGap)) / cols
		ch := r.s(pickTVCellH)
		for i := from; i < to; i++ {
			c, rw := (i-from)%cols, (i-from)/cols
			x := r.margin + c*(cw+r.s(pickTVGap))
			y := r.s(pickTop) + rw*(ch+r.s(pickTVGap))
			cell := image.Rect(x, y, x+cw, y+ch)
			r.pickTVCell(cell, d.Items[i])
			zones = append(zones, pickZone{r: cell, row: i})
		}
	default:
		y := r.s(pickTop)
		for i := from; i < to; i++ {
			it := d.Items[i]
			row := image.Rect(r.margin, y, r.w-r.margin, y+rowH-r.s(6))
			r.pickRow(row, it)
			zones = append(zones, pickZone{r: row, row: i})
			y += rowH
		}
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

// pickTVCell draws one grid card: the logo, big, alone — words over a logo
// only muddy it. A channel without a logo wears its name instead, centered,
// so every card says something.
func (r *renderer) pickTVCell(b image.Rectangle, it vapick.Item) {
	r.roundFill(b, float64(r.s(12)), shift(walnut, 10), shift(walnut, 6))
	inner := b.Inset(r.s(16))
	if it.Logo != nil {
		r.drawFitted(inner, it.Logo)
		return
	}
	name := it.Title
	if it.Number > 0 {
		name = strconv.Itoa(it.Number) + " · " + it.Title
	}
	name = r.fit(r.body, name, inner.Dx())
	nw := r.width(r.body, name)
	r.text(r.body, name, inner.Min.X+(inner.Dx()-nw)/2, inner.Min.Y+(inner.Dy()-r.s(26))/2, cream)
}

// drawFitted puts a picture inside a box at its own shape, centered: a logo
// is never cropped, whatever the channel drew for it.
func (r *renderer) drawFitted(box image.Rectangle, img *image.RGBA) {
	ib := img.Bounds()
	if ib.Empty() || box.Dx() <= 0 || box.Dy() <= 0 {
		return
	}
	sc := math.Min(float64(box.Dx())/float64(ib.Dx()), float64(box.Dy())/float64(ib.Dy()))
	w := max(1, int(float64(ib.Dx())*sc+0.5))
	h := max(1, int(float64(ib.Dy())*sc+0.5))
	x := box.Min.X + (box.Dx()-w)/2
	y := box.Min.Y + (box.Dy()-h)/2
	picscale.CatmullRom.Scale(r.dst, image.Rect(x, y, x+w, y+h), img, ib, draw.Over)
}

// pickTableRows is how many table rows of the given height fit between the
// title and the counter's line.
func (r *renderer) pickTableRows(h int) int {
	if n := (r.h - r.s(pickTop) - r.s(pickFoot)) / r.s(h); n > 0 {
		return n
	}
	return 1
}

// pickNowRow draws one row of the «what's on» table: the logo on the left
// spanning both lines and centered against them, the program it is airing
// on the first line, and the channel, the episode when the guide has one
// and the hours it runs on the second. A hairline under each row makes it
// read as a table.
func (r *renderer) pickNowRow(b image.Rectangle, it vapick.Item) {
	box := image.Rect(b.Min.X, b.Min.Y, b.Min.X+r.s(pickNowLogoW), b.Max.Y)
	pic := it.Logo
	if pic == nil {
		pic = it.Poster // continue rows carry a poster, not a channel logo
	}
	if pic != nil {
		r.drawFitted(box, pic)
	} else {
		num := "—"
		if it.Number > 0 {
			num = strconv.Itoa(it.Number)
		}
		nw := r.width(r.body, num)
		r.text(r.body, num, box.Min.X+(box.Dx()-nw)/2, b.Min.Y+(b.Dy()-r.s(26))/2, amber)
	}
	tx := box.Max.X + r.s(16)
	room := b.Max.X - tx
	prog := it.Now
	if it.Cont {
		prog = it.Title
	}
	if prog == "" {
		prog = "—"
	}
	// the two lines as one block — the program's 42 px and the small info
	// line's 26 — pushed below the row's middle: on the panel the eye reads
	// the pair high otherwise, and the logo, which fills the row, wants its
	// words under its own middle, not above it. The program line rides low
	// within the block, close under it the info line: the pair reads as one
	// thought beside the logo's middle.
	top := b.Min.Y + (b.Dy()-r.s(72))/2 + r.s(10)
	r.text(r.body, r.fit(r.body, prog, room), tx, top+r.s(22), cream)
	second := nowExtra(it)
	if it.Cont {
		second = contExtra(it)
	}
	r.text(r.tiny, r.fit(r.tiny, second, room), tx, top+r.s(46), dim)
	if it.Cont && it.Duration > 0 {
		// the row's progress: a thin bar along its bottom, filled to where
		// it was left, with the percentage at the right end
		frac := float64(it.Start) / float64(it.Duration)
		if frac > 1 {
			frac = 1
		}
		if frac < 0 {
			frac = 0
		}
		bar := image.Rect(tx, b.Max.Y-r.s(10), b.Max.X, b.Max.Y-r.s(6))
		draw.Draw(r.dst, bar, image.NewUniform(shift(walnut, 40)), image.Point{}, draw.Src)
		filled := bar.Min
		filled.X = bar.Min.X + int(frac*float64(bar.Dx()))
		draw.Draw(r.dst, image.Rect(bar.Min.X, bar.Min.Y, filled.X, bar.Max.Y),
			image.NewUniform(amber), image.Point{}, draw.Src)
		pct := fmt.Sprintf("%d%%", int(frac*100+0.5))
		w := r.width(r.micro, pct)
		r.text(r.micro, pct, b.Max.X-w, top+r.s(46), amber)
	}
	draw.Draw(r.dst, image.Rect(b.Min.X, b.Max.Y, b.Max.X, b.Max.Y+r.s(2)),
		image.NewUniform(shift(walnut, 26)), image.Point{}, draw.Src)
}

// contExtra is a continue-watching row's second line: the series it belongs
// to with its season and episode, and the minutes watched over the total.
func contExtra(it vapick.Item) string {
	var parts []string
	if it.Kind == "episode" {
		said := fmt.Sprintf("T%02d·E%02d", it.Season, it.Episode)
		if it.Show != "" {
			said = it.Show + " " + said
		}
		parts = append(parts, said)
	} else if it.Show != "" {
		parts = append(parts, it.Show)
	}
	if it.Duration > 0 {
		parts = append(parts, fmt.Sprintf("%d de %d min",
			it.Start/60, (it.Duration+30)/60))
	}
	return strings.Join(parts, " · ")
}

// nowExtra is the row's second line: the channel, the episode when the
// guide names one, and the hours the program runs.
func nowExtra(it vapick.Item) string {
	parts := []string{it.Title}
	if sub := cleanSub(it.NowSub); sub != "" && !strings.EqualFold(sub, it.Now) {
		parts = append(parts, sub)
	}
	if hrs := nowHours(it); hrs != "" {
		parts = append(parts, hrs)
	}
	return strings.Join(parts, " · ")
}

// cleanSub is the episode's name out of the guide's sub_title, which packs
// «episode | year | rating» into one string. What is left when the packing
// is stripped: nothing counts as an episode name if only a year or a rating
// was there.
func cleanSub(s string) string {
	s = strings.TrimSpace(strings.Split(s, "|")[0])
	if s == "" || strings.ContainsAny(s, "★⑫⑯") {
		return ""
	}
	if _, err := strconv.Atoi(s); err == nil {
		return ""
	}
	return s
}

// nowHours is «18:30 – 20:15» for the program on, empty when the guide is quiet.
func nowHours(it vapick.Item) string {
	if it.NowStart == 0 || it.NowEnd == 0 {
		return ""
	}
	return time.Unix(it.NowStart, 0).Format("15:04") + " – " + time.Unix(it.NowEnd, 0).Format("15:04")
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
