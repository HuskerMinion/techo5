package setup

import (
	"fmt"
	"html"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// speakerSection is what is changed most on Sound: the volume, the wake word, quiet hours, do
// not disturb, and on a device with a jack where the sound goes. The Dot has no screen to set these on.
//
// Each field carries what the page showed beside it, and a save changes only what was changed on the
// page: a volume turned up by voice while the page sat open is not put back by saving the wake word.
func speakerSection(w http.ResponseWriter, token string) {
	c := config.Get()
	p := media.Get()
	quiet := p.Quiet()
	if quiet == media.QuietCustom {
		from, to := p.QuietTimes()
		quiet = from + " – " + to
	}
	sectionOpen(w, "speaker", tr("web_speaker_title"), speakerSummary(p.Volume(), quiet, c.Home.DoNotDisturb)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "speaker")
	vol := p.Volume()
	fmt.Fprintf(w, `<label for="volume">%s</label>
	 <input id="volume" name="volume" type="number" min="0" max="%d" value="%d"><input type="hidden" name="was_volume" value="%d">`,
		trf("web_speaker_volume_d", media.VolumeSteps), media.VolumeSteps, vol, vol)
	if p.SpeakerGainAvailable() {
		gain := p.SpeakerGain()
		fmt.Fprintf(w, `<label for="gain">%s</label>
	 <input id="gain" name="gain" type="number" min="0" max="%d" step="1" value="%d"><input type="hidden" name="was_gain" value="%d">
	 <p>%s</p>`,
			tr("web_speaker_gain"), config.SpeakerGainMax, gain, gain, tr("web_speaker_gain_note"))
	}
	if p.LouderTopAvailable() {
		top := p.LouderTop()
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="top" value="yes" style="width:auto"%s> %s</label><input type="hidden" name="was_top" value="%t"></p>`, checkedIf(top), tr("web_speaker_louder_top"), top)
	}
	if p.JackSleepAvailable() {
		js := p.JackSleep()
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="jack_sleep" value="yes" style="width:auto"%s> %s</label><input type="hidden" name="was_jack_sleep" value="%t"></p>`, checkedIf(js), tr("web_speaker_jack_sleep"), js)
	}
	louder := c.Speaker.LouderSpeech
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="louder" value="yes" style="width:auto"%s> %s</label><input type="hidden" name="was_louder" value="%t"></p>`, checkedIf(louder), tr("web_speaker_louder_speech"), louder)

	if models := wake.Lib().AssistantModels(); len(models) > 0 {
		cur := heardWord(models)
		fmt.Fprintf(w, `<label for="wakeword">%s</label><select id="wakeword" name="wakeword">`, tr("web_speaker_wake_word"))
		// What is in force now is always the one shown, even when it is none of these (off, or a word
		// since removed): otherwise the list would show the first, and a save would put it in force.
		listed := false
		for _, m := range models {
			listed = listed || m.ID == cur
		}
		if !listed {
			label := tr("web_off")
			if cur != "" {
				label = strings.ReplaceAll(cur, "_", " ")
			}
			fmt.Fprintf(w, `<option value="%s" selected>%s</option>`, html.EscapeString(cur), html.EscapeString(label))
		}
		for _, m := range models {
			label := m.Phrase
			if label == "" {
				label = strings.ReplaceAll(m.ID, "_", " ")
			}
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(m.ID), selected(m.ID == cur), html.EscapeString(label))
		}
		fmt.Fprintf(w, `</select><input type="hidden" name="was_wakeword" value="%s">`, html.EscapeString(cur))
	}

	choiceField(w, "quiet", tr("web_speaker_quiet_hours"), p.QuietChoices(), p.Quiet())
	start, end := p.QuietTimes()
	fmt.Fprint(w, `<div class="row">`)
	for _, f := range [][3]string{{"quietstart", "ui_quiet_hours_start", start}, {"quietend", "ui_quiet_hours_end", end}} {
		fmt.Fprintf(w, `<div><label for="%s">%s</label><input id="%s" name="%s" type="time" value="%s"><input type="hidden" name="was_%s" value="%s"></div>`,
			f[0], html.EscapeString(tr(f[1])), f[0], f[0], f[2], f[0], f[2])
	}
	fmt.Fprint(w, `</div>`)
	night := p.NightVolume()
	fmt.Fprintf(w, `<label for="night">%s</label>
	 <input id="night" name="night" type="number" min="0" max="%d" value="%d"><input type="hidden" name="was_night" value="%d">`,
		tr("web_speaker_night_volume"), media.VolumeSteps, night, night)
	voiceOff, callOff := p.VoiceOffset(), p.CallOffset()
	fmt.Fprintf(w, `<label for="voicevol">%s</label>
	 <input id="voicevol" name="voicevol" type="number" min="-%d" max="%d" value="%d"><input type="hidden" name="was_voicevol" value="%d">
	 <label for="callvol">%s</label>
	 <input id="callvol" name="callvol" type="number" min="-%d" max="%d" value="%d"><input type="hidden" name="was_callvol" value="%d">`,
		tr("web_speaker_voice_volume"), media.VolumeSteps, media.VolumeSteps, voiceOff, voiceOff,
		tr("web_speaker_call_volume"), media.VolumeSteps, media.VolumeSteps, callOff, callOff)
	for _, t := range toneFields(c.Speaker) {
		fmt.Fprintf(w, `<label for="%s">%s</label>
	 <input id="%s" name="%s" type="number" min="-%d" max="%d" value="%d"><input type="hidden" name="was_%s" value="%d">`,
			t.name, tr(t.name)+", dB", t.name, t.name, toneMost, toneMost, t.db, t.name, t.db)
	}
	eq := p.SpeakerEQ()
	if !eq && p.ToneNeedsEQ() {
		fmt.Fprintf(w, `<p>%s</p>`, html.EscapeString(tr("ui_needs_speaker_eq_which_is_off")))
	}
	if p.EQAvailable() {
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="eq" value="yes" style="width:auto"%s> %s</label><input type="hidden" name="was_eq" value="%t"></p>`, checkedIf(eq), tr("web_speaker_eq"), eq)
	}
	if speaker.HasJack {
		choiceField(w, "output", tr("web_speaker_audio_output"), media.OutputChoices(), p.Output())
	}
	if speaker.Get().CanStereo() {
		st := p.Stereo()
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="stereo" value="yes" style="width:auto"%s> %s</label><input type="hidden" name="was_stereo" value="%t"></p>`, checkedIf(st), tr("web_speaker_stereo"), st)
	}

	dnd := c.Home.DoNotDisturb
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="dnd" value="yes" style="width:auto"%s> %s</label><input type="hidden" name="was_dnd" value="%t"></p>`, checkedIf(dnd), tr("web_speaker_dnd"), dnd)
	alsoOnRow(w, token, "speaker")
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

