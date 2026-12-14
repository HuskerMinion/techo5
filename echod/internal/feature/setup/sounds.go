package setup

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// Sounds of the owner's own (hardware/speaker/own_sounds.go): a WAVE file for any of the sounds a
// request makes, sent from the page one at a time and checked the way the player checks it before it
// is kept, so a file that would only play the stock sound in its place is refused with the reason
// instead. Nothing is converted here: the device has no converter on every model, and a page that
// says what format it needs is better than one that works on some devices only.
//
// Each row is a plain form with an Upload button, so it works without script and the page comes back
// saying what happened, as every save does. A sound is small enough to send as it is.

// soundTitles is what each sound is called on the page, and when it plays: the keys of those words,
// translated where the page is drawn.
var soundTitles = map[string][2]string{
	"wake_word_triggered": {"web_sounds_wake", "web_sounds_wake_when"},
	"failure":             {"web_sounds_failure", "web_sounds_failure_when"},
	"canceled":            {"web_sounds_canceled", "web_sounds_canceled_when"},
	"timer_finished":      {"web_sounds_timer_finished", "web_sounds_timer_finished_when"},
	"alarm":               {"web_sounds_alarm", "web_sounds_alarm_when"},
	"mute_switch_on":      {"web_sounds_mute", "web_sounds_mute_when"},
	"mute_switch_off":     {"web_sounds_unmute", "web_sounds_unmute_when"},
	"listening_ended":     {"web_sounds_listening_ended", "web_sounds_listening_ended_when"},
	"button_press":        {"web_sounds_button", "web_sounds_button_when"},
	"volume_change":       {"web_sounds_volume", "web_sounds_volume_when"},
	"bluetooth_connected": {"web_sounds_bluetooth_connected", "web_sounds_bluetooth_connected_when"},
	"drop_in":             {"web_sounds_drop_in", "web_sounds_drop_in_when"},
	"announcement":        {"web_sounds_announcement", "web_sounds_announcement_when"},
	"intercom_ring":       {"web_sounds_intercom_ring", "web_sounds_intercom_ring_when"},
	"siren_fire":          {"web_sounds_siren_fire", "web_sounds_siren_fire_when"},
	"siren_co":            {"web_sounds_siren_co", "web_sounds_siren_co_when"},
	"siren_burglary":      {"web_sounds_siren_burglary", "web_sounds_siren_burglary_when"},
	"siren_water":         {"web_sounds_siren_water", "web_sounds_siren_water_when"},
}

// soundsSection lists the sounds, whether each is the device's own or one sent here, and takes a file
// for any of them.
func soundsSection(w http.ResponseWriter, token string) {
	sectionOpen(w, "sounds", tr("web_sounds_title"), soundsSummary(speaker.OwnSounds(), speaker.OwnState)...)
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, tr("web_sounds_intro"))
	for _, name := range speaker.OwnSounds() {
		title := [2]string{tr(soundTitles[name][0]), tr(soundTitles[name][1])}
		has, problem := speaker.OwnState(name)
		state := tr("web_sounds_device_own")
		switch {
		case has && problem != "":
			state = `<span class="bad">` + trf("web_sounds_yours_bad_s", html.EscapeString(problem)) + `</span>`
		case has:
			state = `<span class="ok">` + tr("web_sounds_yours") + `</span>`
		}
		fmt.Fprintf(w, `<p style="margin:1rem 0 0">%s</p><div class="btns" style="margin-top:.4rem">`,
			trf("web_sounds_row_s_s_s", html.EscapeString(title[0]), html.EscapeString(title[1]), state))
		fmt.Fprint(w, `<form method="post" action="/setup/save" style="margin:0">`)
		hidden(w, token, "sound-play")
		fmt.Fprintf(w, `<input type="hidden" name="sound" value="%s"><button type="submit" class="quiet">%s</button></form>`,
			html.EscapeString(name), tr("web_play"))
		// The token comes first and the sound's name next, ahead of the file: the order the fields are in
		// is the order the browser sends them, and the order the device reads them in.
		fmt.Fprintf(w, `<form method="post" action="/setup/sound" enctype="multipart/form-data"%s
		 style="margin:0;display:flex;gap:.5rem;flex:1;flex-wrap:wrap;align-items:center">
		 <input type="hidden" name="token" value="%s"><input type="hidden" name="sound" value="%s">
		 <input type="file" name="file" accept=".wav,audio/wav" required style="width:auto;flex:1;min-width:12rem"
		  aria-label="%s">
		 <button type="submit" class="quiet">%s</button></form>`,
			busy(busySound), html.EscapeString(token), html.EscapeString(name),
			html.EscapeString(trf("web_sounds_recording_for_s", title[0])), tr("web_sounds_upload"))
		if has {
			fmt.Fprint(w, `<form method="post" action="/setup/save" style="margin:0">`)
			hidden(w, token, "sound-remove")
			fmt.Fprintf(w, `<input type="hidden" name="sound" value="%s"><button type="submit" class="quiet danger">%s</button></form>`,
				html.EscapeString(name), tr("web_sounds_use_device_own"))
		}
		fmt.Fprint(w, `</div>`)
	}
	soundPackSection(w, token)
	fmt.Fprintf(w, `<p class="note">%s</p>`,
		trf("web_sounds_format_note_s", `<code>ffmpeg -i chime.mp3 -ac 1 -ar 48000 -c:a pcm_s16le chime.wav</code>`))
	sectionClose(w)
}

