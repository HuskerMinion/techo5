package setup

import (
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// Wake words of the owner's own (lib/wake/own.go): a microWakeWord model and its .json, sent from the
// page together and kept on the device, so a wake word can be added without Home Assistant's
// custom_wake_words folder and a restart of Home Assistant.
//
// Home Assistant learns what the device can hear only when it asks, which it does as it connects, so
// a model added or removed here is followed by a reconnect once the device is idle (reconnect.go): the
// satellite's Wake word list has it soon after rather than at the next restart of either side.

// models is the device's wake word library; a test has one of its own.
var models = wake.Lib

// wakeWordsSection lists the wake words on the device, with Remove for the ones sent from here and
// the stock words the image carried, Put the stock words back when any stock word is missing, and
// takes a new one.
func wakeWordsSection(w http.ResponseWriter, token string) {
	ours := models().Ours()
	sectionOpen(w, "wakewords", tr("web_wakewords_title"), wakeWordsSummary(ours)...)
	if len(ours) == 0 {
		fmt.Fprintf(w, `<p style="margin-top:0">%s</p>`, tr("web_wakewords_none_yet"))
	}
	for _, m := range ours {
		switch {
		case m.Uploaded:
			fmt.Fprint(w, `<form method="post" action="/setup/save" style="margin:0">`)
			hidden(w, token, "wakeword-remove")
			fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><p style="margin:.3em 0"><strong>%s</strong>
			 <span class="note">(%s)</span> %s <button type="submit" class="quiet danger" style="margin-left:.5em">%s</button></p></form>`,
				html.EscapeString(m.ID), html.EscapeString(m.Phrase), html.EscapeString(m.ID),
				tr("web_wakewords_sent_from_page"), tr("web_remove"))
		case m.FromImage && wake.StockRestorable(m.ID):
			fmt.Fprint(w, `<form method="post" action="/setup/save" style="margin:0">`)
			hidden(w, token, "wakeword-remove-stock")
			fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><p style="margin:.3em 0"><strong>%s</strong>
			 <span class="note">(%s)</span> <span class="note">%s</span> <button type="submit" class="quiet danger" style="margin-left:.5em">%s</button></p></form>`,
				html.EscapeString(m.ID), html.EscapeString(m.Phrase), html.EscapeString(m.ID),
				tr("web_wakewords_came_with_device"), tr("web_remove"))
		case m.FromImage:
			fmt.Fprintf(w, `<p style="margin:.3em 0"><strong>%s</strong>
			 <span class="note">(%s)</span> <span class="note">%s</span></p>`,
				html.EscapeString(m.Phrase), html.EscapeString(m.ID), tr("web_wakewords_came_with_device"))
		default:
			fmt.Fprintf(w, `<p style="margin:.3em 0"><strong>%s</strong>
			 <span class="note">(%s)</span> <span class="note">%s</span></p>`,
				html.EscapeString(m.Phrase), html.EscapeString(m.ID), tr("web_wakewords_from_ha"))
		}
	}
	if models().HasMissingStock() {
		fmt.Fprint(w, `<form method="post" action="/setup/save" style="margin:.6em 0">`)
		hidden(w, token, "wakeword-restore")
		fmt.Fprintf(w, `<button type="submit" class="quiet">%s</button></form>`, tr("web_wakewords_put_back"))
	}
	fmt.Fprintf(w, `<div class="row"><div><label for="wwjson">%s</label>
	 <input id="wwjson" type="file" accept=".json,application/json"></div>
	 <div><label for="wwmodel">%s</label>
	 <input id="wwmodel" type="file" accept=".tflite"></div></div>
	 <p><button type="button" id="wwsend">%s</button></p>
	 <p id="wwsays" class="note">%s</p>
	 <script>
	 document.getElementById('wwsend').addEventListener('click', async () => {
	   const say = document.getElementById('wwsays');
	   const j = document.getElementById('wwjson').files[0], m = document.getElementById('wwmodel').files[0];
	   if (!j || !m) { say.textContent = %s; return; }
	   say.textContent = %s;
	   const fd = new FormData(); fd.append('token', %q); fd.append('manifest', j, 'model.json'); fd.append('model', m, 'model.tflite');
	   try {
	     const r = await fetch('/setup/wakeword', {method: 'POST', body: fd});
	     say.textContent = r.ok ? %s + await r.text() : await r.text();
	     if (r.ok) setTimeout(() => location.reload(), 1500);
	   } catch (e) { say.textContent = %s; }
	 });
	 </script>`, tr("web_wakewords_model_json"), tr("web_wakewords_model_tflite"), tr("web_wakewords_add"),
		tr("web_wakewords_add_note"), trJS("web_wakewords_choose_both"), trJS("web_wakewords_sending"), token,
		trJS("web_wakewords_kept_prefix"), trJS("web_wakewords_not_sent"))
	sectionClose(w)
}