// toneMost is the most bass and treble go up or down, in dB.
const toneMost = int(asp.ToneRange)

// toneField is bass or treble: its name, which is the words' key too, and what it is now.
type toneField struct {
	name string
	db   int
	set  func(float64)
}

// toneFields is none on a board where they would do nothing.
func toneFields(c config.Speaker) []toneField {
	p := media.Get()
	if !p.ToneAvailable() {
		return nil
	}
	return []toneField{{"bass", int(math.Round(c.Bass)), p.SetBass}, {"treble", int(math.Round(c.Treble)), p.SetTreble}}
}

// speakerSummary is the speaker's line on its shut card: the volume, quiet hours when there are any,
// and do not disturb when it is on.
func speakerSummary(volume int, quiet string, dnd bool) []string {
	out := []string{trf("web_speaker_sum_volume_d_d", volume, media.VolumeSteps)}
	if quiet != "" && quiet != "Off" {
		out = append(out, trf("web_speaker_sum_quiet_hours_s", quiet))
	}
	if dnd {
		out = append(out, tr("web_speaker_sum_dnd"))
	}
	return out
}

// choiceField is a list of choices with what the page showed beside it.
func choiceField(w http.ResponseWriter, name, label string, choices []string, cur string) {
	fmt.Fprintf(w, `<label for="%s">%s</label><select id="%s" name="%s">`, name, html.EscapeString(label), name, name)
	for _, o := range choices {
		fmt.Fprintf(w, `<option%s>%s</option>`, selected(o == cur), html.EscapeString(o))
	}
	fmt.Fprintf(w, `</select><input type="hidden" name="was_%s" value="%s">`, name, html.EscapeString(cur))
}

