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
	 %s
	 <label for="rtmin">%s</label>
	 <input id="rtmin" name="minutes" type="number" min="1" max="%d" value="%d">
	 <p class="note">%s</p>
	 %s
	 <p class="note">%s</p>`,
		secretField("rtkey", tr("web_realtime_key"), "key", rt.Key != "", "nokey"),
		tr("web_realtime_relay"), html.EscapeString(rt.Endpoint), tr("web_realtime_relay_note"),
		tr("web_realtime_model"), html.EscapeString(rt.Model), own,
		tr("web_realtime_voice"), voiceField(rt, own),
		tr("web_realtime_minutes"), config.MaxDailyMinutes, rt.Daily(),
		trf("web_realtime_used_today_d_d", usedMinutes(rt), rt.Daily()),
		secretField("rtmcp", tr("web_realtime_mcp_token"), "mcp", rt.MCPToken != "", "nomcp"),
		tr("web_realtime_mcp_note"))
	fmt.Fprintf(w, `<p>%s</p>`, tr("web_realtime_answer_with"))
	for _, i := range realtimeChoices(c) {
		on, name := false, trf("web_realtime_wake_word_d", i+1)
		if i < len(c.Wake.Words) {
			on = c.Wake.Words[i].Realtime
			if id := c.Wake.Words[i].ID; id != "" {
				name = trf("web_realtime_wake_word_d_s", i+1, id)
			}
		}
		fmt.Fprintf(w, `<label><input type="checkbox" name="slot%d" value="yes" style="width:auto"%s> %s</label><br>`,
			i, checkedIf(on), html.EscapeString(name))
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

// geminiVoices are Google's prebuilt voices, each with how Google describes it. Gemini answers to one
// of these names only, so it is a list to choose from rather than a name to type.
var geminiVoices = [][2]string{
	{"Zephyr", "bright"}, {"Puck", "upbeat"}, {"Charon", "informative"}, {"Kore", "firm"},
	{"Fenrir", "excitable"}, {"Leda", "youthful"}, {"Orus", "firm"}, {"Aoede", "breezy"},
	{"Callirrhoe", "easy-going"}, {"Autonoe", "bright"}, {"Enceladus", "breathy"}, {"Iapetus", "clear"},
	{"Umbriel", "easy-going"}, {"Algieba", "smooth"}, {"Despina", "smooth"}, {"Erinome", "clear"},
	{"Algenib", "gravelly"}, {"Rasalgethi", "informative"}, {"Laomedeia", "upbeat"}, {"Achernar", "soft"},
	{"Alnilam", "firm"}, {"Schedar", "even"}, {"Gacrux", "mature"}, {"Pulcherrima", "forward"},
	{"Achird", "friendly"}, {"Zubenelgenubi", "casual"}, {"Vindemiatrix", "gentle"}, {"Sadachbia", "lively"},
	{"Sadaltager", "knowledgeable"}, {"Sulafat", "warm"},
}

// voiceField is the voice to choose: a list for Gemini, whose voices are known, and a name to type for
// the others. A voice saved that is not on the list stays on it, so saving the form does not lose it.
func voiceField(rt config.Realtime, own string) string {
	if rt.Provider != "gemini" {
		return fmt.Sprintf(`<input id="rtvoice" name="voice" value="%s" placeholder="%s" autocomplete="off">`,
			html.EscapeString(rt.Voice), own)
	}
	var b strings.Builder
	b.WriteString(`<select id="rtvoice" name="voice">`)
	fmt.Fprintf(&b, `<option value=""%s>%s</option>`, selected(rt.Voice == ""), own)
	known := rt.Voice == ""
	for _, v := range geminiVoices {
		known = known || v[0] == rt.Voice
		fmt.Fprintf(&b, `<option value="%s"%s>%s (%s)</option>`, v[0], selected(rt.Voice == v[0]), v[0], v[1])
	}
	if !known {
		fmt.Fprintf(&b, `<option value="%s" selected>%s</option>`, html.EscapeString(rt.Voice), html.EscapeString(rt.Voice))
	}
	b.WriteString(`</select>`)
	return b.String()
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
	if err := config.Set().Realtime().Set(provider, endpoint, v("model"), v("voice"), minutes); err != nil {
		return trf("web_realtime_could_not_save_s", err.Error())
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
