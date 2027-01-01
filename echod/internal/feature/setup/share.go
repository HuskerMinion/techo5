package setup

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/share"
)

// Shared settings, on the System tab (feature/share): whether this device takes part, and for each
// setting that can be shared, the devices it is kept in step with and whether this device keeps its own.
// Below it, a copy of chosen settings to chosen devices, once. Both have routes of their own, for a form
// with a box for every setting and every device.

func init() {
	routes["/setup/share"] = (*Feature).saveShare
	routes["/setup/share-copy"] = (*Feature).copyShare
	routes["/setup/share-request"] = (*Feature).answerShare
}

// shareBody is the most a sharing form may say: a box for each setting and each device.
const shareBody = 128 << 10

// shareDevices is the other devices to offer: those on the network now, and any a setting is linked with
// that is not, so a link to a device switched off can still be undone.
func shareDevices() []string {
	me := config.Get().Device.Name
	var out []string
	add := func(n string) {
		if n != "" && !strings.EqualFold(n, me) && !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, n) }) {
			out = append(out, n)
		}
	}
	for _, p := range announce.Peers() {
		add(p.Name)
	}
	for _, devices := range config.Get().Share.Links {
		for _, d := range devices {
			add(d)
		}
	}
	sort.Strings(out)
	return out
}

// shareSummary is the line on the shut card: Off, or On with how many settings are linked, how many
// links are asked for, and when sharing cannot work for want of a house word.
func shareSummary(s config.Share, houseWord bool) []string {
	if !s.On {
		return []string{tr("web_off")}
	}
	out := []string{tr("web_on")}
	linked := 0
	for _, devices := range s.Links {
		if len(devices) > 0 {
			linked++
		}
	}
	if linked > 0 {
		out = append(out, trf(plural(linked, "web_share_sum_d_setting_linked", "web_share_sum_d_settings_linked"), linked))
	}
	if n := len(s.Requests); n > 0 {
		out = append(out, trf(plural(n, "web_share_sum_d_request", "web_share_sum_d_requests"), n))
	}
	if !houseWord {
		out = append(out, tr("web_share_sum_no_house_word"))
	}
	return out
}

func shareSection(w http.ResponseWriter, token string) {
	c := config.Get()
	s := c.Share
	sectionOpen(w, "share", tr("web_share_title"), shareSummary(s, c.Home.HouseWord != "")...)
	devices := shareDevices()
	// Requests first, each a form of its own, ahead of the settings' form.
	if s.On && len(s.Requests) > 0 {
		fmt.Fprintf(w, `<h4>%s</h4>`, tr("web_share_asked_to_link"))
		for _, rq := range s.Requests {
			fmt.Fprintf(w, `<form method="post" action="/setup/share-request" class="btns">
			 <input type="hidden" name="token" value="%s"><input type="hidden" name="id" value="%s">
			 <input type="hidden" name="device" value="%s">
			 <span>%s</span>
			 <button type="submit" name="op" value="accept">%s</button>
			 <button type="submit" name="op" value="decline">%s</button></form>`,
				html.EscapeString(token), html.EscapeString(rq.ID), html.EscapeString(rq.Device),
				trf("web_share_s_asks_to_link_s", html.EscapeString(rq.Device), html.EscapeString(shareName(rq.ID))),
				tr("web_share_accept"), tr("web_share_decline"))
		}
	}
	fmt.Fprintf(w, `<form method="post" action="/setup/share"><input type="hidden" name="token" value="%s">
	 <label><input type="checkbox" name="on" value="1"%s> %s</label>
	 <p class="note">%s</p>`,
		html.EscapeString(token), checked(s.On), tr("web_share_on"), tr("web_share_note"))
	if c.Home.HouseWord == "" {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_share_no_house_word"))
	}
	if s.On {
		if len(devices) == 0 {
			fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_share_no_other_device"))
		}
		for _, sec := range share.Sections() {
			fmt.Fprintf(w, `<details><summary>%s</summary><div style="overflow-x:auto"><table class="share"><tr><th>%s</th><th>%s</th>`,
				html.EscapeString(opt(sec.Name)), tr("web_share_setting"), tr("web_share_keep_mine"))
			for _, d := range devices {
				fmt.Fprintf(w, `<th>%s</th>`, html.EscapeString(d))
			}
			fmt.Fprintf(w, `<th>%s</th></tr>`, tr("web_share_last_from"))
			for _, st := range sec.Settings {
				fmt.Fprintf(w, `<tr><td>%s<input type="hidden" name="id" value="%s"></td>
				 <td><input type="checkbox" name="keep_%s" value="1"%s aria-label="%s"></td>`,
					html.EscapeString(shareLabel(st)), html.EscapeString(st.ID), html.EscapeString(st.ID),
					checked(s.Kept(st.ID)), html.EscapeString(trf("web_share_keep_mine_s", shareLabel(st))))
				for _, d := range devices {
					asked := ""
					switch {
					case share.NoAnswer(s, st.ID, d, time.Now()):
						asked = ` <small>` + tr("web_share_no_answer") + `</small>`
					case s.WaitingFor(st.ID, d):
						asked = ` <small>` + tr("web_share_asked") + `</small>`
					}
					fmt.Fprintf(w, `<td><input type="checkbox" name="link_%s" value="%s"%s aria-label="%s">%s</td>`,
						html.EscapeString(st.ID), html.EscapeString(d), checked(s.LinkedWith(st.ID, d)),
						html.EscapeString(trf("web_share_s_with_s", shareLabel(st), d)), asked)
				}
				from := ""
				if f, ok := s.From[st.ID]; ok {
					by := f.Device
					if f.Via != "" {
						by = trf("web_share_s_a_copy", f.Via)
					}
					from = by + ", " + f.At.Local().Format("Jan 2 15:04")
				}
				fmt.Fprintf(w, `<td>%s</td></tr>`, html.EscapeString(from))
			}
			fmt.Fprint(w, `</table></div></details>`)
		}
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))

	if s.On && len(devices) > 0 {
		fmt.Fprintf(w, `<h4>%s</h4><form method="post" action="/setup/share-copy">
		 <input type="hidden" name="token" value="%s">
		 <p class="note">%s</p><p>%s`,
			tr("web_share_copy_once"), html.EscapeString(token), tr("web_share_copy_note"), tr("web_share_copy_to"))
		for _, d := range devices {
			fmt.Fprintf(w, ` <label><input type="checkbox" name="to" value="%s"> %s</label>`, html.EscapeString(d), html.EscapeString(d))
		}
		fmt.Fprint(w, `</p>`)
		for _, sec := range share.Sections() {
			fmt.Fprintf(w, `<details><summary>%s</summary>`, html.EscapeString(opt(sec.Name)))
			for _, st := range sec.Settings {
				fmt.Fprintf(w, `<label><input type="checkbox" name="copy" value="%s"> %s</label><br>`,
					html.EscapeString(st.ID), html.EscapeString(shareLabel(st)))
			}
			fmt.Fprint(w, `</details>`)
		}
		fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_share_copy"))
	}
	sectionClose(w)
}

