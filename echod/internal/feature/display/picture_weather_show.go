//go:build !dot && !spot

package display

import "time"

// picturesAlone: the Show moves the weather over a picture alone between its whole frames, so it has to
// know that nothing else was drawn there.
const picturesAlone = true

// picturesAgain is a frame that only moves the weather: the pictures drawn again with it at now, and over
// what goes over the page anywhere on them. It says whether it could.
func (r *paint) picturesAgain(now time.Time, over func()) bool {
	w := &r.picSky
	if !w.moving || w.screen != r.dst.Rect {
		return false
	}
	w.advance(now)
	for _, k := range w.drawn {
		r.clipped(k.clip, func() {
			r.pictureFace(k.pic, k.p, k.pal)
			over()
		})
	}
	return true
}
