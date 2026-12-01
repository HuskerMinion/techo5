//go:build !dot && !spot

package display

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vapick"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The Video Assistant picker (render_pick.go): a search whose rows are chosen by a finger, full
// screen over the clock, the dashboards and the deck, and over a video that keeps its sound playing
// underneath. A call, a ring, the PIN pad, a browser asking for the setup page and a video waiting
// to be allowed go over it, as they go over everything; a voice turn shows its cue over it too, and
// the list stays where it was under it.
//
// The list itself lives in feature/vapick: the screen reads it every frame and hands back taps.
// Scrolling is the screen's own: pickFrom is the first row drawn, and a swipe moves it.

// pickScene reads the list in and carries the scroll position through: pickFrom is the first row
// drawn, kept between frames while the same list is up and reset when a new one replaces it.
func (d *Display) pickScene(s *scene, now time.Time) {
	st := vapick.Get().State()
	s.showPick = st.Showing
	s.pick = st
	d.mu.Lock()
	if !st.Showing || st.Query != d.pickQuery {
		d.pickQuery, d.pickFrom = st.Query, 0
	}
	s.pickFrom = d.pickFrom
	d.mu.Unlock()
}

// pickVisible is how many rows fit on the page at the panel's size.
func (d *Display) pickVisible() int {
	if d.r == nil {
		return 3
	}
	st := vapick.Get().State()
	switch {
	case st.Cont:
		return d.r.pickTableRows(pickContRowH)
	case st.TVNow:
		return d.r.pickTableRows(pickNowRowH)
	case len(st.Items) > 0 && st.Items[0].Kind == "channel":
		cols, rows := d.r.pickTVGrid()
		return cols * rows
	}
	return d.r.pickRows()
}

// pickStep is how far a swipe moves: a whole page in the channel grid, one
// row everywhere else — ninety-odd channels turn two rows at a time in the
// grid, and the «what's on» table reads row by row.
func (d *Display) pickStep() int {
	st := vapick.Get().State()
	if !st.TVNow && len(st.Items) > 0 && st.Items[0].Kind == "channel" {
		return d.pickVisible()
	}
	return 1
}

// pickGesture is a finger on the picker: a row plays that one, the × closes the list, and a swipe
// moves the rows. Only what the frame last drew answers, as on the video controls.
func (d *Display) pickGesture(g touch.Gesture) {
	if d.r == nil {
		return
	}
	switch g.Kind {
	case touch.Tap:
		if closeBtn, row := d.r.pickTapped(g.X, g.Y); closeBtn {
			vapick.Get().Close()
		} else if row >= 0 {
			go vapick.Get().Tap(row)
		}
	case touch.SwipeUp:
		d.scrollPick(d.pickStep())
	case touch.SwipeDown:
		d.scrollPick(-d.pickStep())
	}
}

// scrollPick moves the first drawn row by rows, kept inside the list.
func (d *Display) scrollPick(rows int) {
	d.mu.Lock()
	from := d.pickFrom + rows
	d.mu.Unlock()
	if from < 0 {
		from = 0
	}
	if most := len(vapick.Get().State().Items) - d.pickVisible(); from > most {
		from = most
	}
	if from < 0 {
		from = 0
	}
	d.mu.Lock()
	d.pickFrom = from
	d.mu.Unlock()
	d.wake()
}