func checked(b bool) string {
	if b {
		return " checked"
	}
	return ""
}

// shareForm checks a sharing form came from this page, behind the press on the device.
func (f *Feature) shareForm(w http.ResponseWriter, r *http.Request) bool {
	token, in := f.session(r)
	if !in {
		notLetIn(w)
		return false
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_share_post_the_form"), http.StatusMethodNotAllowed)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, shareBody)
	if err := r.ParseForm(); err != nil || !sameToken(r.PostFormValue("token"), token) {
		http.Error(w, tr("web_share_not_from_this_page"), http.StatusForbidden)
		return false
	}
	f.used()
	return true
}

// saveShare saves whether this device shares, what it keeps, and its links: each setting whose devices
// changed is linked anew, which tells the devices in its group and any taken out of it.
func (f *Feature) saveShare(w http.ResponseWriter, r *http.Request) {
	if !f.shareForm(w, r) {
		return
	}
	on := r.PostFormValue("on") == "1"
	if err := config.Set().Share().On(on); err != nil {
		http.Redirect(w, r, back("share", "problem", trf("web_share_could_not_be_saved_s", err.Error())), http.StatusSeeOther)
		return
	}
	share.Get().Restore(config.Get())
	var problems []string
	if on {
		// Each message has its own time to arrive (share's deliver), however many settings changed.
		ctx := context.WithoutCancel(r.Context())
		// What is kept, in one write, and only when it changed.
		keep := map[string]bool{}
		for _, id := range r.PostForm["id"] {
			if share.Shareable(id) {
				keep[id] = r.PostFormValue("keep_"+id) == "1"
			}
		}
		cur := config.Get().Share
		changed := false
		for id, k := range keep {
			if cur.Kept(id) != k {
				changed = true
			}
		}
		if changed {
			if err := config.Set().Share().Update(func(s *config.Share) {
				for id, k := range keep {
					setKept(s, id, k)
				}
			}); err != nil {
				problems = append(problems, err.Error())
			}
		}
		// Every setting at once: a device that has gone and is still listed takes sendWithin to give up on,
		// and one after another the page would wait that long for each setting linked with it.
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, id := range slices.Compact(slices.Sorted(slices.Values(r.PostForm["id"]))) {
			if !share.Shareable(id) {
				continue
			}
			want := r.PostForm["link_"+id]
			// Unchanged, and nothing still asked: nothing to send. A device still asked is asked again.
			if sameDevices(want, cur.Linked(id)) && len(cur.Waiting[id]) == 0 {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				results, err := share.Get().Link(ctx, id, want)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					problems = append(problems, err.Error())
					return
				}
				for d, outcome := range results {
					switch outcome {
					case share.Applied, share.Linked, share.Asked:
					default:
						problems = append(problems, fmt.Sprintf("%s: %s (%s)", d, shareName(id), orUnreachable(outcome)))
					}
				}
			}()
		}
		wg.Wait()
		sort.Strings(problems)
	}
	slog.Info("setup page: shared settings saved", "on", on)
	to := back("share", "saved", "1")
	if len(problems) > 0 {
		to = back("share", "problem", strings.Join(problems, "; "))
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func orUnreachable(outcome string) string {
	if outcome == "" {
		return share.Unreachable
	}
	return outcome
}

// sameDevices is whether two lists name the same devices, however cased and ordered.
func sameDevices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.ContainsFunc(b, func(y string) bool { return strings.EqualFold(x, y) }) {
			return false
		}
	}
	return true
}

