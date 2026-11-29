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
		http.Error(w, "not let in", http.StatusForbidden)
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
		fmt.Fprintf(w, `<p class="note"><strong>Adding %s</strong>, at %s. The code is <strong>%s</strong>.</p>%s`,
			dev, html.EscapeString(g.Address), html.EscapeString(g.Code), posingNote(g.Device, g.Others, g.Was))
		if g.Allowed {
			fmt.Fprintf(w, `<p class="note"><strong>%s says it was allowed there.</strong> If its code was the same,
			 send the word. If nobody allowed it on %s just now, or the codes differ, cancel: something else
			 answered for it.</p>
			 <form method="post" action="/setup/save" class="btns">`, dev, dev)
			hidden(w, token, "house-send")
			fmt.Fprint(w, `<button type="submit">The codes match: send the word</button></form>`)
		} else {
			fmt.Fprintf(w, `<p class="note"><strong>%s has not allowed it yet.</strong> Check that it shows the same
			 code: on its screen, or on its setup page on a device with no screen. If it does, allow it there (tap
			 Allow, or press its action button while its ring pulses green); Send comes up here once it has. If the
			 codes differ, cancel: another device is in between.</p>`, dev)
		}
		fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns">`)
		hidden(w, token, "house-cancel")
		fmt.Fprintf(w, `<button type="submit">Cancel</button></form>
		 <p class="note">The offer ends at %s.</p>`, g.Until.Local().Format("3:04 PM"))
	}
	for _, d := range s.nearby {
		if strings.EqualFold(d.Name, g.Device) {
			continue
		}
		fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns">`)
		hidden(w, token, "house-add")
		fmt.Fprintf(w, `<input type="hidden" name="device" value="%s"><input type="hidden" name="at" value="%s"><span>New
		 device nearby: <strong>%s</strong>, at %s</span> <button type="submit">Add to this house</button></form>%s`,
			html.EscapeString(d.Name), html.EscapeString(d.Address), html.EscapeString(d.Name), html.EscapeString(d.Address),
			posingNote(d.Name, d.Others, d.Was))
	}
}

// posingNote warns of a device that may not be the one it says it is: another record on the network
// answering to its name, or its name heard at another address a few minutes ago. A device posing as the
// new one shows that way, and it would be handed the word.
func posingNote(name string, others []string, was string) string {
	n := html.EscapeString(name)
	out := ""
	if len(others) > 0 {
		out += fmt.Sprintf(`
		 <div class="banner bad"><strong>Another device on the network answers to %s too</strong>, at %s. One of
		  them may be posing as it: add it only once you know which is the new device, and check the code on
		  it.</div>`, n, html.EscapeString(strings.Join(others, ", ")))
	}
	if was != "" {
		out += fmt.Sprintf(`
		 <div class="banner bad"><strong>%s was at %s a few minutes ago.</strong> If it has not just restarted
		  or moved, something may be posing as it: check the code on the device itself.</div>`, n, html.EscapeString(was))
	}
	return out
}

// offerPart is the new device's side, which has no word: an offer of the word made to it, the code as
// large as anything on the page, or a way to open it to one.
func offerPart(w http.ResponseWriter, token string, s handover) {
	a := s.offer
	if !a.Up() {
		if s.joinOpen != "" {
			fmt.Fprintf(w, `<p class="note"><strong>Open to join a house until %s.</strong> On the setup page of a
			 device already in the house, press <strong>Add to this house</strong> next to this one. The code to
			 compare comes up here by itself.</p>%s
			 <form method="post" action="/setup/save" class="btns">`, s.joinOpen, fallbackNote)
			hidden(w, token, "house-join-stop")
			fmt.Fprint(w, `<button type="submit">Stop</button></form>`)
			return
		}
		if s.collided {
			fmt.Fprint(w, `<p class="note"><strong>Two offers of a house word came at once</strong>, so neither was
			 taken and this device stopped taking offers. Press <strong>Join a house</strong> again to retry, and Add
			 from one device only.</p>`)
		}
		fmt.Fprintf(w, `<p class="note">Or add this device from one already in the house, with nothing to type: press
		 <strong>Join a house</strong>, then, within three minutes, <strong>Add to this house</strong> next to this
		 device on the setup page of one in the house. Until then it takes no offer.</p>%s
		 <form method="post" action="/setup/save" class="btns">`, fallbackNote)
		hidden(w, token, "house-join")
		fmt.Fprint(w, `<button type="submit">Join a house</button></form>`)
		return
	}
	from := html.EscapeString(a.From)
	fmt.Fprintf(w, `<p class="note"><strong>%s</strong>, at %s, offers this device its house word. The code
	 is:</p>
	 <p style="font-size:2.4em;font-weight:bold;letter-spacing:.08em;margin:.2em 0">%s</p>`,
		from, html.EscapeString(a.Address), html.EscapeString(a.Code))
	switch {
	case a.Doubled:
		fmt.Fprintf(w, `<div class="banner bad"><strong>Another device on the network answers to %s too</strong>:
		 this offer may be from either. Decline it unless you know %s is the one at %s.</div>`,
			from, from, html.EscapeString(a.Address))
	case a.Elsewhere:
		fmt.Fprintf(w, `<div class="banner bad"><strong>%s is not at %s on the network</strong>, as far as this
		 device has heard: this offer may not be from it. Decline it, unless %s has just restarted or
		 moved.</div>`, from, html.EscapeString(a.Address), from)
	}
	switch {
	case a.Allowed:
		fmt.Fprintf(w, `<p class="note">Allowed. Waiting for %s to send the word.</p>`, from)
	case hasScreen:
		fmt.Fprintf(w, `<p class="note">Tap <strong>Allow</strong> on this device's screen only if the setup page of
		 %s shows this same code. If nobody pressed Add to this house there just now, decline it.</p>`, from)
	default:
		fmt.Fprintf(w, `<p class="note">Press this device's action button, while its ring pulses green, only if
		 the setup page of %s shows this same code. If nobody pressed Add to this house there just now,
		 decline it.</p>`, from)
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns">`)
	hidden(w, token, "house-decline")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><button type="submit">Decline</button></form>`,
		html.EscapeString(a.ID))
}

// fallbackNote is the way nothing on the network can get in the way of: anything there can keep a join
// from finishing, by offering at the same time, and typing the word needs nothing from it.
const fallbackNote = `
		 <p class="note">If joining keeps failing, type the house word above instead: it does the same.</p>`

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
			return "not allowed on the new device yet: allow it there, then send the word again"
		case errors.Is(err, houseword.ErrEnded):
			return "the offer was declined on the new device, or has ended: add it again"
		case err != nil:
			return "the word was not sent: " + err.Error()
		}
	case "house-cancel":
		h.CancelAdd(ctx)
	case "house-join":
		if !h.OpenJoin() {
			return "this device has a house word already"
		}
	case "house-join-stop":
		h.CloseJoin()
	case "house-decline":
		if !h.Decline(id) {
			return "that offer is not waiting any more"
		}
	}
	return ""
}
