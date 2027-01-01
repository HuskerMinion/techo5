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
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

func init() { saves["realtime"] = saveRealtime }

// realtimeSlots is how many wake word slots can be chosen for it.
const realtimeSlots = 2

// houseToolsMost is the most the house tools' field takes, in characters: as many names as there can be,
// each as long as one can be, and the line's end after it. A list that can be kept is plain letters, so
// full it is some 5,300 bytes as sent and fits the form (maxBody) with the other fields; a paste of
// anything else that does not fit is told the form is too big, and was no list.
const houseToolsMost = config.MaxHouseTools * (config.MaxHouseToolName + 1)

var providerNames = map[string]string{"openai": "OpenAI", "xai": "xAI (Grok)", "gemini": "Google (Gemini)"}

// realtimeSection is realtime voice (config.Realtime): which provider, its key and the rest, and which wake
// word slots it answers. Neither the key nor the token is shown: each is written, or left alone. Choosing
// a slot for it is here only: Home Assistant has no switch for it.
func realtimeSection(w http.ResponseWriter, token string) {
	c := config.Get()
	rt := c.Realtime
	sectionOpen(w, "realtime", tr("web_realtime_title"), realtimeSummary(c)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "realtime")
	who := tr("web_realtime_provider_chosen")
	if n, ok := providerNames[rt.Provider]; ok {
		who = n
	}
	fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_realtime_warning_s", html.EscapeString(who)))
	fmt.Fprintf(w, `<label for="rtp">%s</label><select id="rtp" name="provider"><option value="">%s</option>`,
		tr("web_realtime_provider"), tr("web_realtime_none"))
	for _, p := range config.RealtimeProviders {
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, p, selected(rt.Provider == p), html.EscapeString(providerNames[p]))
	}
	own := trAttr("web_realtime_providers_own")
	fmt.Fprintf(w, `</select>
	 %s
	 <label for="rtend">%s</label>
	 <input id="rtend" name="endpoint" value="%s" placeholder="wss://relay.home.arpa/realtime" autocomplete="off">
	 <p class="note">%s</p>
	 <label for="rtmodel">%s</label>
	 <input id="rtmodel" name="model" value="%s" placeholder="%s" autocomplete="off">
	 <label for="rtvoice">%s</label>
	 <input id="rtvoice" name="voice" value="%s" placeholder="%s" autocomplete="off">
	 <label for="rtmin">%s</label>
	 <input id="rtmin" name="minutes" type="number" min="1" max="%d" value="%d">
	 <p class="note">%s</p>
	 %s
	 <p class="note">%s</p>
	 <label for="rthouse">%s</label>
	 <textarea id="rthouse" name="house" rows="%d" maxlength="%d" autocomplete="off" spellcheck="false" placeholder="script__movie_night">%s</textarea>
	 <p class="note">%s</p>`,
		secretField("rtkey", tr("web_realtime_key"), "key", rt.Key != "", "nokey"),
		tr("web_realtime_relay"), html.EscapeString(rt.Endpoint), tr("web_realtime_relay_note"),
		tr("web_realtime_model"), html.EscapeString(rt.Model), own,
		tr("web_realtime_voice"), html.EscapeString(rt.Voice), own,
		tr("web_realtime_minutes"), config.MaxDailyMinutes, rt.Daily(),
		trf("web_realtime_used_today_d_d", usedMinutes(rt), rt.Daily()),
		secretField("rtmcp", tr("web_realtime_mcp_token"), "mcp", rt.MCPToken != "", "nomcp"),
		tr("web_realtime_mcp_note"),
		tr("web_realtime_house_tools"), max(3, min(len(rt.HouseTools)+1, 10)), houseToolsMost,
		html.EscapeString(strings.Join(rt.HouseTools, "\n")), tr("web_realtime_house_tools_note"))
	fmt.Fprintf(w, `<p>%s</p>`, tr("web_realtime_answer_with"))
	for _, i := range realtimeChoices(c) {
		on, addons, name := false, false, trf("web_realtime_wake_word_d", i+1)
		if i < len(c.Wake.Words) {
			on, addons = c.Wake.Words[i].Realtime, c.Wake.Words[i].Talk != ""
			if id := c.Wake.Words[i].ID; id != "" {
				name = trf("web_realtime_wake_word_d_s", i+1, id)
			}
		}
		disabled, why := "", ""
		if addons {
			disabled, why = " disabled", ` <span class="note">`+tr("web_wakecall_addon")+`</span>`
		}
		fmt.Fprintf(w, `<label><input type="checkbox" name="slot%d" value="yes" style="width:auto"%s%s> %s</label>%s<br>`,
			i, checkedIf(on), disabled, html.EscapeString(name), why)
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

// realtimeSummary is the line on the shut card: Off until a wake word answers with it; then the
// provider and the minutes used today. Neither the key nor the token is said.
func realtimeSummary(c config.Config) []string {
	rt := c.Realtime
	on := false
	for _, i := range realtimeChoices(c) {
		on = on || i < len(c.Wake.Words) && c.Wake.Words[i].Realtime
	}
	if !on || rt.Provider == "" {
		return []string{tr("web_off")}
	}
	who := rt.Provider
	if n, ok := providerNames[rt.Provider]; ok {
		who = n
	}
	return []string{tr("web_on"), who, trf("web_realtime_min_today_d_d", usedMinutes(rt), rt.Daily())}
}

// realtimeChoices is the slots there are to choose: those with a wake word, the first always. Ticking
// one with no word would choose a slot nothing wakes.
func realtimeChoices(c config.Config) []int {
	slots := []int{0}
	for i := 1; i < min(realtimeSlots, len(c.Wake.Words)); i++ {
		if c.Wake.Words[i].ID != "" {
			slots = append(slots, i)
		}
	}
	return slots
}

func usedMinutes(rt config.Realtime) int {
	return (rt.Daily()*60 - rt.SecondsLeft(time.Now()) + 59) / 60
}

// saveRealtime keeps the form, refusing what could not work.
func saveRealtime(r *http.Request) string {
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	provider, endpoint := v("provider"), v("endpoint")
	if provider != "" && !slices.Contains(config.RealtimeProviders, provider) {
		return tr("web_realtime_not_a_provider")
	}
	if endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "wss" || u.Host == "" || u.User != nil {
			return tr("web_realtime_relay_bad")
		}
	}
	minutes, err := strconv.Atoi(v("minutes"))
	if err != nil || minutes < 1 || minutes > config.MaxDailyMinutes {
		return trf("web_realtime_minutes_range_d", config.MaxDailyMinutes)
	}
	if strings.ContainsAny(v("model")+v("voice")+r.PostFormValue("key")+r.PostFormValue("mcp"), "\r\n") {
		return tr("web_realtime_one_line_each")
	}
	// Read before anything is saved, so a list that is refused for what is in it changes nothing.
	house, err := config.ParseHouseTools(r.PostFormValue("house"))
	if err != nil {
		return trf("web_realtime_house_tools_bad_d", config.MaxHouseTools)
	}
	if err := config.Set().Realtime().Set(provider, endpoint, v("model"), v("voice"), minutes); err != nil {
		return trf("web_realtime_could_not_save_s", err.Error())
	}
	// The names are in the log when the list changes: it loosens the lockout, and this is where an owner
	// can see afterwards which tools were let through, and since when.
	if was := config.Get().Realtime.HouseTools; !slices.Equal(was, house) {
		if err := config.Set().Realtime().SetHouseTools(house); err != nil {
			return trf("web_realtime_could_not_save_s", err.Error())
		}
		slog.Info("setup page: realtime voice's house tools changed", "now", house, "were", was)
	}
	switch key := v("key"); {
	case r.PostFormValue("nokey") == "yes":
		_ = config.Set().Realtime().SetKey("")
	case key != "":
		_ = config.Set().Realtime().SetKey(key)
	}
	switch tok := v("mcp"); {
	case r.PostFormValue("nomcp") == "yes":
		_ = config.Set().Realtime().SetMCPToken("")
	case tok != "":
		_ = config.Set().Realtime().SetMCPToken(tok)
	}
	var chosen []int
	for _, i := range realtimeChoices(config.Get()) {
		on := r.PostFormValue(fmt.Sprintf("slot%d", i)) == "yes"
		was := i < len(config.Get().Wake.Words) && config.Get().Wake.Words[i].Realtime
		if on != was {
			if err := config.Set().Wake(i).Realtime(on); err != nil {
				return trf("web_realtime_could_not_save_s", err.Error())
			}
		}
		if on {
			chosen = append(chosen, i+1)
		}
	}
	if len(chosen) > 0 && !config.Get().Realtime.Ready() {
		return tr("web_realtime_saved_not_ready")
	}
	slog.Info("setup page: realtime voice saved", "provider", provider, "slots", chosen)
	return ""
}