// copyShare copies the settings ticked to the devices ticked, once, and shows what each made of them.
func (f *Feature) copyShare(w http.ResponseWriter, r *http.Request) {
	if !f.shareForm(w, r) {
		return
	}
	if !config.Get().Share.On {
		http.Redirect(w, r, back("share", "problem", tr("web_share_turn_on_first")), http.StatusSeeOther)
		return
	}
	ids, devices := r.PostForm["copy"], r.PostForm["to"]
	if len(ids) == 0 || len(devices) == 0 {
		http.Redirect(w, r, back("share", "problem", tr("web_share_tick_what_to_copy")), http.StatusSeeOther)
		return
	}
	results := share.Get().Copy(context.WithoutCancel(r.Context()), ids, devices)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	head(w)
	fmt.Fprintf(w, `<div class="wrap"><h1>%s</h1><p class="sub">%s</p><fieldset><legend>%s</legend>`,
		html.EscapeString(deviceName()), tr("web_share_settings_copied"), tr("web_share_what_each_took"))
	sort.Strings(devices)
	for _, d := range devices {
		r, ok := results[d]
		fmt.Fprintf(w, `<h4>%s</h4><ul>`, html.EscapeString(d))
		if !ok {
			fmt.Fprintf(w, `<li>%s</li>`, tr("web_share_nothing_sent_this_device"))
		}
		for _, id := range ids {
			if !share.Shareable(id) {
				continue
			}
			fmt.Fprintf(w, `<li>%s: %s</li>`, html.EscapeString(shareName(id)), html.EscapeString(orUnreachable(r[id])))
		}
		fmt.Fprint(w, `</ul>`)
	}
	fmt.Fprintf(w, `<p><a href="/setup?tab=system">%s</a></p></fieldset></div>`, tr("web_back_to_setup"))
}

// shareLabel is a setting's name on the page: the entity's, or for the assistant's text, which is none, the
// label its box has under Voice assistant.
func shareLabel(st share.Setting) string {
	if st.ID == share.AssistantKnows {
		return tr("web_brain_prompt")
	}
	return st.Name
}

// shareName is a setting's name as the page shows it.
func shareName(id string) string {
	for _, sec := range share.Sections() {
		for _, st := range sec.Settings {
			if st.ID == id {
				return shareLabel(st)
			}
		}
	}
	return id
}

// answerShare accepts or declines another device's request to link a setting.
func (f *Feature) answerShare(w http.ResponseWriter, r *http.Request) {
	if !f.shareForm(w, r) {
		return
	}
	id, device := r.PostFormValue("id"), r.PostFormValue("device")
	if !slices.ContainsFunc(config.Get().Share.Requests, func(q config.ShareRequest) bool {
		return q.ID == id && strings.EqualFold(q.Device, device)
	}) {
		http.Redirect(w, r, back("share", "problem", tr("web_share_request_gone")), http.StatusSeeOther)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	to := back("share", "saved", "1")
	switch r.PostFormValue("op") {
	case "accept":
		if outcome, err := share.Get().Accept(ctx, id, device); err != nil {
			to = back("share", "problem", err.Error())
		} else if outcome != share.Linked {
			to = back("share", "problem", trf("web_share_linked_here_s_answered_s", device, orUnreachable(outcome)))
		}
	case "decline":
		share.Get().Decline(ctx, id, device)
	default:
		to = back("share", "problem", tr("web_share_accept_or_decline"))
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// setKept marks a setting kept, or not, in s.
func setKept(s *config.Share, id string, keep bool) {
	i := slices.Index(s.Keep, id)
	switch {
	case keep && i < 0:
		s.Keep = append(s.Keep, id)
		slices.Sort(s.Keep)
	case !keep && i >= 0:
		s.Keep = slices.Delete(s.Keep, i, i+1)
	}
}
