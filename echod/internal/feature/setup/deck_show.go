//go:build !dot && !spot

package setup

import (
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/deck"
	"github.com/HuskerMinion/techo5/echod/internal/lib/obsws"
)

// deckSection is TECHO5 Deck on the Screen tab: where OBS is, the grid, and every page's
// buttons, one form a page. The scene and input boxes suggest OBS's own names while it's connected,
// so nobody has to type them exactly.
func deckSection(w http.ResponseWriter, token string) {
	d := config.Get().Deck
	st := deck.Get().OBS()
	sectionOpen(w, "deck", tr("web_deck_title"), deckSummary(d, st.Connected, st.Problem != "")...)
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, tr("web_deck_intro"))

	// OBS.
	status := tr("web_deck_status_not_set_up")
	switch {
	case d.OBS.Addr == "":
	case st.Connected:
		status = trf("web_deck_status_connected_d_s", len(st.Scenes), st.Scene)
	case st.Problem != "":
		status = st.Problem + "."
	default:
		status = tr("web_deck_status_connecting")
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "deckobs")
	fmt.Fprintf(w, `<label for="obsaddr">%s</label>
	 <input id="obsaddr" name="address" value="%s" placeholder="192.168.1.20" autocomplete="off">
	 %s
	 <p class="secret"><label><input type="checkbox" name="nopassword" value="yes"> %s</label></p>
	 <p class="note"><strong>%s</strong> %s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_deck_obs_address"), html.EscapeString(d.OBS.Addr),
		secretField("obspw", tr("web_deck_obs_password"), "password", d.OBS.Password != "", ""),
		tr("web_deck_obs_auth_off"), html.EscapeString(status), tr("web_deck_obs_how"), tr("web_save"))

	// The grid.
	cols, rows := d.Grid()
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "deckgrid")
	fmt.Fprintf(w, `<label for="deckcols">%s</label><select id="deckcols" name="cols">`, tr("web_deck_buttons_across"))
	for n := config.DeckColsMin; n <= config.DeckColsMax; n++ {
		fmt.Fprintf(w, `<option%s>%d</option>`, selected(n == cols), n)
	}
	fmt.Fprintf(w, `</select><label for="deckrows">%s</label><select id="deckrows" name="rows">`, tr("web_deck_rows"))
	for n := config.DeckRowsMin; n <= config.DeckRowsMax; n++ {
		fmt.Fprintf(w, `<option%s>%d</option>`, selected(n == rows), n)
	}
	fmt.Fprintf(w, `</select><p><button type="submit">%s</button></p></form>`, tr("web_save"))

	deckComputersPart(w, token, d)

	// OBS's names and the computers' apps and scripts, for the boxes to suggest.
	deckNames(w, "deck-scenes", st.Scenes)
	deckNames(w, "deck-inputs", st.Inputs)
	var pcNames []string
	for _, s := range deck.Get().Computers() {
		if s.Hello != nil {
			pcNames = append(pcNames, s.Hello.Scripts...)
			pcNames = append(pcNames, s.Hello.Apps...)
		}
	}
	deckNames(w, "deck-pc", pcNames)

	pages := max(len(d.Pages), 1)
	for p := range pages {
		open := ""
		if p == 0 {
			open = " open"
		}
		fmt.Fprintf(w, `<details%s><summary>%s</summary><form method="post" action="/setup/save?big=deck">`, open, trf("web_deck_page_d", p+1))
		hidden(w, token, "deckpage")
		fmt.Fprintf(w, `<input type="hidden" name="page" value="%d">`, p)
		for i := range cols * rows {
			deckButtonRow(w, i, cols, d.Button(p, i), d.Computers)
		}
		fmt.Fprintf(w, `<p><button type="submit">%s</button>`, tr("web_deck_save_page"))
		if p == pages-1 && pages < config.DeckPagesMax {
			fmt.Fprintf(w, ` <button type="submit" name="op" value="add">%s</button>`, tr("web_deck_add_page"))
		}
		if pages > 1 {
			fmt.Fprintf(w, ` <button type="submit" name="op" value="remove" class="danger">%s</button>`, tr("web_deck_remove_page"))
		}
		fmt.Fprint(w, `</p></form></details>`)
	}
	fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_deck_fields_help"))
	sectionClose(w)
}

func deckNames(w http.ResponseWriter, id string, names []string) {
	fmt.Fprintf(w, `<datalist id="%s">`, id)
	for _, n := range names {
		fmt.Fprintf(w, `<option value="%s">`, html.EscapeString(n))
	}
	fmt.Fprint(w, `</datalist>`)
}

// deckButtonRow is one button's boxes. The scene-or-input box holds the input for a mute button and
// the scene for the others, so a row has one box for either.
func deckButtonRow(w http.ResponseWriter, i, cols int, b config.DeckButton, pcs []config.DeckComputer) {
	target := b.Scene
	list := "deck-scenes"
	if b.Action == config.DeckOBSMute {
		target, list = b.Input, "deck-inputs"
	}
	n := strconv.Itoa(i)
	fmt.Fprintf(w, `<div class="deckrow"><p class="note" style="margin:.6em 0 .2em"><strong>%s</strong></p>`, trf("web_deck_row_d_button_d", i/cols+1, i%cols+1))
	fmt.Fprintf(w, `<input name="label%s" value="%s" maxlength="60" placeholder="%s" aria-label="%s" autocomplete="off">`,
		n, html.EscapeString(b.Label), trAttr("web_deck_label"), trAttr("web_deck_label"))
	fmt.Fprintf(w, `<select name="action%s" aria-label="%s">`, n, trAttr("web_deck_action"))
	for _, a := range config.DeckActions() {
		switch a {
		case config.DeckOBSScene:
			fmt.Fprint(w, `<optgroup label="OBS">`)
		case config.DeckPCKeys:
			fmt.Fprintf(w, `</optgroup><optgroup label="%s">`, trAttr("web_deck_computer"))
		}
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, a, selected(a == b.Action), html.EscapeString(deckActionLabel(a)))
	}
	fmt.Fprint(w, `</optgroup></select>`)
	fmt.Fprintf(w, `<input name="target%s" value="%s" maxlength="200" placeholder="%s" aria-label="%s" list="%s" autocomplete="off">`,
		n, html.EscapeString(target), trAttr("web_deck_scene_or_input"), trAttr("web_deck_scene_or_input"), list)
	fmt.Fprintf(w, `<input name="source%s" value="%s" maxlength="200" placeholder="%s" aria-label="%s" autocomplete="off">`,
		n, html.EscapeString(b.Source), trAttr("web_deck_source_show_hide_only"), trAttr("web_deck_source"))
	if len(pcs) > 0 || b.Computer != "" {
		fmt.Fprintf(w, `<select name="computer%s" aria-label="%s"><option value="">%s</option>`, n, trAttr("web_deck_computer"), tr("web_deck_computer_pick"))
		for _, c := range pcs {
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(c.Name), selected(c.Name == b.Computer), html.EscapeString(c.Name))
		}
		if _, ok := (config.Deck{Computers: pcs}).Computer(b.Computer); !ok && b.Computer != "" {
			fmt.Fprintf(w, `<option value="%s" selected>%s</option>`, html.EscapeString(b.Computer), trf("web_deck_not_paired_s", html.EscapeString(b.Computer)))
		}
		fmt.Fprint(w, `</select>`)
		fmt.Fprintf(w, `<input name="value%s" value="%s" maxlength="1000" placeholder="%s" aria-label="%s" list="deck-pc" autocomplete="off">`,
			n, html.EscapeString(b.Value), trAttr("web_deck_pc_value"), trAttr("web_deck_pc_value"))
	}
	fmt.Fprintf(w, `<select name="color%s" aria-label="%s">`, n, trAttr("web_deck_color"))
	for _, c := range config.DeckColors {
		label := tr("web_deck_color_theme")
		if key, ok := deckColorLabels[c]; ok {
			label = tr(key)
		} else if c != "" {
			label = strings.ToUpper(c[:1]) + c[1:]
		}
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, c, selected(c == b.Color), html.EscapeString(label))
	}
	fmt.Fprint(w, `</select>`)
	fmt.Fprintf(w, `<input name="icon%s" value="%s" maxlength="60" placeholder="%s" aria-label="%s" autocomplete="off"></div>`,
		n, html.EscapeString(b.Icon), trAttr("web_deck_icon_optional"), trAttr("web_deck_icon"))
}

// deckActionLabels are the keys of the words a list names an action with: what config's Label says,
// in the page's language. The option's value stays the action itself.
var deckActionLabels = map[config.DeckAction]string{
	config.DeckNone:      "web_deck_action_empty",
	config.DeckOBSScene:  "web_deck_action_obs_scene",
	config.DeckOBSStream: "web_deck_action_obs_stream",
	config.DeckOBSRecord: "web_deck_action_obs_record",
	config.DeckOBSMute:   "web_deck_action_obs_mute",
	config.DeckOBSSource: "web_deck_action_obs_source",
	config.DeckPCKeys:    "web_deck_action_pc_keys",
	config.DeckPCType:    "web_deck_action_pc_type",
	config.DeckPCOpen:    "web_deck_action_pc_open",
	config.DeckPCRun:     "web_deck_action_pc_run",
}

// deckActionLabel is how the page's list names an action; one with no key of its own is named as
// config names it.
func deckActionLabel(a config.DeckAction) string {
	if key, ok := deckActionLabels[a]; ok {
		return tr(key)
	}
	return opt(a.Label())
}

// deckColorLabels are the keys of the colors' names in the color list; a color with none is named by
// itself, capitalized.
var deckColorLabels = map[string]string{
	"blue":   "web_deck_color_blue",
	"green":  "web_deck_color_green",
	"red":    "web_deck_color_red",
	"orange": "web_deck_color_orange",
	"purple": "web_deck_color_purple",
	"gray":   "web_deck_color_gray",
}

// saveDeckOBS keeps where OBS is. An empty password keeps the saved one; the box for an OBS with
// authentication off clears it.
func saveDeckOBS(r *http.Request) string {
	addr := strings.TrimSpace(r.PostFormValue("address"))
	if addr != "" {
		if _, err := obsws.URL(addr); err != nil {
			return tr("web_deck_not_an_obs_address")
		}
	}
	w := config.Set().Deck()
	if err := w.OBS(addr, r.PostFormValue("password")); err != nil {
		return trf("web_deck_could_not_save_s", err.Error())
	}
	if r.PostFormValue("nopassword") == "yes" {
		if err := w.ForgetOBSPassword(); err != nil {
			return trf("web_deck_could_not_save_s", err.Error())
		}
	}
	deck.Get().Reload()
	return ""
}

func saveDeckGrid(r *http.Request) string {
	cols, err1 := strconv.Atoi(r.PostFormValue("cols"))
	rows, err2 := strconv.Atoi(r.PostFormValue("rows"))
	if err1 != nil || err2 != nil || cols < config.DeckColsMin || cols > config.DeckColsMax ||
		rows < config.DeckRowsMin || rows > config.DeckRowsMax {
		return tr("web_deck_not_a_grid")
	}
	if err := config.Set().Deck().Grid(cols, rows); err != nil {
		return trf("web_deck_could_not_save_s", err.Error())
	}
	return ""
}

// saveDeckPage keeps one page's buttons, and adds or removes a page when asked.
func saveDeckPage(r *http.Request) string {
	p, err := strconv.Atoi(r.PostFormValue("page"))
	if err != nil || p < 0 || p >= config.DeckPagesMax {
		return tr("web_deck_not_a_page")
	}
	w := config.Set().Deck()
	if r.PostFormValue("op") == "remove" {
		if err := w.RemovePage(p); err != nil {
			return trf("web_deck_could_not_save_s", err.Error())
		}
		deck.Get().Reload()
		return ""
	}
	cols, rows := config.Get().Deck.Grid()
	buttons := make([]config.DeckButton, 0, cols*rows)
	for i := range cols * rows {
		n := strconv.Itoa(i)
		a := config.DeckAction(r.PostFormValue("action" + n))
		if !slices.Contains(config.DeckActions(), a) {
			return tr("web_deck_not_an_action")
		}
		b := config.DeckButton{
			Label: strings.TrimSpace(r.PostFormValue("label" + n)),
			Icon:  strings.TrimPrefix(strings.TrimSpace(r.PostFormValue("icon"+n)), "mdi:"),
			Color: r.PostFormValue("color" + n), Action: a,
		}
		target := strings.TrimSpace(r.PostFormValue("target" + n))
		switch a {
		case config.DeckOBSMute:
			b.Input = target
		case config.DeckOBSScene, config.DeckOBSSource:
			b.Scene = target
		}
		if a == config.DeckOBSSource {
			b.Source = strings.TrimSpace(r.PostFormValue("source" + n))
		}
		if a.OnComputer() {
			b.Computer = r.PostFormValue("computer" + n)
			b.Value = r.PostFormValue("value" + n)
			if a != config.DeckPCType {
				b.Value = strings.TrimSpace(b.Value)
			}
		}
		if problem := config.DeckButtonProblem(i, cols, b); problem != "" {
			return problem
		}
		buttons = append(buttons, b)
	}
	// Buttons past the grid, kept from a bigger grid chosen before, stay as they were.
	if old := config.Get().Deck; p < len(old.Pages) && len(old.Pages[p].Buttons) > len(buttons) {
		buttons = append(buttons, old.Pages[p].Buttons[len(buttons):]...)
	}
	if err := w.Page(p, buttons); err != nil {
		return trf("web_deck_could_not_save_s", err.Error())
	}
	if r.PostFormValue("op") == "add" {
		if err := w.AddPage(); err != nil {
			return trf("web_deck_could_not_save_s", err.Error())
		}
	}
	deck.Get().Reload()
	return ""
}

// deckComputersPart is the computers the deck can act on: the paired ones and how each is, a look
// on the network for others, and pairing one by its key.
func deckComputersPart(w http.ResponseWriter, token string, d config.Deck) {
	fmt.Fprintf(w, `<h3>%s</h3><p class="note" style="margin-top:0">%s</p>`, tr("web_deck_computers"), tr("web_deck_computers_intro"))
	states := deck.Get().Computers()
	for _, c := range d.Computers {
		st, ok := states[c.Name]
		status := tr("web_deck_pc_checking")
		switch {
		case ok && st.Hello != nil:
			status = trf("web_deck_pc_connected_d_d", len(st.Hello.Apps), len(st.Hello.Scripts))
			if !st.Hello.Keys {
				status = trf("web_deck_pc_connected_no_keys_d_d", len(st.Hello.Apps), len(st.Hello.Scripts))
			}
		case ok && st.Err != "":
			status = st.Err
		}
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "deckpc")
		fmt.Fprintf(w, `<input type="hidden" name="name" value="%s"><p style="margin:.4rem 0"><strong>%s</strong> <span class="note">%s · %s</span>
		 <button class="quiet danger" type="submit" name="op" value="forget">%s</button></p></form>`,
			html.EscapeString(c.Name), html.EscapeString(c.Name), html.EscapeString(c.Addr), html.EscapeString(status), tr("web_deck_forget"))
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "deckpc")
	fmt.Fprintf(w, `<p><button class="quiet" type="submit" name="op" value="look">%s</button>`, tr("web_deck_look"))
	if len(d.Computers) > 0 {
		fmt.Fprintf(w, ` <button class="quiet" type="submit" name="op" value="refresh">%s</button>`, tr("web_deck_refresh"))
	}
	fmt.Fprint(w, `</p></form>`)

	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "deckpc")
	fmt.Fprintf(w, `<input type="hidden" name="op" value="pair"><label for="pcaddr">%s</label>`, tr("web_deck_pair_a_computer"))
	found := deck.Get().LastFound()
	if len(found) > 0 {
		fmt.Fprint(w, `<select id="pcaddr" name="addr">`)
		for _, f := range found {
			fmt.Fprintf(w, `<option value="%s">%s (%s)</option>`, html.EscapeString(f.Addr), html.EscapeString(f.Name), html.EscapeString(f.Addr))
		}
		fmt.Fprintf(w, `</select><input name="other" placeholder="%s" aria-label="%s" autocomplete="off">`,
			trAttr("web_deck_or_another_address"), trAttr("web_deck_another_address"))
	} else {
		fmt.Fprintf(w, `<input id="pcaddr" name="addr" placeholder="%s" autocomplete="off">`, trAttr("web_deck_pc_address"))
	}
	fmt.Fprint(w, onceField("pckey", tr("web_deck_agent_key"), "key", "")+`
	 <p><button type="submit">`+tr("web_deck_pair")+`</button></p></form>`)
}

// saveDeckPC pairs, forgets, looks for or refreshes the computers.
func saveDeckPC(r *http.Request) string {
	f := deck.Get()
	switch r.PostFormValue("op") {
	case "look":
		f.Look(r.Context())
	case "refresh":
		f.Recheck()
	case "forget":
		if err := config.Set().Deck().ForgetComputer(r.PostFormValue("name")); err != nil {
			return trf("web_deck_could_not_save_s", err.Error())
		}
		f.Reload()
	case "pair":
		addr := strings.TrimSpace(r.PostFormValue("other"))
		if addr == "" {
			addr = r.PostFormValue("addr")
		}
		if _, err := f.Pair(addr, r.PostFormValue("key")); err != nil {
			return trf("web_deck_could_not_pair_s", err.Error())
		}
	default:
		return tr("web_deck_not_for_this_page")
	}
	return ""
}

// deckSummary is the line on the shut card: where OBS stands, and the grid. The password is never said.
func deckSummary(d config.Deck, connected, problem bool) []string {
	var out []string
	switch {
	case d.OBS.Addr == "":
		out = append(out, tr("web_deck_sum_obs_not_set_up"))
	case connected:
		out = append(out, tr("web_deck_sum_obs_connected"))
	case problem:
		out = append(out, tr("web_deck_sum_obs_not_connected"))
	default:
		out = append(out, tr("web_deck_sum_obs_connecting"))
	}
	cols, rows := d.Grid()
	return append(out, trf("web_deck_sum_grid_d_d", cols, rows))
}
