package setup

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
)

// The settings of Polar's own settings screen that the rest of the page does not have. Its words are
// English and Italian, as Polar's screen is.

func init() { saves["echo"] = saveEcho }

// EchoScreen is the screen's brightness, which the screen's own feature holds (feature/polarui).
type EchoScreen struct {
	Brightness func() (percent int, auto bool)
	Set        func(percent int, auto bool)
}

var echoScreen *EchoScreen

// SetEchoScreen hands the page the screen's brightness.
func SetEchoScreen(s EchoScreen) { echoScreen = &s }

var answerSeconds = []int{0, 10, 20, -1}

func word2(en, it string) string {
	if config.Get().Screen.Language == "it" {
		return it
	}
	return en
}

func echoSection(w http.ResponseWriter, token string) {
	if echoScreen == nil {
		return
	}
	sc := config.Get().Screen
	pct, auto := echoScreen.Brightness()
	muted, _ := mute.Get().Muted()
	sectionOpen(w, "echo", "Echo", word2("Language, clock, screen, volume", "Lingua, orologio, schermo, volume"))
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "echo")
	fmt.Fprintf(w, `<label for="eclang">%s</label><select id="eclang" name="language">
	 <option value="en"%s>English</option><option value="it"%s>Italiano</option></select>`,
		word2("Language", "Lingua"), selected(sc.Language != "it"), selected(sc.Language == "it"))
	box := func(name, label string, on bool) {
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="%s" value="yes" style="width:auto"%s> %s</label></p>`,
			name, checkedIf(on), label)
	}
	box("clock24", word2("24-hour clock", "Orologio a 24 ore"), sc.Clock24)
	box("auto", word2("Auto brightness", "Luminosità automatica"), auto)
	box("mic", word2("Microphone on", "Microfono acceso"), !muted)
	number := func(name, label string, lo, hi, v int) {
		fmt.Fprintf(w, `<label for="ec%s">%s</label><input id="ec%s" name="%s" type="number" min="%d" max="%d" value="%d">`,
			name, label, name, name, lo, hi, v)
	}
	number("brightness", word2("Brightness (%)", "Luminosità (%)"), 1, 100, pct)
	number("volume", "Volume", 0, media.VolumeSteps, media.Get().Volume())
	fmt.Fprintf(w, `<label for="ecanswer">%s</label><select id="ecanswer" name="answer">`, word2("Answer stays", "La risposta resta"))
	names := []string{word2("5 seconds", "5 secondi"), word2("10 seconds", "10 secondi"), word2("20 seconds", "20 secondi"), word2("Until tapped", "Fino al tocco")}
	for i, s := range answerSeconds {
		fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, s, selected(sc.AnswerSeconds == s), names[i])
	}
	fmt.Fprintf(w, `</select><p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

// saveEcho checks the whole form before changing anything.
func saveEcho(r *http.Request) string {
	if echoScreen == nil {
		return word2("This device has no screen.", "Questo dispositivo non ha uno schermo.")
	}
	bad := word2("A value in the form is not valid.", "Un valore del modulo non è valido.")
	number := func(name string, lo, hi int) (int, bool) {
		n, err := strconv.Atoi(r.PostFormValue(name))
		return n, err == nil && n >= lo && n <= hi
	}
	language := r.PostFormValue("language")
	pct, okPct := number("brightness", 1, 100)
	volume, okVolume := number("volume", 0, media.VolumeSteps)
	answer, okAnswer := number("answer", -1, 20)
	if (language != "en" && language != "it") || !okPct || !okVolume || !okAnswer {
		return bad
	}
	yes := func(name string) bool { return r.PostFormValue(name) == "yes" }
	for _, err := range []error{
		config.Set().Screen().Language(language),
		firstrun.SetClock24(yes("clock24")),
		config.Set().Screen().AnswerSeconds(answer),
	} {
		if err != nil {
			return trf("web_music_could_not_save_s", err.Error())
		}
	}
	// Only what changed: setting the same again would still wake the screen or unmute.
	if was, auto := echoScreen.Brightness(); was != pct || auto != yes("auto") {
		echoScreen.Set(pct, yes("auto"))
	}
	if media.Get().Volume() != volume {
		media.Get().Set(volume)
	}
	if muted, err := mute.Get().Muted(); err == nil && muted == yes("mic") {
		mute.Get().Set(!yes("mic"))
	}
	return ""
}
