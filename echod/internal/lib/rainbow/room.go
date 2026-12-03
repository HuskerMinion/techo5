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
	r := image.Rect(int(cx-cardW*k/2), int(roomTop*k), int(cx+cardW*k/2), int(top-roomGap*k))
	if r.Dy() <= 0 {
		return image.Rectangle{}
	}
	return r
}
