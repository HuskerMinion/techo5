//go:build !dot && !spot

package display

import (
	"image"
	"image/color"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// Shuffle and Repeat on the now-playing row: Shuffle at its left end, Repeat at its right, each only
// when the Home Assistant player behind the page takes it (home.PlayModes). Audiobooks and podcasts
// have neither. With neither shown the row is the one it always was.

// modes is the shuffle and repeat the page shows buttons for.
func (s scene) modes() home.PlayModes {
	if s.spoken {
		return home.PlayModes{}
	}
	return s.radio.Modes
}

// musicRow is the foot's row of music buttons: Shuffle, back, play or pause, forward, Repeat and the
// speaker, left to right, with an empty rectangle for each of Shuffle and Repeat the page has no button
// for. Drawing and touch both take their places from it. With neither button the back, play, forward and
// speaker are where musicButtons and volumeButton put them.
func (r *renderer) musicRow(modern bool, m home.PlayModes, libraryWord string) (shuf, back, play, next, vol, rep image.Rectangle) {
	showShuf, showRep := m.ShuffleShown(), m.RepeatShown()
	if !showShuf && !showRep {
		back, play, next = r.musicButtons(modern)
		return image.Rectangle{}, back, play, next, r.volumeButton(modern, libraryWord), image.Rectangle{}
	}
	// What the row is made of, left to right: true for a round button, false for one of the three pills.
	var kinds []bool
	if showShuf {
		kinds = append(kinds, true)
	}
	kinds = append(kinds, false, false, false)
	if showRep {
		kinds = append(kinds, true)
	}
	kinds = append(kinds, true)

	var y, round, pill, gap, left, right int
	if modern {
		_, details := r.modernMusicLayout()
		round, pill, gap = r.s(62), r.s(62), r.s(24)
		y = r.h/2 + r.s(105)
		left, right = details.Min.X, details.Max.X
	} else {
		round, pill, gap = r.s(54), r.s(96), r.s(14)
		y = r.h - r.s(26) - round
		left = r.favButton().Max.X + r.s(12)
		right = r.w - r.margin
		if libraryWord != "" {
			right = r.libraryButton(libraryWord, false).Min.X - r.s(12)
		} else {
			right -= r.s(130) // the corner's "playing" word
		}
	}
	span := right - left
	width := func() int {
		w := (len(kinds) - 1) * gap
		for _, c := range kinds {
			if c {
				w += round
			} else {
				w += pill
			}
		}
		return w
	}
	// Too wide for the room: the gaps close up first, then the pills narrow.
	if width() > span {
		gap = max(r.s(10), gap-(width()-span+len(kinds)-2)/(len(kinds)-1))
	}
	if width() > span && !modern {
		pill = max(r.s(60), pill-(width()-span+2)/3)
	}
	h := round
	x := (r.w - width()) / 2
	if modern {
		x = left + (span-width())/2
	}
	x = max(min(x, right-width()), left)
	at := func(isRound bool) image.Rectangle {
		w := pill
		if isRound {
			w = h
		}
		b := image.Rect(x, y, x+w, y+h)
		x += w + gap
		return b
	}
	if showShuf {
		shuf = at(true)
	}
	back, play, next = at(false), at(false), at(false)
	if showRep {
		rep = at(true)
	}
	vol = at(true)
	return
}

// modeButton draws Shuffle or Repeat as the page's own button: dim while the mode is off, in the accent
// while it is on. A repeat of one song has a small 1 at the corner.
func (r *renderer) modeButton(b image.Rectangle, icon string, on, one, modern bool) {
	var col color.RGBA
	if modern {
		surface, quiet, accent := color.RGBA{32, 42, 54, 255}, color.RGBA{174, 188, 201, 255}, color.RGBA{163, 226, 211, 255}
		fill, col := surface, quiet
		if on {
			fill, col = mix(surface, accent, 0.30), accent
		}
		r.roundRect(b, b.Dy()/2, r.pressFill(b, fill, col))
		r.iconIn(b, icon, 28, col)
		if one {
			r.modeBadge(b, col)
		}
		return
	}
	style := btnSecondary
	if on {
		style = btnPrimary
	}
	col = r.buttonFace(b, float64(b.Dy())/2, style)
	r.iconIn(b, icon, 28, col)
	if one {
		r.modeBadge(b, col)
	}
}

// modeBadge is the 1 at the corner of Repeat when it repeats one song.
func (r *renderer) modeBadge(b image.Rectangle, col color.RGBA) {
	r.text(r.micro, "1", b.Max.X-r.s(19), b.Min.Y+r.s(19), col)
}

// drawModes draws the Shuffle and Repeat buttons the page has.
func (r *renderer) drawModes(s scene, shuf, rep image.Rectangle) {
	m := s.modes()
	if m.ShuffleShown() {
		r.modeButton(shuf, "shuffle-variant", m.Shuffle, false, s.modernMusic)
	}
	if m.RepeatShown() {
		r.modeButton(rep, "repeat", m.Repeat != home.RepeatOff && m.Repeat != "", m.Repeat == home.RepeatOne, s.modernMusic)
	}
}
