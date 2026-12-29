//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
)

// The frames that draw only the words fading in. The Spot draws every frame whole.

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
