//go:build !dot && !spot

package display

import "fmt"

// The page that answers an offer of the house word from another device (feature/houseword): which device
// offers it, and the code to find on that device's setup page, over the same two answers as a browser
// asking to be let in. The code is the point of the page, so it is the largest thing on it.

func (r *renderer) joinPage(s scene) {
	j := s.join
	w := r.w - 2*r.margin
	r.text(r.title, tr("ui_house_word"), r.margin, r.s(96), amber)
	r.text(r.body, r.clipTo(r.body, fmt.Sprintf(tr("ui_house_word_from"), j.From), w), r.margin, r.s(152), cream)
	r.text(r.small, r.clipTo(r.small, tr("ui_house_word_hint"), w), r.margin, r.s(194), dim)
	r.text(r.big, j.Code, r.margin, r.s(302), amber)

	no, yes := r.actionHalves()
	rad := float64(r.s(actionRadius))
	mid := (no.Min.Y + no.Max.Y) / 2

	fg := r.buttonFace(no, rad, btnSecondary)
	r.text(r.body, tr("not_now"), no.Min.X+(no.Dx()-r.width(r.body, tr("not_now")))/2, mid+r.s(14), fg)

	fg = r.buttonFace(yes, rad, btnPrimary)
	r.text(r.title, tr("ui_allow"), yes.Min.X+(yes.Dx()-r.width(r.title, tr("ui_allow")))/2, mid+r.s(16), fg)
}
