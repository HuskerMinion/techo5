//go:build spot

package display

import (
	"image"
	"image/color"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// Shuffle and Repeat on the round face: a pair either side of the picture, level below it, each only when
// the Home Assistant player behind the page takes it. They sit clear of the picture, the song's words
// under it and the row of Done, play and the star.
const (
	shuffleX, repeatX, modeY, modeR = center - 112.0, center + 112.0, 256.0, 22.0
)

// onShuffle and onRepeat report whether a tap at x, y is on that button, with the same slack round it
// the speaker has.
func onShuffle(x, y int) bool { return onDisc(x, y, shuffleX, modeY, modeR+8) }

// onRepeat is the same, but where its slack meets the speaker's a tap belongs to the nearer of the two,
// so the two never take the same finger (the speaker is checked first elsewhere, and its slack reached
// into Repeat's).
func onRepeat(x, y int) bool {
	if !onDisc(x, y, repeatX, modeY, modeR+8) {
		return false
	}
	dx, dy := float64(x)-speakerX, float64(y)-speakerY
	rx, ry := float64(x)-repeatX, float64(y)-modeY
	return rx*rx+ry*ry <= dx*dx+dy*dy
}

func onDisc(x, y int, cx, cy, rad float64) bool {
	dx, dy := float64(x)-cx, float64(y)-cy
	return dx*dx+dy*dy <= rad*rad
}

// modeMark draws one of the two: dim while its mode is off, in the music's green while it is on, and a 1
// at the corner of Repeat when it repeats one song.
func (r *roundRenderer) modeMark(cx float64, icon string, on, one, pressed bool) {
	button, col := color.RGBA{36, 42, 52, 255}, colText
	if on {
		button, col = colMusic, color.RGBA{16, 20, 26, 255}
	}
	r.discAt(cx, modeY, modeR, r.pressTinted(pressed, button, colText))
	side := 26
	r.mdiIconIn(icon, image.Rect(int(cx)-side/2, int(modeY)-side/2, int(cx)+side/2, int(modeY)+side/2), side, col)
	if one {
		// A filled badge with a 1 drawn as strokes (a stem and a flag), not the font's, whose foot makes it an L.
		bx, by := cx+modeR-1, modeY-modeR+1
		ink := color.RGBA{16, 20, 26, 255}
		r.discAt(bx, by, 13, colText)
		r.line(bx+1, by-8, bx+1, by+8, 3.5, ink)
		r.line(bx-5, by-3, bx+1, by-8, 3.5, ink)
	}
}

// modeMarks draws the buttons the page has.
func (r *roundRenderer) modeMarks(m home.PlayModes) {
	at := r.press.at
	if m.ShuffleShown() {
		r.modeMark(shuffleX, "shuffle-variant", m.Shuffle, false, r.press.on && onShuffle(at.X, at.Y))
	}
	if m.RepeatShown() {
		r.modeMark(repeatX, "repeat", m.Repeat == home.RepeatAll || m.Repeat == home.RepeatOne, m.Repeat == home.RepeatOne,
			r.press.on && onRepeat(at.X, at.Y))
	}
}
