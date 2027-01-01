package setup

import (
	"fmt"
	"html"
	"net/http"
	"strconv"

	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// Recent voice requests: the last ten turns the device took, kept in memory only (feature/activity).
// The words follow Send voice text, as the event and the log do.

func init() { routes["/setup/history/clear"] = (*Feature).historyClear }

// pastTurns is the history; a test has its own.
var pastTurns = activity.History

// clearTurns forgets it; a test has its own.
var clearTurns = activity.ClearHistory

// historyClear is the section's Clear button.
func (f *Feature) historyClear(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		notLetIn(w)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_history_clear_with_post"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil || !sameToken(r.PostFormValue("token"), token) {
		http.Error(w, tr("web_history_not_from_page"), http.StatusForbidden)
		return
	}
	if !layout.HasMicrophone() {
		http.Error(w, tr("web_history_no_voice_requests"), http.StatusNotFound)
		return
	}
	clearTurns()
	http.Redirect(w, r, back("history", "", ""), http.StatusSeeOther)
}

// historySection lists the last voice requests, newest first, on a device with microphones.
func historySection(w http.ResponseWriter, token string) {
	if !layout.HasMicrophone() {
		return
	}
	turns := pastTurns()
	sectionOpen(w, "history", tr("web_history_title"), historySummary(turns)...)
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, tr("web_history_note"))
	if len(turns) == 0 {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_history_nothing_yet_dot"))
	} else {
		fmt.Fprintf(w, `<div style="overflow-x:auto"><table class="scores"><thead><tr><th>%s</th><th>%s</th>
		 <th>%s</th><th>%s</th><th>%s</th><th>%s</th><th>%s</th></tr></thead><tbody>`,
			tr("web_history_col_time"), tr("web_history_col_assistant"), tr("web_history_col_score"),
			tr("web_history_col_heard"), tr("web_history_col_reply"), tr("web_history_col_ended"), tr("web_history_col_took"))
		for _, t := range turns {
			heard, reply := html.EscapeString(t.Heard), html.EscapeString(t.Reply)
			if t.Withheld {
				heard, reply = `<span class="note">`+tr("web_history_not_kept")+`</span>`, ""
			}
			score := t.Score
			if score == "" {
				score = "-"
			}
			fmt.Fprintf(w, `<tr><td>%s</td><td>%d</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
				html.EscapeString(t.At.Format("Jan 2 15:04:05")), t.Slot, html.EscapeString(score), heard, reply,
				html.EscapeString(t.End), html.EscapeString(took(t)))
		}
		fmt.Fprint(w, `</tbody></table></div>`)
	}
	// Refresh differs from the page's own address in more than its fragment, so following it reloads.
	fmt.Fprintf(w, `<form method="post" action="/setup/history/clear" class="btns"><input type="hidden" name="token" value="%s">
	 <a href="/setup?tab=voice&amp;history=1&amp;open=history#sec-history">%s</a>
	 <button type="submit">%s</button></form>`, html.EscapeString(token), tr("web_history_refresh"), tr("web_history_clear"))
	sectionClose(w)
}

// historySummary is the line on the shut card: how many requests are kept, and when the newest was.
// Never what was said.
func historySummary(turns []activity.Past) []string {
	if len(turns) == 0 {
		return []string{tr("web_history_nothing_yet")}
	}
	newest := turns[0].At
	for _, t := range turns {
		if t.At.After(newest) {
			newest = t.At
		}
	}
	return []string{count(len(turns), tr("web_history_request"), tr("web_history_requests")),
		trf("web_history_last_s", newest.Local().Format("Jan 2, 3:04 PM"))}
}

// took is the parts of a turn that have a time, in seconds.
func took(t activity.Past) string {
	out := ""
	for _, p := range []struct{ name, ms string }{
		{tr("web_history_listen"), t.ListenMS}, {tr("web_history_think"), t.ThinkMS}, {tr("web_history_reply"), t.ReplyMS},
	} {
		ms, err := strconv.Atoi(p.ms)
		if err != nil {
			continue
		}
		if out != "" {
			out += ", "
		}
		out += trf("web_history_s_f_seconds", p.name, float64(ms)/1000)
	}
	return out
}
