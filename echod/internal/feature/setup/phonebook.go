package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
)

func init() { saves["phonebook"] = savePhoneBook }

// phoneBookSection is the phone's contacts, as the phone_contacts action sets them, and whether "call
// Mom" said to the device calls them. Only on a device that can hear: one without microphones never
// signs in to place a call (phone.Run).
//
// The book carries what the page showed beside it, as the speaker's fields do, so a save that leaves it
// alone does not put back an older list over one Home Assistant has sent since. The numbers are on this
// page only, which is the device's own and open only to somebody who pressed its button: never in the
// log, and never in Home Assistant.
func phoneBookSection(w http.ResponseWriter, token string) {
	contacts := phone.Get().Contacts()
	book := phone.FormatContacts(contacts)
	byVoice := phone.CallByVoice()
	sectionOpen(w, "phonebook", tr("web_phonebook_title"), phoneBookSummary(len(contacts), byVoice)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "phonebook")
	fmt.Fprintf(w, `<label for="contacts">%s</label>
	 <textarea id="contacts" name="contacts" rows="6" autocomplete="off" spellcheck="false" placeholder="Mom|Mother = 15551234567">%s</textarea>
	 <input type="hidden" name="was_contacts" value="%s">
	 <p class="note">%s</p>
	 <p><label><input type="checkbox" name="byvoice" value="yes" style="width:auto"%s> %s</label><input type="hidden" name="was_byvoice" value="%t"></p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_phonebook_contacts"), html.EscapeString(book), html.EscapeString(book), trf("web_phonebook_how_d", phone.MaxContacts),
		checkedIf(byVoice), tr("web_phonebook_by_voice"), byVoice, tr("web_save"))
	sectionClose(w)
}

// phoneBookSummary is the line on the shut card: how many contacts, and whether they are called by
// voice. Never a name or a number.
func phoneBookSummary(n int, byVoice bool) []string {
	var out []string
	switch n {
	case 0:
		out = append(out, tr("web_phonebook_sum_none"))
	case 1:
		out = append(out, tr("web_phonebook_sum_one"))
	default:
		out = append(out, trf("web_phonebook_sum_d", n))
	}
	if byVoice && n > 0 {
		out = append(out, tr("web_phonebook_sum_by_voice"))
	}
	return out
}

// savePhoneBook keeps the book when it was changed on the page, and the switch when it was.
func savePhoneBook(r *http.Request) string {
	_ = r.ParseForm()
	if _, ok := r.PostForm["contacts"]; ok {
		// A browser sends a text box's lines apart by \r\n, whatever the page gave it.
		book := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("contacts"), "\r\n", "\n"))
		was := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("was_contacts"), "\r\n", "\n"))
		if book != was {
			if _, err := phone.Get().SetContacts(book); err != nil {
				return strings.TrimPrefix(err.Error(), "phone: ")
			}
		}
	}
	// A checkbox left clear sends nothing, so this is read from whether it came.
	if was := r.PostFormValue("was_byvoice"); was != "" {
		if on := r.PostFormValue("byvoice") == "yes"; strconv.FormatBool(on) != was {
			phone.Get().SetCallByVoice(on)
		}
	}
	slog.Info("setup page: phone book saved")
	return ""
}
