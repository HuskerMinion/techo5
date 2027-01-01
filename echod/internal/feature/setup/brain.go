package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
)

// listeningSection is how long the device listens again after an answer, and how many times in a row:
// Home Assistant's two settings for the first wake word, here for a device that has none.
func listeningSection(w http.ResponseWriter, token string) {
	sectionOpen(w, "listening", tr("web_brain_listening_title"),
		listeningSummary(int(wakeword.FollowUp(0).Seconds()), wakeword.FollowUps(0))...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "listening")
	fmt.Fprintf(w, `<label for="fu">%s</label>
	 <input id="fu" name="followup" type="number" min="0" max="30" value="%d">
	 <label for="fus">%s</label>
	 <input id="fus" name="followups" type="number" min="0" max="10" value="%d">
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_brain_keep_listening_for"), int(wakeword.FollowUp(0).Seconds()), tr("web_brain_times_in_a_row"), wakeword.FollowUps(0),
		tr("web_brain_listening_note"), tr("web_save"))
	sectionClose(w)
}

// listeningSummary is the line on the shut card: how long it listens again and how many times, or that
// it listens again only after a question.
func listeningSummary(seconds, times int) []string {
	if seconds <= 0 {
		return []string{tr("web_brain_only_after_question")}
	}
	out := []string{tr("web_on"), trf("web_brain_d_seconds", seconds)}
	if times > 0 {
		out = append(out, trf(plural(times, "web_brain_d_time_in_a_row", "web_brain_d_times_in_a_row"), times))
	}
	return out
}

func saveListening(r *http.Request) string {
	fu, err1 := strconv.Atoi(strings.TrimSpace(r.PostFormValue("followup")))
	fus, err2 := strconv.Atoi(strings.TrimSpace(r.PostFormValue("followups")))
	if err1 != nil || err2 != nil || fu < 0 || fu > 30 || fus < 0 || fus > 10 {
		return tr("web_brain_listening_limits")
	}
	wakeword.Get().SetFollowUp(0, fu)
	wakeword.Get().SetFollowUps(0, fus)
	return ""
}

// brainSection is where the voice answers come from: Home Assistant's Assist pipeline, or speech and a
// chat model reached directly (config.Brain). The key is never shown: it is written, or left alone.
//
// The servers, the model and its key are only for answering directly, and the page leaves them out
// while Home Assistant is chosen (.directonly, tabs.go). The search server, the page reader, the news
// and what the assistant should know stay: realtime voice uses them whichever is chosen here.
func brainSection(w http.ResponseWriter, token string) {
	b := config.Get().Brain
	sectionOpen(w, "brain", tr("web_brain_title"), brainSummary(b)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save?big=brain">`)
	hidden(w, token, "brain")
	fmt.Fprintf(w, `<label for="mode">%s</label>
	 <select id="mode" name="mode">
	  <option value=""%s>%s</option>
	  <option value="direct"%s>%s</option>
	 </select>
	 <p class="note">%s</p>
	 <div class="directonly">
	 <label for="stt">%s</label>
	 <input id="stt" name="stt" value="%s" placeholder="192.168.1.20:10300" autocomplete="off">
	 <label for="tts">%s</label>
	 <input id="tts" name="tts" value="%s" placeholder="192.168.1.20:10200" autocomplete="off">
	 <label for="voice">%s</label>
	 <input id="voice" name="voice" value="%s" placeholder="en_US-lessac-medium" autocomplete="off">
	 <label for="language">%s</label>
	 <input id="language" name="language" value="%s" placeholder="en" maxlength="8" autocomplete="off">
	 <label for="llm">%s</label>
	 <input id="llm" name="llm" value="%s" placeholder="http://192.168.1.20:8080/v1" autocomplete="off">
	 <label for="model">%s</label>
	 <input id="model" name="model" value="%s" placeholder="%s" autocomplete="off">
	 %s
	 </div>
	 <label for="search">%s</label>
	 <input id="search" name="search" type="url" inputmode="url" value="%s" placeholder="http://192.168.1.20:8888" autocomplete="off">
	 <p class="note">%s</p>
	 <label for="reader">%s</label>
	 <input id="reader" name="reader" type="url" inputmode="url" value="%s" placeholder="http://192.168.1.20:8891" autocomplete="off">
	 <p class="note">%s</p>
	 <label for="news">%s</label>
	 <textarea id="news" name="news" rows="3" maxlength="%d" placeholder="City Radio https://example.com/news.xml">%s</textarea>
	 <p class="note">%s</p>
	 <label for="prompt">%s</label>
	 <textarea id="prompt" name="prompt" rows="3" maxlength="%d">%s</textarea>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_brain_answered_by"),
		selected(b.Mode == config.BrainHomeAssistant), tr("web_brain_by_home_assistant"),
		selected(b.Mode == config.BrainDirect), tr("web_brain_by_direct"),
		tr("web_brain_direct_note"),
		tr("web_brain_stt"), html.EscapeString(b.STT), tr("web_brain_tts"), html.EscapeString(b.TTS),
		tr("web_brain_voice"), html.EscapeString(b.Voice), tr("web_brain_language"), html.EscapeString(b.Language),
		tr("web_brain_llm"), html.EscapeString(b.LLM), tr("web_brain_model"), html.EscapeString(b.Model), trAttr("web_brain_model_placeholder"),
		secretField("key", tr("web_brain_key"), "key", b.Key != "", "nokey"),
		tr("web_brain_search"), html.EscapeString(b.Search), tr("web_brain_search_note"),
		tr("web_brain_reader"), html.EscapeString(b.Reader), tr("web_brain_reader_note"),
		tr("web_brain_news"), brainNewsMost, html.EscapeString(b.News), tr("web_brain_news_note"),
		tr("web_brain_prompt"), brainPromptMost, html.EscapeString(b.Prompt), trf("web_brain_prompt_note_d", brainPromptMost),
		tr("web_save"))
	sectionClose(w)
}

// brainSummary is the line on the shut card: what answers, the model when it is answered directly and
// one is named, and whether it can search the web. The key is never said.
func brainSummary(b config.Brain) []string {
	var out []string
	if b.Mode == config.BrainDirect {
		out = append(out, tr("web_brain_directly"))
		if b.Model != "" {
			out = append(out, b.Model)
		}
	} else {
		out = append(out, "Home Assistant")
	}
	if b.Search != "" {
		out = append(out, tr("web_brain_web_search_on"))
	}
	return out
}

// boxLength is how long a text is to a box's maxlength: UTF-16 units, so a character outside the basic
// plane is two, and a line ending one, though a form sends it as CRLF.
func boxLength(s string) int {
	n := 0
	for _, r := range strings.ReplaceAll(s, "\r\n", "\n") {
		n++
		if r > 0xFFFF {
			n++
		}
	}
	return n
}

// saveBrain keeps the form, refusing what could not work rather than keeping it to fail at the next
// wake word.
//
// The instructions' limit is the box's maxlength, which only a browser keeps to, so it is checked here
// too: a longer text posted by anything else would be sent to the model with every conversation, and
// the page would then show a box holding more than it lets anybody type. Counted as the box counts
// (boxLength), so nothing the box takes is refused and nothing it would not take is kept.
func saveBrain(r *http.Request) string {
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	b := config.Brain{
		Mode:     config.BrainMode(v("mode")),
		STT:      v("stt"),
		TTS:      v("tts"),
		Voice:    v("voice"),
		Language: v("language"),
		LLM:      strings.TrimRight(v("llm"), "/"),
		Model:    v("model"),
		Search:   strings.TrimRight(v("search"), "/"),
		Reader:   strings.TrimRight(v("reader"), "/"),
		News:     strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("news"), "\r", "")),
		Prompt:   strings.TrimSpace(r.PostFormValue("prompt")),
	}
	if b.Mode != config.BrainHomeAssistant && b.Mode != config.BrainDirect {
		return tr("web_brain_unknown_mode")
	}
	for _, hp := range []struct{ problem, v string }{{"web_brain_stt_host_port", b.STT}, {"web_brain_tts_host_port", b.TTS}} {
		if hp.v == "" {
			continue
		}
		if _, port, err := net.SplitHostPort(hp.v); err != nil || port == "" {
			return tr(hp.problem)
		}
	}
	if b.LLM != "" {
		u, err := url.Parse(b.LLM)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return tr("web_brain_llm_address")
		}
	}
	if b.Search != "" {
		u, err := url.Parse(b.Search)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return tr("web_brain_search_address")
		}
	}
	if b.Reader != "" {
		u, err := url.Parse(b.Reader)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return tr("web_brain_reader_address")
		}
	}
	if _, err := b.NewsSources(); err != nil {
		return trf("web_brain_news_problem_s", err.Error())
	}
	if b.Mode == config.BrainDirect && (b.STT == "" || b.TTS == "" || b.LLM == "") {
		return tr("web_brain_direct_needs_three")
	}
	if strings.ContainsAny(b.Voice+b.Language+b.Model, "\r\n") {
		return tr("web_brain_one_line_each")
	}
	if boxLength(b.Prompt) > brainPromptMost {
		return trf("web_brain_prompt_too_long_d", brainPromptMost)
	}
	if err := config.Set().Brain().Set(b); err != nil {
		return trf("web_brain_save_failed_s", err.Error())
	}
	switch key := strings.TrimSpace(r.PostFormValue("key")); {
	case r.PostFormValue("nokey") == "yes":
		if err := config.Set().Brain().SetKey(""); err != nil {
			return trf("web_brain_remove_key_failed_s", err.Error())
		}
	case key != "":
		if strings.ContainsAny(key, "\r\n") {
			return tr("web_brain_key_one_line")
		}
		if err := config.Set().Brain().SetKey(key); err != nil {
			return trf("web_brain_save_key_failed_s", err.Error())
		}
	}
	slog.Info("setup page: the voice assistant was set", "mode", b.Mode, "stt", b.STT, "tts", b.TTS, "llm", b.LLM)
	return ""
}
