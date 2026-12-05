package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// haCalendars lists Home Assistant's calendars when access is configured; replaced in tests.
var haCalendars = func() []hass.Calendar {
	if !hass.Get().Ready() {
		return nil
	}
	list, _ := hass.Get().Calendars()
	return list
}

// calendarSourcesSection is which of Home Assistant's calendars this device shows (config.Calendar.Sources),
// a box for each. Any Home Assistant calendar chosen that Home Assistant no longer offers is kept in the
// list so it can be unticked; iCal links live in calendarLinksSection beside this card and stay untouched.
func calendarSourcesSection(w http.ResponseWriter, token string) {
	var offered []hass.Calendar
	if s, ok := w.(*sectionWriter); !ok || !s.finding {
		offered = haCalendars()
	}
	var chosen []string
	for _, id := range home.Get().CalendarSources() {
		if !strings.HasPrefix(id, config.CalendarLinkPrefix) {
			chosen = append(chosen, id)
		}
	}
	for _, id := range chosen {
		if !slices.ContainsFunc(offered, func(c hass.Calendar) bool { return c.ID == id }) {
			offered = append(offered, hass.Calendar{ID: id})
		}
	}
	sectionOpen(w, "calendars", tr("web_calendar_ha_title"), calendarSourcesSummary(offered, chosen)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "calendars")
	if len(offered) == 0 {
		fmt.Fprintf(w, `<p style="margin:0">%s</p>`, tr("web_calendar_ha_none"))
	}
	for _, c := range offered {
		name := c.Name
		if name == "" {
			name = c.ID
		}
		fmt.Fprintf(w, `<p style="margin:.3rem 0"><label><input type="checkbox" name="calendar" value="%s"%s> %s</label></p>`,
			html.EscapeString(c.ID), checked(slices.Contains(chosen, c.ID)), html.EscapeString(name))
	}
	fmt.Fprintf(w, `<p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_calendar_ha_note"), tr("web_save"))
	sectionClose(w)
}

// calendarSourcesSummary is the line on the shut card: the chosen Home Assistant calendars by name, or Off
// for none.
func calendarSourcesSummary(offered []hass.Calendar, chosen []string) []string {
	if len(chosen) == 0 {
		return []string{tr("web_off")}
	}
	var names []string
	for _, id := range chosen {
		name := id
		for _, c := range offered {
			if c.ID == id && c.Name != "" {
				name = c.Name
			}
		}
		names = append(names, name)
	}
	return []string{strings.Join(names, ", ")}
}

// saveCalendarSources saves the chosen Home Assistant calendars through the same writer the screen uses,
// keeping any iCal link calendars already shown.
func saveCalendarSources(r *http.Request) string {
	if err := r.ParseForm(); err != nil {
		return tr("web_calendar_ha_could_not_read_form")
	}
	ids := make([]string, 0, len(r.PostForm["calendar"]))
	for _, id := range r.PostForm["calendar"] {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if !strings.HasPrefix(id, "calendar.") || len(id) == len("calendar.") {
			return tr("web_calendar_ha_not_a_calendar")
		}
		ids = append(ids, id)
	}
	for _, existing := range home.Get().CalendarSources() {
		if strings.HasPrefix(existing, config.CalendarLinkPrefix) {
			ids = append(ids, existing)
		}
	}
	if err := home.Get().SetCalendarSources(ids); err != nil {
		return trf("web_calendar_ha_could_not_keep_s", err.Error())
	}
	slog.Info("setup page: Home Assistant calendars set", "count", len(r.PostForm["calendar"]))
	return ""
}

// calendarLinksSection is the calendars read from their iCal address (config.Calendar.Links). The
// addresses are secrets, so what is kept is listed by name only.
func calendarLinksSection(w http.ResponseWriter, token string) {
	links := config.Get().Calendar.Links
	sectionOpen(w, "calendar", tr("web_calendar_links_title"), calendarLinksSummary(links)...)
	if len(links) == 0 {
		fmt.Fprintf(w, `<p style="margin:0">%s</p>`, tr("web_calendar_none_yet"))
	}
	for _, l := range links {
		fmt.Fprintf(w, `<form method="post" action="/setup/save" style="display:flex;gap:.5rem;align-items:center;margin:.3rem 0">`)
		hidden(w, token, "calendar-remove")
		fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><span style="flex:1">%s</span>
		 <button type="submit" class="danger">%s</button></form>`, html.EscapeString(l.ID), html.EscapeString(l.Name), tr("web_remove"))
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "calendar")
	fmt.Fprintf(w, `<label for="calname">%s</label>
	 <input id="calname" name="name" maxlength="40" placeholder="%s" autocomplete="off">
	 <label for="calurl">%s</label>
	 <input id="calurl" name="url" type="url" inputmode="url" required placeholder="https://calendar.google.com/calendar/ical/.../basic.ics" autocomplete="off">
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_calendar_name"), trAttr("web_calendar_name_placeholder"), tr("web_calendar_ical_address"),
		tr("web_calendar_links_note"), tr("web_calendar_add"))
	sectionClose(w)
}

// calendarLinksSummary is the line on the shut card: the calendars by name. Their addresses are secrets
// and are never on it.
func calendarLinksSummary(links []config.CalendarLink) []string {
	if len(links) == 0 {
		return []string{tr("web_calendar_none_added")}
	}
	var names []string
	for _, l := range links {
		names = append(names, l.Name)
	}
	return []string{strings.Join(names, ", ")}
}

func saveCalendarLink(r *http.Request) string {
	name := strings.TrimSpace(r.PostFormValue("name"))
	addr := strings.TrimSpace(r.PostFormValue("url"))
	if name == "" {
		name = "Calendar"
	}
	if strings.ContainsAny(name+addr, "\r\n") {
		return tr("web_calendar_one_line_each")
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "webcal") {
		return tr("web_calendar_not_ical_address")
	}
	n, err := home.CheckCalendarLink(addr)
	if err != nil {
		return trf("web_calendar_could_not_read_s", err.Error())
	}
	if err := home.Get().AddCalendarLink(name, addr); err != nil {
		return trf("web_calendar_could_not_keep_s", err.Error())
	}
	slog.Info("setup page: a calendar link was added", "name", name, "host", u.Host, "events_this_month", n)
	return ""
}

func removeCalendarLink(r *http.Request) string {
	if err := home.Get().RemoveCalendarLink(strings.TrimSpace(r.PostFormValue("id"))); err != nil {
		return trf("web_calendar_could_not_remove_s", err.Error())
	}
	return ""
}

// calendarLookSection is how the calendar page looks: the screen's switches, each a choice here. A
// switch whose default goes by the screen's size shows that default until somebody changes it, and
// saving the form keeps only what was changed, so the default is not kept as if it had been chosen.
func calendarLookSection(w http.ResponseWriter, token string) {
	s := screen.Load()
	if s == nil || len(s.Calendar) == 0 {
		return
	}
	sectionOpen(w, "calendar-look", tr("web_calendar_look_title"))
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "calendar-look")
	for _, c := range s.Calendar {
		fmt.Fprintf(w, `<label for="look-%s">%s</label><select id="look-%s" name="look-%s">`,
			c.Key, html.EscapeString(c.Label), c.Key, c.Key)
		now := c.Now()
		for i, o := range c.Options {
			fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, i, selected(i == now), html.EscapeString(opt(o)))
		}
		fmt.Fprintf(w, `</select><p class="note">%s</p>`, html.EscapeString(c.Note))
	}
	fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_calendar_look_note"))
	alsoOnRow(w, token, "calendar-look")
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

func saveCalendarLook(r *http.Request) string {
	s := screen.Load()
	if s == nil || len(s.Calendar) == 0 {
		return tr("web_calendar_no_page")
	}
	pick := make([]int, len(s.Calendar))
	for i, c := range s.Calendar {
		v := r.PostFormValue("look-" + c.Key)
		if v == "" {
			pick[i] = -1 // not on the form sent: left as it is
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n >= len(c.Options) {
			return trf("web_calendar_not_a_choice_s", strings.ToLower(c.Label))
		}
		pick[i] = n
	}
	changed := 0
	for i, c := range s.Calendar {
		if pick[i] >= 0 && pick[i] != c.Now() {
			c.Choose(pick[i])
			changed++
		}
	}
	slog.Info("setup page: calendar look set", "changed", changed)
	return ""
}