// soundsSummary is the line on the shut card: how many of the sounds are the owner's own, and how many
// of those do not play.
func soundsSummary(names []string, state func(string) (bool, string)) []string {
	own, bad := 0, 0
	for _, name := range names {
		has, problem := state(name)
		if has {
			own++
			if problem != "" {
				bad++
			}
		}
	}
	if own == 0 {
		return []string{tr("web_sounds_all_device_own")}
	}
	out := []string{trf("web_sounds_d_of_your_own", own)}
	if bad > 0 {
		out = append(out, trf("web_sounds_d_do_not_play", bad))
	}
	return out
}

// sound takes one recording from a row's form: the token, then which sound it is for, then the file.
// The token is checked before anything else is read, and the file is never read past the most a sound
// can be. The page comes back to the tab, saying whether it was kept and if not why, as a save does.
func (f *Feature) sound(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		notLetIn(w)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_sounds_post_a_sound"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, speaker.MaxOwnUpload+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, tr("web_sounds_not_a_sound_from_page"), http.StatusBadRequest)
		return
	}
	// The form carries the session it came from, as every save does, so another site's page cannot
	// post a sound here with a browser's cookie.
	p, err := mr.NextPart()
	if err != nil || p.FormName() != "token" {
		http.Error(w, tr("web_sounds_not_from_page"), http.StatusForbidden)
		return
	}
	got, err := io.ReadAll(io.LimitReader(p, 256))
	if err != nil || !sameToken(string(got), token) {
		http.Error(w, tr("web_sounds_not_from_page"), http.StatusForbidden)
		return
	}
	problem := receiveSound(mr)
	if problem == "" {
		f.used()
		http.Redirect(w, r, back("sounds", "saved", "1"), http.StatusSeeOther)
		return
	}
	slog.Warn("setup page: a sound was refused", "problem", problem)
	http.Redirect(w, r, back("sounds", "problem", problem), http.StatusSeeOther)
}

// receiveSound reads which sound, then the file, and keeps it; what went wrong, or "". Which sound is
// a name from the list, looked up there; what the browser called its file is not read at all.
func receiveSound(mr *multipart.Reader) string {
	p, err := mr.NextPart()
	if err != nil || p.FormName() != "sound" {
		return tr("web_sounds_no_sound_named")
	}
	name, err := io.ReadAll(io.LimitReader(p, 64))
	if err != nil {
		return tr("web_sounds_no_sound_named")
	}
	if _, ok := soundTitles[string(name)]; !ok {
		return tr("web_sounds_not_a_sound")
	}
	p, err = mr.NextPart()
	if tooLarge(err) {
		return tooBigSound()
	}
	if err != nil || p.FormName() != "file" {
		return tr("web_sounds_no_file")
	}
	body := &readErr{r: p}
	if err := speaker.SaveOwn(string(name), body); err != nil {
		if tooLarge(body.err) {
			return tooBigSound()
		}
		return err.Error()
	}
	return ""
}

