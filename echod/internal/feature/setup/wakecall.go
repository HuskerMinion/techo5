package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
)

func init() { saves["wakecall"] = saveWakeCall }

// The phone book and the choice, here so tests can stand in for them.
var (
	wakeCallBook = func() []phone.Contact { return phone.Get().Contacts() }
	setWakeCall  = voice.SetWakeCall
)

// wakeCallSection is which contact, if any, each wake word calls in place of the assistant
// (config.WakeWord.CallContact). Like realtime voice, it sends the room's sound somewhere, so it is
// chosen here, on the device's own page, and a settings file never chooses it.
func wakeCallSection(w http.ResponseWriter, token string) {
	c := config.Get()
	book := wakeCallBook()
	sectionOpen(w, "wakecall", tr("web_wakecall_title"), wakeCallSummary(c)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "wakecall")
	fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_wakecall_note"))
	for _, i := range realtimeChoices(c) {
		word := c.Wake.Slot(i)
		name := trf("web_wakecall_wake_word_d", i+1)
		if word.ID != "" {
			name = trf("web_wakecall_wake_word_d_s", i+1, word.ID)
		}
		disabled := ""
		if word.Realtime || word.Talk != "" || word.ID == "" {
			disabled = " disabled"
		}
		fmt.Fprintf(w, `<label for="call%d">%s</label><select id="call%d" name="call%d"%s><option value="">%s</option>`,
			i, html.EscapeString(name), i, i, disabled, tr("web_off"))
		listed := word.CallContact == ""
		for _, ct := range book {
			on := ct.Name == word.CallContact
			listed = listed || on
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(ct.Name), selected(on),
				html.EscapeString(ct.Name))
		}
		if !listed {
			// Chosen, and gone from the book since: shown, so that saving does not change it unseen.
			fmt.Fprintf(w, `<option value="%s" selected>%s</option>`,
				html.EscapeString(word.CallContact), trf("web_wakecall_not_in_book_s", html.EscapeString(word.CallContact)))
		}
		fmt.Fprintf(w, `</select><input type="hidden" name="was_call%d" value="%s">`, i,
			html.EscapeString(word.CallContact))
		if word.Realtime {
			fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_wakecall_realtime"))
		}
		if word.Talk != "" {
			fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_wakecall_addon"))
		}
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

// wakeCallSummary is the line on the shut card: whom the wake words call, or Off when none does.
func wakeCallSummary(c config.Config) []string {
	var whom []string
	for _, i := range realtimeChoices(c) {
		word := c.Wake.Slot(i)
		if word.ID != "" && !word.Realtime && word.CallContact != "" {
			whom = append(whom, word.CallContact)
		}
	}
	if len(whom) == 0 {
		return []string{tr("web_off")}
	}
	return []string{trf("web_wakecall_calls_s", strings.Join(whom, tr("web_wakecall_and")))}
}

// saveWakeCall changes the slots whose choice was changed on the page.
func saveWakeCall(r *http.Request) string {
	_ = r.ParseForm()
	for _, i := range realtimeChoices(config.Get()) {
		was, ok := r.PostForm[fmt.Sprintf("was_call%d", i)]
		if !ok || len(was) == 0 {
			continue
		}
		// A select that was disabled sends nothing: it is left as it was.
		now, sent := r.PostForm[fmt.Sprintf("call%d", i)]
		if !sent || len(now) == 0 || strings.TrimSpace(now[0]) == strings.TrimSpace(was[0]) {
			continue
		}
		if err := setWakeCall(i+1, now[0]); err != nil {
			return strings.TrimPrefix(err.Error(), "wake call: ")
		}
		slog.Info("setup page: wake call saved", "slot", i+1, "on", strings.TrimSpace(now[0]) != "")
	}
	return ""
}
