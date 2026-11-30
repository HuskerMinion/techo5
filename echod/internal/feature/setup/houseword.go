package setup

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"html"
	"net/http"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
)

// Adding a device to the house from this one, by handing it the house word (feature/houseword, #786), in
// the Announcements card next to the word itself. A device with the word lists the devices nearby that
// have none, each with Add to this house, and while it is adding one shows the code, and Send once the
// new device has allowed it; a device with no word shows an offer made to it, with its code. Either
// side looks again by itself while the card is open (houseState), so nobody has to reload to see the
// other device move.

func init() {
	routes["/setup/house/state"] = (*Feature).houseState
	watching["/setup/house/state"] = true
}

// handover is everything the card's part for the handover shows, gathered once: the page draws it,
// and houseState says whether it has changed since.
type handover struct {
	word bool
	// The house's side.
	giving houseword.Giving
	nearby []houseword.Near
	// The new device's side.
	offer    houseword.Ask
	joinOpen string
	collided bool
}

// handoverNow is the handover as it stands. On the house's side it asks the device being added whether
// it has been allowed yet (houseword's Check), and has the network looked at (Nearby).
func handoverNow(word string) handover {
	h := houseword.Get()
	if word == "" {
		s := handover{offer: h.Offer(), collided: h.Collided()}
		if until := h.JoinUntil(); !until.IsZero() {
			s.joinOpen = until.Local().Format("3:04 PM")
		}
		return s
	}
	h.Check(context.Background())
	return handover{word: true, giving: h.Giving(), nearby: h.Nearby()}
}

// key names what the part shows, for the page to know when to draw it again.
func (s handover) key() string {
	h := fnv.New64a()
	fmt.Fprintf(h, "%+v", s)
	return fmt.Sprintf("%016x", h.Sum64())
}

// waits is whether something on the part can move by itself: on a device with the word, a new device
// can be opened to join at any time and is then listed within seconds, so its open card looks again
// (for five minutes, and the network at most every ten seconds: LookNow); on one without, while it is
// open to join or offered the word. The key changes only with what the part shows, so the card is
// drawn again only then.
func (s handover) waits() bool {
	return s.word || s.offer.Up() || s.joinOpen != ""
}

// houseState is what the card polls while it is open: the key of what the handover part shows now.
// It is not the page being used (watching): the card stops asking after a few minutes.
func (f *Feature) houseState(w http.ResponseWriter, r *http.Request) {
	if _, in := f.session(r); !in {
		http.Error(w, tr("web_houseword_not_let_in"), http.StatusForbidden)
		return
	}
	s := handoverNow(config.Get().Home.HouseWord)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	fmt.Fprintf(w, `{"key":%q}`+"\n", s.key())
}

// lookAgain is the script that draws the card again once what the part shows has changed: it asks every
// three seconds while the card is open, for five minutes, and never while the house word is being typed.
func lookAgain(w http.ResponseWriter, key string) {
	fmt.Fprintf(w, `<script>(function(){var k=%q,u=%q,n=0,t=setInterval(async function(){
	 if(++n>100){clearInterval(t);return}
	 var c=document.getElementById('sec-house'),i=document.getElementById('word');
	 if((c&&!c.open)||(i&&(i===document.activeElement||i.value!==i.defaultValue)))return;
	 try{var r=await fetch('/setup/house/state',{cache:'no-store'});if(!r.ok)return;var s=await r.json();
	 if(s.key===k)return;clearInterval(t);
	 if(location.pathname+location.search===u.split('#')[0])location.reload();else location.replace(u)}catch(e){}},3000)})();</script>`,
		key, back("house", "", ""))
}

// handoverPart is the card's part for handing the word over, on either side.
func handoverPart(w http.ResponseWriter, token, word string) {
	s := handoverNow(word)
	if s.word {
		givingPart(w, token, s)
	} else {
		offerPart(w, token, s)
	}
	if s.waits() {
		lookAgain(w, s.key())
	}
}

// givingPart is the house's side: the device being added, and the devices that can be. Send is there
// only once the new device has said it was allowed: before that it could only be pressed without the
// codes having been compared.
func givingPart(w http.ResponseWriter, token string, s handover) {
	g := s.giving
	if g.Up() {
		dev := html.EscapeString(g.Device)
		fmt.Fprintf(w, `<p class="note">%s</p>%s`,
			trf("web_houseword_adding_s_s_s", dev, html.EscapeString(g.Address), html.EscapeString(g.Code)),
			posingNote(g.Device, g.Others, g.Was))
		if g.Allowed {
			fmt.Fprintf(w, `<p class="note">%s</p>
			 <form method="post" action="/setup/save" class="btns">`, trf("web_houseword_allowed_there_s_s", dev, dev))
			hidden(w, token, "house-send")
			fmt.Fprintf(w, `<button type="submit">%s</button></form>`, tr("web_houseword_codes_match_send"))
		} else {
			fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_houseword_not_allowed_yet_s", dev))
		}
		fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns">`)
		hidden(w, token, "house-cancel")
		fmt.Fprintf(w, `<button type="submit">%s</button></form>
		 <p class="note">%s</p>`, tr("web_cancel"), trf("web_houseword_offer_ends_s", g.Until.Local().Format("3:04 PM")))
	}
	for _, d := range s.nearby {
		if strings.EqualFold(d.Name, g.Device) {
			continue
		}
		fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns">`)
		hidden(w, token, "house-add")
		fmt.Fprintf(w, `<input type="hidden" name="device" value="%s"><input type="hidden" name="at" value="%s"><span>%s</span> <button type="submit">%s</button></form>%s`,
			html.EscapeString(d.Name), html.EscapeString(d.Address),
			trf("web_houseword_new_nearby_s_s", html.EscapeString(d.Name), html.EscapeString(d.Address)),
			tr("web_houseword_add_to_house"), posingNote(d.Name, d.Others, d.Was))
	}
}

