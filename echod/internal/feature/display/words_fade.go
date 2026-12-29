//go:build !dot

package display

import (
	"bytes"
	"image"

	"github.com/HuskerMinion/techo5/echod/internal/lib/xfade"
)

// The words over a slideshow photo (its date and place, the years ago, a collage's title) fade in once the
// photo is up (home.SlideshowWords, discussion 1351). The page is drawn without them and with them, and the
// pixels the two differ in are kept, with the shade under the words and their dark edge: a step of the fade
// is a blend of just those, and its frames draw nothing else (wordsAgain).

// wordsFade is what the renderer keeps while the words fade in.
type wordsFade struct {
	photo  *image.RGBA // the photo the rows were worked out over,
	second int64       // and the second: the clock over the photo changes with it
	rows   []wordsRow
	pix    []byte // each row's pixels without the words, then with them

	base  *image.RGBA // the page without the words, while the rows are worked out; kept until the fade is over
	line  []byte      // a row being blended
	short int         // how far short of there the words were last drawn, in 256ths
	used  bool        // the frame being drawn has words fading in
	alone bool        // the frames after it may draw only them (wordsSettle)
}

// wordsRow is the part of one row that the words change.
type wordsRow struct{ x0, x1, y int }

// begin is the start of a frame. What was kept goes once a frame had no words fading in.
func (f *wordsFade) begin() {
	if !f.used {
		*f = wordsFade{}
	}
	f.used, f.alone = false, false
}

// fadeWords draws a page over photo whose words are short 256ths of there: page draws it, with its words or
// without.
func (p *paint) fadeWords(short int, photo *image.RGBA, second int64, page func(words bool)) {
	if short <= 0 {
		page(true)
		return
	}
	f := &p.wordsFade
	f.used = true
	zones := len(p.pending)
	page(false)
	if f.photo != photo || f.second != second || photo == nil {
		if f.base == nil || f.base.Rect != p.dst.Rect || f.base.Stride != p.dst.Stride {
			f.base = &image.RGBA{Pix: make([]byte, len(p.dst.Pix)), Stride: p.dst.Stride, Rect: p.dst.Rect}
		}
		copy(f.base.Pix, p.dst.Pix)
		p.pending = p.pending[:zones] // drawn again, with its own places to tap
		page(true)
		f.differ(p.dst)
		f.photo, f.second = photo, second
	}
	f.lay(p.dst, short)
}

// differ works out the rows from the page with its words in dst and the one without in base.
func (f *wordsFade) differ(dst *image.RGBA) {
	f.rows, f.pix = f.rows[:0], f.pix[:0]
	w := 4 * dst.Rect.Dx()
	for y := dst.Rect.Min.Y; y < dst.Rect.Max.Y; y++ {
		i := dst.PixOffset(dst.Rect.Min.X, y)
		was, is := f.base.Pix[i:i+w], dst.Pix[i:i+w]
		if bytes.Equal(was, is) {
			continue
		}
		lo, hi := 0, w
		for bytes.Equal(was[lo:lo+4], is[lo:lo+4]) {
			lo += 4
		}
		for bytes.Equal(was[hi-4:hi], is[hi-4:hi]) {
			hi -= 4
		}
		f.rows = append(f.rows, wordsRow{x0: dst.Rect.Min.X + lo/4, x1: dst.Rect.Min.X + hi/4, y: y})
		f.pix = append(append(f.pix, was[lo:hi]...), is[lo:hi]...)
	}
}

// each hands on every row of dst the words change, with what is to be there when they are short of there.
func (f *wordsFade) each(dst *image.RGBA, short int, row func(dst, want []byte) bool) bool {
	pix := f.pix
	for _, r := range f.rows {
		n := 4 * (r.x1 - r.x0)
		without, with := pix[:n], pix[n:2*n]
		pix = pix[2*n:]
		want := with
		if short > 0 {
			if len(f.line) < n {
				f.line = make([]byte, 4*dst.Rect.Dx())
			}
			want = f.line[:n]
			xfade.Pix(want, without, with, uint32(256-min(short, 256)))
		}
		i := dst.PixOffset(r.x0, r.y)
		if !row(dst.Pix[i:i+n], want) {
			return false
		}
	}
	return true
}

// lay puts the words on dst as they are short of there.
func (f *wordsFade) lay(dst *image.RGBA, short int) {
	f.each(dst, short, func(d, want []byte) bool { copy(d, want); return true })
	f.short = short
}

// wordsSettle is the end of a frame drawn whole, on which only the words still move: whether the frames after
// it can draw them alone, which takes that nothing was drawn over them.
func (p *paint) wordsSettle() {
	f := &p.wordsFade
	f.alone = f.used && f.each(p.dst, f.short, bytes.Equal)
}

// wordsAgain draws the words alone, short of there, on the frame drawn last. It says whether it could; that
// is only within the second the frame was drawn whole in, over the same photo.
func (p *paint) wordsAgain(short int, photo *image.RGBA, second int64) bool {
	f := &p.wordsFade
	if !f.alone || f.photo != photo || f.second != second {
		return false
	}
	if short != f.short {
		f.lay(p.dst, short)
	}
	if short <= 0 {
		*f = wordsFade{} // they are there: the page kept is not needed again
	}
	return true
}