func checkedIf(on bool) string {
	if on {
		return " checked"
	}
	return ""
}

// changed is a field's value when the page sent one that differs from what it showed.
func changed(r *http.Request, name string) (string, bool) {
	if _, ok := r.PostForm[name]; !ok {
		return "", false
	}
	v := r.PostFormValue(name)
	return v, v != r.PostFormValue("was_"+name)
}

// level reads a 0..VolumeSteps field that changed, and whether it did; a bad one is a problem to show,
// the words of the key bad with the most it can be.
func level(r *http.Request, name, bad string) (n int, ok bool, problem string) {
	v, ok := changed(r, name)
	if !ok {
		return 0, false, ""
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 || n > media.VolumeSteps {
		return 0, false, trf(bad, media.VolumeSteps)
	}
	return n, true, ""
}

// offset reads a -VolumeSteps..VolumeSteps field that changed, as level does for a level.
func offset(r *http.Request, name, bad string) (n int, ok bool, problem string) {
	return within(r, name, bad, media.VolumeSteps)
}

// within reads a -most..most field that changed.
func within(r *http.Request, name, bad string, most int) (n int, ok bool, problem string) {
	v, ok := changed(r, name)
	if !ok {
		return 0, false, ""
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < -most || n > most {
		return 0, false, trf(bad, most, most)
	}
	return n, true, ""
}

// quietAsked is what the page asks of quiet hours, to be put in force once the whole form is known to be good:
// a choice from the list, or the start and the end when either was changed or Custom was chosen. A choice made
// from the list wins over the times beside it.
func quietAsked(r *http.Request, p *media.Player) (set func(), problem string) {
	v, chosen := changed(r, "quiet")
	if chosen && !oneOf(v, p.QuietChoices()) {
		return nil, tr("web_speaker_unknown_quiet_hours")
	}
	if chosen && v != media.QuietCustom {
		return func() { p.SetQuiet(v) }, ""
	}
	start, startChanged := changed(r, "quietstart")
	end, endChanged := changed(r, "quietend")
	if !chosen && !startChanged && !endChanged {
		return func() {}, ""
	}
	if _, _, ok := config.ParseWindow(start + "-" + end); !ok {
		return nil, tr("web_speaker_bad_quiet_times")
	}
	return func() { _ = p.SetQuietTimes(start, end) }, ""
}

func saveSpeaker(r *http.Request) string {
	_ = r.ParseForm()
	p := media.Get()
	// The numbers are read before anything is saved, so a mistyped one saves nothing rather than half.
	vol, volChanged, problem := level(r, "volume", "web_speaker_bad_volume_d")
	if problem != "" {
		return problem
	}
	night, nightChanged, problem := level(r, "night", "web_speaker_bad_night_volume_d")
	if problem != "" {
		return problem
	}
	voiceOff, voiceChanged, problem := offset(r, "voicevol", "web_speaker_bad_voice_volume_d_d")
	if problem != "" {
		return problem
	}
	callOff, callChanged, problem := offset(r, "callvol", "web_speaker_bad_call_volume_d_d")
	if problem != "" {
		return problem
	}
	gain, gainChanged, problem := gainLevel(r, p.SpeakerGainAvailable())
	if problem != "" {
		return problem
	}
	setQuiet, problem := quietAsked(r, p)
	if problem != "" {
		return problem
	}
	tones := toneFields(config.Get().Speaker)
	toneChanged := make([]bool, len(tones))
	for i := range tones {
		if tones[i].db, toneChanged[i], problem = within(r, tones[i].name, "web_speaker_bad_tone_d_d", toneMost); problem != "" {
			return problem
		}
	}
	if gainChanged {
		if err := p.SetSpeakerGain(gain); err != nil {
			return trf("web_speaker_gain_not_saved_s", err.Error())
		}
	}
	if volChanged {
		p.Adjust(vol - p.Volume())
	}
	// Off is shown, but not chosen here: the page offers words, and the screen or Home Assistant turns it off.
	if v, ok := changed(r, "wakeword"); ok && v != "" {
		m, known := wake.Find(wake.Lib().AssistantModels(), v)
		if !known {
			return tr("web_speaker_unknown_wake_word")
		}
		if m.NotSetUp {
			voice.Get().ChooseWakeWord(v) // not aside: the page that comes back names the word used instead
		} else {
			// Loading a model takes a moment; the screen does it aside too.
			safe.Go("wake word from the setup page", func() { voice.Get().ChooseWakeWord(v) })
		}
	}
	setQuiet()
	if nightChanged {
		p.SetNightVolume(night)
	}
	if voiceChanged {
		p.SetVoiceOffset(voiceOff)
	}
	if callChanged {
		p.SetCallOffset(callOff)
	}
	for i, t := range tones {
		if toneChanged[i] {
			t.set(float64(t.db))
		}
	}
	if v, ok := changed(r, "output"); ok && speaker.HasJack {
		if !oneOf(v, media.OutputChoices()) {
			return tr("web_speaker_unknown_output")
		}
		p.SetOutput(v)
	}
	// A checkbox left clear sends nothing, so these are read from whether they came.
	if was := r.PostFormValue("was_stereo"); was != "" && speaker.Get().CanStereo() {
		if on := r.PostFormValue("stereo") == "yes"; strconv.FormatBool(on) != was {
			p.SetStereo(on)
		}
	}
	if was := r.PostFormValue("was_eq"); was != "" {
		if on := r.PostFormValue("eq") == "yes"; strconv.FormatBool(on) != was {
			p.SetSpeakerEQ(on)
		}
	}
	if was := r.PostFormValue("was_top"); was != "" && p.LouderTopAvailable() {
		if on := r.PostFormValue("top") == "yes"; strconv.FormatBool(on) != was {
			p.SetLouderTop(on)
		}
	}
	if was := r.PostFormValue("was_jack_sleep"); was != "" && p.JackSleepAvailable() {
		if on := r.PostFormValue("jack_sleep") == "yes"; strconv.FormatBool(on) != was {
			p.SetJackSleep(on)
		}
	}
	if was := r.PostFormValue("was_louder"); was != "" {
		if on := r.PostFormValue("louder") == "yes"; strconv.FormatBool(on) != was {
			p.SetLouderSpeech(on)
		}
	}
	if was := r.PostFormValue("was_dnd"); was != "" {
		if on := r.PostFormValue("dnd") == "yes"; strconv.FormatBool(on) != was {
			phone.Get().SetDoNotDisturb(on)
		}
	}
	slog.Info("setup page: speaker and voice saved")
	return ""
}

// heardWord is the wake word the page shows as chosen. A saved word that is not set up is not listened for,
// so that is the word running in its place.
func heardWord(models []wake.Model) string {
	id := config.Get().Wake.Slot(0).ID
	if m, ok := wake.Find(models, id); ok && m.NotSetUp {
		if running := voice.Get().ActiveWakeWords(); len(running) > 0 {
			return running[0]
		}
	}
	return id
}

// wordNotSetUp is what a save says when the wake word chosen is not set up: the word used instead, and
// where to set it up.
func wordNotSetUp() string {
	models := wake.Lib().AssistantModels()
	heard := heardWord(models)
	if m, ok := wake.Find(models, heard); ok && m.Phrase != "" {
		heard = m.Phrase
	}
	return tr("web_page_done_saved") + " " +
		trf("web_speaker_word_not_set_up_s", heard, tr("web_tabs_voice"), tr("web_wakewords_title"))
}

func gainLevel(r *http.Request, available bool) (n int, ok bool, problem string) {
	v, ok := changed(r, "gain")
	if !ok {
		return 0, false, ""
	}
	if !available {
		return 0, false, tr("web_speaker_gain_unsupported")
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 || n > config.SpeakerGainMax {
		return 0, false, trf("web_speaker_bad_gain_d", config.SpeakerGainMax)
	}
	return n, true, ""
}

func oneOf(v string, list []string) bool {
	for _, o := range list {
		if o == v {
			return true
		}
	}
	return false
}
