//go:build spot

package display

import "fmt"

// The face that answers an offer of the house word from another device (feature/houseword): the code to
// find on that device's setup page, large, and the two answers where a browser asking to be let in has
// them. Above, the address it came from, or that it is not where the device of that name is, or that two
// devices answer to the name; below, to
// allow only an offer somebody asked for.

func (r *roundRenderer) joinFace(s roundScene) {
	j := s.join
	from := []rune(j.From)
	if len(from) > 14 {
		from = append(from[:13], '…')
	}
	switch {
	case j.Doubled:
		r.centered(r.small, tr("ui_house_word_doubled_spot"), 80, colAccent)
	case j.Elsewhere:
		r.centered(r.small, tr("ui_house_word_elsewhere_spot"), 80, colAccent)
	default:
		addr := []rune(j.Address)
		if len(addr) > 22 {
			addr = append(addr[:21], '…')
		}
		r.centered(r.small, fmt.Sprintf(tr("ui_house_word_sent_from"), string(addr)), 80, colDim)
	}
	r.centered(r.small, fmt.Sprintf(tr("ui_house_word_from_spot"), string(from)), 112, colDim)
	r.centered(r.title, j.Code, 172, colText)
	r.centered(r.small, tr("ui_house_word_hint_spot"), 212, colDim)

	fc := r.faces()
	right := func(label string) int { return center + (r.paint.width(fc.button, label)+44)/2 }
	notNow, allow := tr("not_now"), tr("ui_allow")
	r.pillButton(right(notNow), askNoY, notNow, btnSecondary)
	r.pillButton(right(allow), askYesY, allow, btnPrimary)
	r.centered(r.small, tr("ui_house_word_add_first_spot"), 416, colDim)
}
