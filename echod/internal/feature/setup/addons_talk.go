package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"slices"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Which wake words an add-on with talk answers with live voice (talk1), chosen on its card and nowhere else:
// it hears the room from there on.

// What the card asks of the add-on; variables for the tests.
var (
	addonTalks = func(id string) bool {
		g, ok := addons.Get().APIGrantOf(id)
		return ok && layout.HasMicrophone() && slices.Contains(g.Capabilities(), addonapi.CapTalk)
	}
	addonTalkReady = func(id string) (bool, string) { return addonhost.Get().TalkReady(id) }
)

func init() { saves["addon-talk"] = saveAddonTalk }

func addonTalk(w http.ResponseWriter, token string, s addons.Status) {
	if !addonTalks(s.ID) {
		return
	}
	c := config.Get()
	fmt.Fprintf(w, `<details><summary>%s</summary><div class="body"><form method="post" action="/setup/save">`, tr("web_addons_talk_title"))
	hidden(w, token, "addon-talk")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><p class="note">%s</p><p class="note">%s</p>`, html.EscapeString(s.ID),
		tr("web_addons_talk_note"), trf("web_realtime_min_today_d_d", usedMinutes(c.Realtime), c.Realtime.Daily()))
	if ok, why := addonTalkReady(s.ID); !ok {
		line := tr("web_addons_talk_not_ready")
		if why = addonapi.StripHidden(why); why != "" {
			line = trf("web_addons_talk_not_ready_s", html.EscapeString(why))
		}
		fmt.Fprintf(w, `<p>%s</p>`, line)
	}
	for _, i := range realtimeChoices(c) {
		word := c.Wake.Slot(i)
		name := trf("web_realtime_wake_word_d", i+1)
		if word.ID != "" {
			name = trf("web_realtime_wake_word_d_s", i+1, word.ID)
		}
		// One that something else answers is given up there first.
		taken := ""
		switch {
		case word.Realtime:
			taken = tr("web_wakecall_realtime")
		case word.CallContact != "":
			taken = trf("web_wakecall_calls_s", html.EscapeString(word.CallContact))
		case word.Talk != "" && word.Talk != s.ID:
			taken = tr("web_wakecall_addon")
		case word.Addon == s.ID && word.Talk != s.ID: // it would open its own turns
			taken = tr("web_wakecall_addon_own")
		}
		disabled := ""
		if taken != "" {
			disabled, taken = " disabled", ` <span class="note">`+taken+`</span>`
		}
		fmt.Fprintf(w, `<label><input type="checkbox" name="slot%d" value="yes" style="width:auto"%s%s> %s</label>%s<br>`,
			i, checkedIf(word.Talk == s.ID), disabled, html.EscapeString(name), taken)
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form></div></details>`, tr("web_save"))
}

func saveAddonTalk(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	if !addonTalks(id) {
		return tr("web_addons_talk_not_here")
	}
	c := config.Get()
	for _, i := range realtimeChoices(c) {
		on, was := r.PostFormValue(fmt.Sprintf("slot%d", i)) == "yes", c.Wake.Slot(i).Talk
		if on == (was == id) {
			continue
		}
		answers := ""
		if on {
			if was != "" { // another add-on's, whose own card gives it up
				return tr("web_wakecall_addon")
			}
			if c.Wake.Slot(i).Addon == id {
				return tr("web_wakecall_addon_own")
			}
			answers = id
		}
		if err := config.Set().Wake(i).Talk(answers); err != nil {
			return err.Error()
		}
		slog.Info("setup page: an add-on's wake word saved", "addon", id, "slot", i+1, "on", on)
	}
	return ""
}