// wakeWordsSummary is the line on the shut card: the wake words on the device, by their phrases.
func wakeWordsSummary(ours []wake.Model) []string {
	var names []string
	for _, m := range ours {
		name := m.Phrase
		if name == "" {
			name = m.ID
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return []string{tr("web_wakewords_none_added")}
	}
	return []string{strings.Join(names, ", ")}
}

// tooLarge is whether err is a request body stopped at the most it may be (http.MaxBytesReader).
func tooLarge(err error) bool {
	var big *http.MaxBytesError
	return errors.As(err, &big)
}

// listening is whether a slot is listening for the model, as the selection was last saved, or it is the
// stop word, the hang-up word or a command word: a model any of them has loaded would go on running
// whatever replaced it on disk.
func listening(id string) bool {
	wake := config.Get().Wake
	for _, s := range wake.Slots(wakeword.Slots) {
		if s.ID == id {
			return true
		}
	}
	if id == "" {
		return false
	}
	return wake.Stop.ModelID() == id || wake.Hangup.ModelID() == id || slices.ContainsFunc(wake.CommandWords(), func(w config.CommandWord) bool {
		return w.ID == id
	})
}

// wakeWordUpload takes a model from the page's script: the token, then the .json, then the .tflite,
// each read no further than the most it may be. The names the browser gives the files are not read.
func (f *Feature) wakeWordUpload(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		http.Error(w, tr("web_wakewords_not_let_in"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_wakewords_post_a_wake_word"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, wake.MaxOwnManifest+wake.MaxOwnModel+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, tr("web_wakewords_not_sent_from_page"), http.StatusBadRequest)
		return
	}
	// The form carries the session it came from, as every save does, so another site's page cannot
	// post a model here with a browser's cookie.
	p, err := mr.NextPart()
	if err != nil || p.FormName() != "token" {
		http.Error(w, tr("web_wakewords_not_from_page"), http.StatusForbidden)
		return
	}
	got, err := io.ReadAll(io.LimitReader(p, 256))
	if err != nil || !sameToken(string(got), token) {
		http.Error(w, tr("web_wakewords_not_from_page"), http.StatusForbidden)
		return
	}
	// Past the most the request may be, the body stops with an error of its own, which is the files
	// being too big rather than anything going wrong on the way.
	tooBig := trf("web_wakewords_too_big_d_d", wake.MaxOwnModel>>10, wake.MaxOwnManifest>>10)
	p, err = mr.NextPart()
	if tooLarge(err) {
		http.Error(w, tooBig, http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil || p.FormName() != "manifest" {
		http.Error(w, tr("web_wakewords_no_json"), http.StatusBadRequest)
		return
	}
	manifest, err := io.ReadAll(io.LimitReader(p, wake.MaxOwnManifest+1))
	if tooLarge(err) {
		http.Error(w, tooBig, http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, tr("web_wakewords_json_not_whole"), http.StatusBadRequest)
		return
	}
	p, err = mr.NextPart()
	if tooLarge(err) {
		http.Error(w, tooBig, http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil || p.FormName() != "model" {
		http.Error(w, tr("web_wakewords_no_tflite"), http.StatusBadRequest)
		return
	}
	model, err := io.ReadAll(io.LimitReader(p, wake.MaxOwnModel+1))
	if tooLarge(err) {
		http.Error(w, tooBig, http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, tr("web_wakewords_tflite_not_whole"), http.StatusBadRequest)
		return
	}
	m, err := models().AddOwn(manifest, model, listening)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.used()
	whenIdle.ask() // so Home Assistant asks again what the device can hear
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	fmt.Fprintf(w, "%s (%s)", m.Phrase, m.ID)
}

// removeWakeWord takes away one sent from the page. One a slot is listening for stays until another
// is chosen (RemoveOwn). If it replaced a stock word, the stock word comes back.
func removeWakeWord(r *http.Request) string {
	id := r.PostFormValue("id")
	if err := models().RemoveOwn(id, listening); err != nil {
		return err.Error()
	}
	whenIdle.ask()
	return ""
}

// removeStockWakeWord takes away a stock word the image carried and writes a marker so boot.sh does
// not copy it back on reboot. Held to the same in-use guard as removeWakeWord.
func removeStockWakeWord(r *http.Request) string {
	id := r.PostFormValue("id")
	if err := models().RemoveStock(id, listening); err != nil {
		return err.Error()
	}
	whenIdle.ask()
	return ""
}

// restoreStockWakeWords clears every removed-stock marker and copies missing stock words back from
// the image now.
func restoreStockWakeWords() string {
	if _, err := models().RestoreStock(); err != nil {
		return err.Error()
	}
	whenIdle.ask()
	return ""
}
