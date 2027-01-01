//go:build !dot && !spot

package display

import "fmt"

// The page that answers an offer of the house word from another device (feature/houseword): which device
// offers it, and the code to find on that device's setup page, over the same two answers as a browser
// asking to be let in. The code is the point of the page, so it is the largest thing on it. Beside the
// title, the address the offer came from; an offer from somewhere the device of that name is not, or
// whose name two devices answer to, says so in place of the hint; and where there is room, to decline an offer nobody asked for: anything on the
// network can make one.

func (r *renderer) joinPage(s scene) {
	j := s.join
	w := r.w - 2*r.margin
	title := tr("ui_house_word")
	r.text(r.title, title, r.margin, r.s(96), amber)
	// Where it came from goes beside the title, at the right: under the code there is no room on a Show 5.
	if room := w - r.width(r.title, title) - r.s(24); room > 0 {
		from := r.clipTo(r.small, fmt.Sprintf(tr("ui_house_word_sent_from"), j.Address), room)
		r.text(r.small, from, r.w-r.margin-r.width(r.small, from), r.s(96), dim)
	}
	r.text(r.body, r.clipTo(r.body, fmt.Sprintf(tr("ui_house_word_from"), j.From), w), r.margin, r.s(152), cream)
	switch {
	case j.Doubled:
		r.text(r.small, r.clipTo(r.small, fmt.Sprintf(tr("ui_house_word_doubled"), j.From), w), r.margin, r.s(194), amber)
	case j.Elsewhere:
		r.text(r.small, r.clipTo(r.small, fmt.Sprintf(tr("ui_house_word_elsewhere"), j.From), w), r.margin, r.s(194), amber)
	default:
		r.text(r.small, r.clipTo(r.small, tr("ui_house_word_hint"), w), r.margin, r.s(194), dim)
	}
	r.text(r.big, j.Code, r.margin, r.s(302), amber)

	no, yes := r.actionHalves()
	// To decline an offer nobody asked for, under the code where the screen has room for it.
	if y := r.s(360); y+r.s(8) < no.Min.Y {
		r.text(r.small, r.clipTo(r.small, tr("ui_house_word_add_first"), w), r.margin, y, dim)
	}
	rad := float64(r.s(actionRadius))
	mid := (no.Min.Y + no.Max.Y) / 2

	fg := r.buttonFace(no, rad, btnSecondary)
	r.text(r.body, tr("not_now"), no.Min.X+(no.Dx()-r.width(r.body, tr("not_now")))/2, mid+r.s(14), fg)

	fg = r.buttonFace(yes, rad, btnPrimary)
	r.text(r.title, tr("ui_allow"), yes.Min.X+(yes.Dx()-r.width(r.title, tr("ui_allow")))/2, mid+r.s(16), fg)
}