// tooBigSound is what a sound over the most a request may be is told.
func tooBigSound() string { return trf("web_sounds_too_big_d", speaker.MaxOwnUpload>>10) }

// readErr is a reader that keeps the error it stopped with, for when what reads it says only that it
// failed.
type readErr struct {
	r   io.Reader
	err error
}

func (r *readErr) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}

func playSound(r *http.Request) string {
	name := r.PostFormValue("sound")
	if _, ok := soundTitles[name]; !ok {
		return tr("web_sounds_not_a_sound")
	}
	if err := speaker.PreviewOwn(name); err != nil {
		return err.Error()
	}
	return ""
}

func removeSound(r *http.Request) string {
	name := r.PostFormValue("sound")
	if _, ok := soundTitles[name]; !ok {
		return tr("web_sounds_not_a_sound")
	}
	if err := speaker.RemoveOwn(name); err != nil {
		return trf("web_sounds_could_not_remove_s", err.Error())
	}
	return ""
}

// soundPackSection saves every sound of your own as one file, and loads such a file.
func soundPackSection(w http.ResponseWriter, token string) {
	fmt.Fprintf(w, `<p style="margin:1.2rem 0 0">%s</p>
	 <div class="btns" style="margin-top:.4rem">
	 <a href="/setup/soundpack" download>%s</a>
	 <form method="post" action="/setup/soundpack" enctype="multipart/form-data"%s
	  style="margin:0;display:flex;gap:.5rem;flex:1;flex-wrap:wrap;align-items:center">
	  <input type="hidden" name="token" value="%s">
	  <input type="file" name="file" accept="%s" required style="width:auto;flex:1;min-width:12rem"
	   aria-label="%s">
	  <button type="submit" class="quiet">%s</button></form></div>`,
		tr("web_sounds_pack_intro"), tr("web_sounds_save_pack"), busy(busyPack), html.EscapeString(token), speaker.PackExt,
		trAttr("web_sounds_pack_aria"), tr("web_sounds_load_pack"))
}

// soundPack is the pack for download (GET) and for loading (POST). Both need a browser let in, and a
// load needs the page's token ahead of the file, as a sound does.
func (f *Feature) soundPack(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		notLetIn(w)
		return
	}
	if r.Method == http.MethodGet {
		var buf bytes.Buffer
		if err := speaker.PackSounds(&buf); err != nil {
			http.Redirect(w, r, back("sounds", "problem", err.Error()), http.StatusSeeOther)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="sounds`+speaker.PackExt+`"`)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(buf.Bytes())
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_sounds_get_or_post_pack"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, speaker.MaxPack+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, tr("web_sounds_not_a_pack_from_page"), http.StatusBadRequest)
		return
	}
	p, err := mr.NextPart()
	if err != nil || p.FormName() != "token" {
		http.Error(w, tr("web_sounds_not_from_page"), http.StatusForbidden)
		return
	}
	got, err := io.ReadAll(io.LimitReader(p, 256))
	if err != nil || !sameToken(string(got), token) {
		http.Error(w, tr("web_sounds_not_from_page"), http.StatusForbidden)
		return
	}
	problem := ""
	p, err = mr.NextPart()
	switch {
	case tooLarge(err):
		problem = trf("web_sounds_pack_too_big_d", speaker.MaxPack>>20)
	case err != nil || p.FormName() != "file":
		problem = tr("web_sounds_no_file")
	default:
		body := &readErr{r: p}
		b, _ := io.ReadAll(io.LimitReader(body, speaker.MaxPack+1))
		if tooLarge(body.err) {
			problem = trf("web_sounds_pack_too_big_d", speaker.MaxPack>>20)
		} else if _, err := speaker.LoadPack(b); err != nil {
			problem = err.Error()
		}
	}
	if problem != "" {
		slog.Warn("setup page: a sound pack was refused", "problem", problem)
		http.Redirect(w, r, back("sounds", "problem", problem), http.StatusSeeOther)
		return
	}
	f.used()
	http.Redirect(w, r, back("sounds", "saved", "1"), http.StatusSeeOther)
}
