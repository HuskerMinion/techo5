package setup

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timezone"
	"github.com/HuskerMinion/techo5/echod/internal/lib/openmeteo"
)

// placeSection is where the device is, for its own weather, the weather alerts and the rain map
// (config.Home.Place), and how temperatures are shown. Home Assistant's own location and weather win
// where there is a Home Assistant; this is what a device without one goes by.
func placeSection(w http.ResponseWriter, token string) {
	h := config.Get().Home
	sectionOpen(w, "place", tr("web_weather_title"), placeSummary(h)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "place")
	if h.Place.Set() {
		fmt.Fprintf(w, `<p style="margin:0">%s</p>`,
			trf("web_weather_now_s_f_f", html.EscapeString(h.Place.Name), h.Place.Lat, h.Place.Lon))
	} else {
		fmt.Fprintf(w, `<p style="margin:0">%s</p>`, tr("web_weather_not_set_note"))
	}
	units := func(u string) string { return selected(h.Units == u) }
	fmt.Fprintf(w, `<label for="where">%s</label>
	 <input id="where" name="where" value="" placeholder="%s" autocomplete="off">
	 <p><label><input type="checkbox" name="zone" value="yes" checked style="width:auto"> %s</label></p>
	 <p class="note">%s</p>
	 <label for="units">%s</label>
	 <select id="units" name="units">
	  <option value=""%s>%s</option>
	  <option value="F"%s>%s</option>
	  <option value="C"%s>%s</option>
	 </select>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_weather_zip_or_town"), trAttr("web_weather_where_placeholder"), tr("web_weather_set_zone_too"),
		tr("web_weather_zone_restarts"), tr("web_weather_temperatures_in"),
		units(""), tr("web_weather_units_by_country"), units(config.UnitsF), tr("web_weather_fahrenheit"),
		units(config.UnitsC), tr("web_weather_celsius"), tr("web_weather_note"), tr("web_save"))
	sectionClose(w)
}

// placeSummary is the line on the shut card: the place, or Home Assistant's when there is none, and the
// units when they were chosen.
func placeSummary(h config.Home) []string {
	out := []string{tr("web_weather_not_set")}
	if h.Place.Set() {
		out = []string{h.Place.Name}
	}
	switch h.Units {
	case config.UnitsF:
		out = append(out, tr("web_weather_fahrenheit"))
	case config.UnitsC:
		out = append(out, tr("web_weather_celsius"))
	}
	return out
}

// savePlace looks the place up and keeps the first match. A bare five-digit number is a U.S. ZIP
// code: without saying so, the lookup finds the same number in other countries first.
func savePlace(r *http.Request) string {
	units := strings.TrimSpace(r.PostFormValue("units"))
	if units != "" && units != config.UnitsF && units != config.UnitsC {
		return tr("web_weather_unknown_unit")
	}
	if err := config.Set().Home().Units(units); err != nil {
		return trf("web_weather_could_not_save_units_s", err.Error())
	}
	where := strings.TrimSpace(r.PostFormValue("where"))
	if where == "" {
		home.Get().Poke()
		return ""
	}
	country := ""
	if len(where) == 5 && strings.IndexFunc(where, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
		country = "US"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	found, err := openmeteo.Find(ctx, where, country)
	if err != nil {
		return trf("web_weather_could_not_look_up_s", err.Error())
	}
	if len(found) == 0 {
		return trf("web_weather_no_place_s", where)
	}
	p := found[0]
	if err := config.Set().Home().Place(config.Place{Name: p.Name, Lat: p.Lat, Lon: p.Lon, Country: p.Country}); err != nil {
		return trf("web_weather_could_not_save_place_s", err.Error())
	}
	slog.Info("setup page: the device's place was set", "place", p.Name, "country", p.Country)
	// The same zone chosen again changes nothing, and would cost a restart.
	same := timezone.Get().SetHere() && timezone.Get().Current() == p.Zone
	if r.PostFormValue("zone") == "yes" && p.Zone != "" && !same {
		if err := timezone.Get().Choose(p.Zone); err != nil {
			return trf("web_weather_zone_not_saved_s_s", p.Zone, err.Error())
		}
	}
	home.Get().Poke()
	return ""
}
