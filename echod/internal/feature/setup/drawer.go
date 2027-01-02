package setup

import (
	"fmt"
	"html"
	"net/http"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

func init() { saves["drawer"] = saveDrawer }

// drawerChoices lists potential tabs, even before a shopping list or an add-on is configured, so
// the owner can keep a preference for a tab that goes away and comes back later. The renderer still
// checks whether the feature is available on the device.
func drawerChoices() []SwipeFace {
	labels := map[string]string{
		config.DrawerCameras: tr("cameras"), config.DrawerRadio: tr("drawer_radio"),
		config.DrawerAnnounce: tr("drawer_announce"), config.DrawerCall: tr("drawer_call"),
		config.DrawerTodo: tr("drawer_todo"), config.DrawerAddons: tr("drawer_addons"),
	}
	var choices []SwipeFace
	for _, key := range config.DrawerKeys() {
		choices = append(choices, SwipeFace{Key: key, Label: labels[key]})
	}
	return choices
}

// drawerSection adapts the Screen tab's existing keyboard- and touch-friendly order controls for
// the right-edge drawer. A separate form leaves the clock, night and swipe settings untouched.
func drawerSection(w http.ResponseWriter, token string) {
	s := screen.Load()
	if !hasScreen || s == nil || s.DrawerTabsChanged == nil {
		return
	}
	sc := config.Get().Screen
	ordered, enabled := orderedSwipeFaces(drawerChoices(), sc.DrawerOrder, sc.DrawerExclude)
	var names []string
	for _, f := range ordered {
		if enabled[f.Key] {
			names = append(names, f.Label)
		}
	}
	sectionOpen(w, "drawer", tr("web_drawer_title"), strings.Join(names, ", "))
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "drawer")
	fmt.Fprintf(w, `<button type="submit" class="vh" tabindex="-1" aria-hidden="true"></button>
 <p class="note">%s</p><ul class="swipe-list">`, tr("web_drawer_note"))
	for i, f := range ordered {
		upDis, downDis := "", ""
		if i == 0 {
			upDis = " disabled"
		}
		if i == len(ordered)-1 {
			downDis = " disabled"
		}
		k, lbl := html.EscapeString(f.Key), html.EscapeString(f.Label)
		fmt.Fprintf(w, `<li class="swipe-row"><input type="hidden" name="drawer_order" value="%s"><label><input type="checkbox" name="drawer_tab" value="%s" style="width:auto"%s> %s</label><span class="swipe-move"><button type="submit" name="drawer_move" value="up:%s" class="quiet swipe-up" aria-label="%s"%s>%s</button><button type="submit" name="drawer_move" value="down:%s" class="quiet swipe-down" aria-label="%s"%s>%s</button></span></li>`,
			k, k, checked(enabled[f.Key]), lbl,
			k, html.EscapeString(trf("web_screen_move_up_s", f.Label)), upDis, tr("web_screen_move_up"),
			k, html.EscapeString(trf("web_screen_move_down_s", f.Label)), downDis, tr("web_screen_move_down"))
	}
	fmt.Fprintf(w, `</ul><p><button type="submit">%s</button> <button type="submit" class="quiet" name="drawer_reset" value="yes">%s</button></p></form>`, tr("web_save"), tr("web_drawer_reset"))
	sectionClose(w)
}

func saveDrawer(r *http.Request) string {
	s := screen.Load()
	if !hasScreen || s == nil || s.DrawerTabsChanged == nil || r.ParseForm() != nil {
		return tr("web_page_no_such_form")
	}
	var order, exclude []string
	if r.PostFormValue("drawer_reset") != "yes" {
		choices := drawerChoices()
		if len(r.PostForm["drawer_order"]) == 0 {
			return tr("web_page_no_such_form")
		}
		order, exclude = normalizeSwipeRotation(choices, r.PostForm["drawer_order"], r.PostForm["drawer_tab"], r.PostFormValue("drawer_move"))
		if len(exclude) == len(choices) {
			return tr("web_drawer_empty")
		}
	}
	sc := config.Get().Screen
	if slices.Equal(order, sc.DrawerOrder) && slices.Equal(exclude, sc.DrawerExclude) {
		return ""
	}
	if err := config.Set().Screen().DrawerTabs(order, exclude); err != nil {
		return trf("web_page_could_not_save_it_s", err.Error())
	}
	s.DrawerTabsChanged()
	return ""
}