// posingNote warns of a device that may not be the one it says it is: another record on the network
// answering to its name, or its name heard at another address a few minutes ago. A device posing as the
// new one shows that way, and it would be handed the word.
func posingNote(name string, others []string, was string) string {
	n := html.EscapeString(name)
	out := ""
	if len(others) > 0 {
		out += `
		 <div class="banner bad">` + trf("web_houseword_another_answers_s_s", n, html.EscapeString(strings.Join(others, ", "))) + `</div>`
	}
	if was != "" {
		out += `
		 <div class="banner bad">` + trf("web_houseword_was_elsewhere_s_s", n, html.EscapeString(was)) + `</div>`
	}
	return out
}

// offerPart is the new device's side, which has no word: an offer of the word made to it, the code as
// large as anything on the page, or a way to open it to one.
func offerPart(w http.ResponseWriter, token string, s handover) {
	a := s.offer
	if !a.Up() {
		if s.joinOpen != "" {
			fmt.Fprintf(w, `<p class="note">%s</p>%s
			 <form method="post" action="/setup/save" class="btns">`, trf("web_houseword_open_to_join_s", s.joinOpen), fallbackNote())
			hidden(w, token, "house-join-stop")
			fmt.Fprintf(w, `<button type="submit">%s</button></form>`, tr("web_stop"))
			return
		}
		if s.collided {
			fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_houseword_two_offers"))
		}
		fmt.Fprintf(w, `<p class="note">%s</p>%s
		 <form method="post" action="/setup/save" class="btns">`, tr("web_houseword_or_join"), fallbackNote())
		hidden(w, token, "house-join")
		fmt.Fprintf(w, `<button type="submit">%s</button></form>`, tr("web_houseword_join_a_house"))
		return
	}
	from := html.EscapeString(a.From)
	fmt.Fprintf(w, `<p class="note">%s</p>
	 <p style="font-size:2.4em;font-weight:bold;letter-spacing:.08em;margin:.2em 0">%s</p>`,
		trf("web_houseword_offers_s_s", from, html.EscapeString(a.Address)), html.EscapeString(a.Code))
	switch {
	case a.Doubled:
		fmt.Fprintf(w, `<div class="banner bad">%s</div>`,
			trf("web_houseword_offer_doubled_s_s_s", from, from, html.EscapeString(a.Address)))
	case a.Elsewhere:
		fmt.Fprintf(w, `<div class="banner bad">%s</div>`,
			trf("web_houseword_offer_elsewhere_s_s_s", from, html.EscapeString(a.Address), from))
	}
	switch {
	case a.Allowed:
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_houseword_allowed_waiting_s", from))
	case hasScreen:
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_houseword_tap_allow_s", from))
	default:
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_houseword_press_button_s", from))
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns">`)
	hidden(w, token, "house-decline")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><button type="submit">%s</button></form>`,
		html.EscapeString(a.ID), tr("web_houseword_decline"))
}

// fallbackNote is the way nothing on the network can get in the way of: anything there can keep a join
// from finishing, by offering at the same time, and typing the word needs nothing from it.
func fallbackNote() string {
	return `
		 <p class="note">` + tr("web_houseword_fallback") + `</p>`
}

// saveHandover is one of the handover's buttons: Add, Send, Cancel or Decline. at is the address Add
// was shown next to.
func saveHandover(ctx context.Context, what, device, at, id string) string {
	h := houseword.Get()
	ctx = context.WithoutCancel(ctx) // a tab closed while the other device answers does not stop it half way
	switch what {
	case "house-add":
		if _, err := h.Add(ctx, strings.TrimSpace(device), strings.TrimSpace(at)); err != nil {
			return err.Error()
		}
	case "house-send":
		switch err := h.Send(ctx); {
		case errors.Is(err, houseword.ErrNotAllowed):
			return tr("web_houseword_send_not_allowed")
		case errors.Is(err, houseword.ErrEnded):
			return tr("web_houseword_send_ended")
		case err != nil:
			return trf("web_houseword_not_sent_s", err.Error())
		}
	case "house-cancel":
		h.CancelAdd(ctx)
	case "house-join":
		if !h.OpenJoin() {
			return tr("web_houseword_has_word_already")
		}
	case "house-join-stop":
		h.CloseJoin()
	case "house-decline":
		if !h.Decline(id) {
			return tr("web_houseword_offer_gone")
		}
	}
	return ""
}
