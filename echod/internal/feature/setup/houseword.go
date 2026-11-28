package setup

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
)

// Adding a device to the house from this one, by handing it the house word (feature/houseword, #786), in
// the Announcements card next to the word itself. A device with the word lists the devices nearby that
// have none, each with Add to this house, and while it is adding one shows the code and Send; a device
// with no word shows an offer made to it, with its code.

// handoverPart is the card's part for handing the word over, on either side.
func handoverPart(w http.ResponseWriter, token, word string) {
	h := houseword.Get()
	if word == "" {
		offerPart(w, token, h.Offer())
		return
	}
	g := h.Giving()
	if g.Up() {
		fmt.Fprintf(w, `<p class="note"><strong>Adding %s.</strong> The code is <strong>%s</strong>. Check that %s shows
		 the same code: on its screen, or on its setup page on a device with no screen. If it does, allow it there
		 (tap Allow, or press its action button), then send the word. If the codes differ, cancel: another
		 device is in between.</p>
		 <form method="post" action="/setup/save" class="btns">`,
			html.EscapeString(g.Device), html.EscapeString(g.Code), html.EscapeString(g.Device))
		hidden(w, token, "house-send")
		fmt.Fprint(w, `<button type="submit">The codes match: send the word</button></form>
		 <form method="post" action="/setup/save" class="btns">`)
		hidden(w, token, "house-cancel")
		fmt.Fprintf(w, `<button type="submit">Cancel</button></form>
		 <p class="note">The offer ends at %s.</p>`, g.Until.Local().Format("3:04 PM"))
	}
	for _, d := range h.Nearby() {
		if strings.EqualFold(d, g.Device) {
			continue
		}
		fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns">`)
		hidden(w, token, "house-add")
		fmt.Fprintf(w, `<input type="hidden" name="device" value="%s"><span>New device nearby: <strong>%s</strong></span>
		 <button type="submit">Add to this house</button></form>`, html.EscapeString(d), html.EscapeString(d))
	}
}

// offerPart is an offer of the word made to this device, which has none.
func offerPart(w http.ResponseWriter, token string, a houseword.Ask) {
	if !a.Up() {
		if until := houseword.Get().JoinUntil(); !until.IsZero() {
			fmt.Fprintf(w, `<p class="note"><strong>Open to join a house until %s.</strong> On the setup page of a
			 device already in the house, press <strong>Add to this house</strong> next to this one.</p>
			 <form method="post" action="/setup/save" class="btns">`, until.Local().Format("3:04 PM"))
			hidden(w, token, "house-join-stop")
			fmt.Fprint(w, `<button type="submit">Stop</button></form>`)
			return
		}
		if houseword.Get().Collided() {
			fmt.Fprint(w, `<p class="note"><strong>Two devices offered a house word at once</strong>, so neither was
			 taken and this device stopped taking offers. Press <strong>Join a house</strong> again to retry, and Add
			 from one device only.</p>`)
		}
		fmt.Fprint(w, `<p class="note">Or add this device from one already in the house, with nothing to type: press
		 <strong>Join a house</strong>, then, within three minutes, <strong>Add to this house</strong> next to this
		 device on the setup page of one in the house. Until then it takes no offer.</p>
		 <form method="post" action="/setup/save" class="btns">`)
		hidden(w, token, "house-join")
		fmt.Fprint(w, `<button type="submit">Join a house</button></form>`)
		return
	}
	fmt.Fprintf(w, `<p class="note"><strong>%s offers this device its house word.</strong> The code is
	 <strong>%s</strong>: allow it only if the setup page of %s shows the same one.</p>`,
		html.EscapeString(a.From), html.EscapeString(a.Code), html.EscapeString(a.From))
	switch {
	case a.Allowed:
		fmt.Fprintf(w, `<p class="note">Allowed. Waiting for %s to send the word.</p>`, html.EscapeString(a.From))
	case hasScreen:
		fmt.Fprint(w, `<p class="note">To allow it, tap <strong>Allow</strong> on this device's screen.</p>`)
	default:
		fmt.Fprint(w, `<p class="note">To allow it, press this device's action button.</p>`)
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns">`)
	hidden(w, token, "house-decline")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><button type="submit">Decline</button></form>`,
		html.EscapeString(a.ID))
}

// saveHandover is one of the handover's buttons: Add, Send, Cancel or Decline.
func saveHandover(ctx context.Context, what, device, id string) string {
	h := houseword.Get()
	ctx = context.WithoutCancel(ctx) // a tab closed while the other device answers does not stop it half way
	switch what {
	case "house-add":
		if _, err := h.Add(ctx, strings.TrimSpace(device)); err != nil {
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
