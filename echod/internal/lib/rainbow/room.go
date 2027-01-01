package rainbow

import "image"

// Light is how far the light is on, 0 to 1, as of the frame Begin moved on: what a drawing laid over
// the turn with it (the display's face over the card) comes and goes by, so it never outstays the light.
func (s *Screen) Light() float64 { return s.vis }

// Room above the card, in design units: kept clear of the screen's top edge, where the light's sharp
// line runs, and a little away from the card's top, which bounces up as it comes in.
const (
	roomTop = nearD + 4
	roomGap = 10.0
)

// The card aside (SetAside), in design units: its width, its left margin, and the room beside it: the
// gap from the card and the margin at the screen's right edge, where the light runs.
const (
	asideW      = 340.0
	asideMargin = 34.0
	asideGap    = 14.0
	asideEdge   = 26.0
)

// SetAside puts the card at the left of the screen, narrower, leaving the room at its right (RoomBeside)
// for something drawn with the turn; or back in the middle. A card on the screen stays where it is
// until it has gone.
func (s *Screen) SetAside(on bool) {
	if !s.card.up() {
		s.card.aside = on
	}
}

// RoomBeside is the room on a screen w by h at the right of the card aside, from near the top edge to
// near the foot, clear of the light's sharp line.
func RoomBeside(w, h int) image.Rectangle {
	if w <= 0 || h <= 0 {
		return image.Rectangle{}
	}
	k := float64(w) / designW
	x0 := (asideMargin + asideW + asideGap) * k
	// Not image.Rect, which would swap the edges of a room that is not there into one that is.
	r := image.Rectangle{image.Pt(int(x0), int(roomTop*k)), image.Pt(int(float64(w)-asideEdge*k), int(float64(h)-roomTop*k))}
	if r.Dx() <= 0 || r.Dy() <= 0 {
		return image.Rectangle{}
	}
	return r
}

// RoomAbove is the room on a screen w by h between the top edge and the card's top, as wide as the
// card: where something drawn with the turn (the display's face) is over the page and clear of the
// card and its words, whatever their height, since the card grows only downward.
func RoomAbove(w, h int) image.Rectangle {
	if w <= 0 || h <= 0 {
		return image.Rectangle{}
	}
	k := float64(w) / designW
	top := (float64(h)/k/2 - cardTop) * k
	cx := float64(w) / 2
	r := image.Rectangle{image.Pt(int(cx-cardW*k/2), int(roomTop*k)), image.Pt(int(cx+cardW*k/2), int(top-roomGap*k))}
	if r.Dy() <= 0 {
		return image.Rectangle{}
	}
	return r
}
