package setup

import (
	"encoding/base64"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"rsc.io/qr"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timezone"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// First run on the setup page (feature/firstrun): the same steps as a Show's screen, as forms, one
// step a page. It is how a device with no screen is set up (a Dot, an Echo 2nd gen), and any device
// opens on it while first run is still to do. Getting in is the page's own rule: a press on the device
// lets the browser in, or the one-time code a phone is handed over Bluetooth (firstrun_code.go).

const firstRunPath = "/setup/firstrun"

func init() { routes[firstRunPath] = (*Feature).firstRunPage }

func (f *Feature) firstRunPage(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if !in {
		f.lockedPage(w, f.asking(token), "")
		return
	}
	if r.Method == http.MethodPost {
		f.firstRunSave(w, r, token)
		return
	}
	if !firstrun.Pending() {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	firstRunForm(w, token, r.URL.Query().Get("problem"), r.URL.Query().Get("key") != "")
}

// firstRunSave takes a step's form, and sends the browser back to the step it is on now.
func (f *Feature) firstRunSave(w http.ResponseWriter, r *http.Request, token string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr("web_firstrun_page_form_too_big"), http.StatusBadRequest)
		return
	}
	if !sameToken(r.PostFormValue("token"), token) {
		slog.Warn("setup page: a first-run form arrived without the page's own token")
		http.Error(w, tr("web_firstrun_page_form_not_ours"), http.StatusForbidden)
		return
	}
	step := firstrun.Step()
	problem, key := "", false
	switch r.PostFormValue("what") {
	case "next":
		firstrun.Go(firstrun.After(step))
	case "back":
		if firstrun.HasBack(step) {
			firstrun.Go(firstrun.Before(step))
		}
	case "language":
		if problem = saveLanguage(r.PostFormValue("language"), r.PostFormValue("clock") == "24"); problem == "" {
			firstrun.Go(firstrun.After(step))
		}
	case "finish":
		firstrun.Finish()
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	case "wifi":
		ssid := strings.TrimSpace(r.PostFormValue("ssid"))
		problem = joinWifiFrom(r, ssid)
	case "zone":
		zone := strings.TrimSpace(r.PostFormValue("zone"))
		var err error
		if zone == "" {
			err = timezone.Get().Follow()
		} else {
			err = timezone.Get().Choose(zone)
		}
		if err != nil {
			problem = trf("web_firstrun_page_zone_failed_s", err.Error())
		}
	case "name":
		if to := strings.TrimSpace(r.PostFormValue("name")); to != deviceName() {
			problem = firstrun.Rename(to)
		}
	case "room":
		room := strings.TrimSpace(r.PostFormValue("room"))
		if room == "Other" {
			room = strings.TrimSpace(r.PostFormValue("other"))
		}
		switch {
		case room == "":
			problem = tr("web_firstrun_page_choose_room")
		case len([]rune(room)) > firstrun.NameLimit:
			problem = trf("web_firstrun_page_room_too_long_d", firstrun.NameLimit)
		default:
			if err := firstrun.SetArea(room); err != nil {
				problem = trf("web_firstrun_page_room_failed_s", err.Error())
			}
		}
	case "adopt":
		if _, err := firstrun.OpenAdoption(); err != nil {
			problem = trf("web_firstrun_page_adopt_failed_s", err.Error())
		}
	case "key":
		key = true
	case "auto":
		firstrun.SetAutoInstall(r.PostFormValue("auto") == "yes")
	case "chime":
		go firstrun.Chime()
	}
	q := url.Values{}
	if problem != "" {
		q.Set("problem", problem)
	}
	if key {
		q.Set("key", "1")
	}
	to := firstRunPath
	if len(q) > 0 {
		to += "?" + q.Encode()
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// firstRunForm is the page for the step first run is on.
func firstRunForm(w http.ResponseWriter, token, problem string, showKey bool) {
	step := firstrun.Step()
	head(w)
	fmt.Fprintf(w, `<div class="wrap"><h1>%s</h1>`, html.EscapeString(deviceName()))
	if n, of := firstrun.Number(step); n > 0 {
		fmt.Fprintf(w, `<p class="sub">%s</p>`, trf("web_firstrun_page_step_d_of_d", n, of))
	} else {
		fmt.Fprintf(w, `<p class="sub">%s</p>`, tr("web_firstrun_page_setting_up"))
	}
	// The page's script comes last, after the foot: the Wi-Fi step's passphrase has a Show box.
	defer pageScript(w)
	defer fmt.Fprintf(w, `<p class="note"><a href="/setup?all=1">%s</a></p></div>`, tr("web_firstrun_page_all_settings"))
	if problem != "" {
		fmt.Fprintf(w, `<div class="banner bad">%s</div>`, html.EscapeString(problem))
	}
	form := func(what, label string, primary bool, fields string) {
		class := ""
		if !primary {
			class = ` class="quiet"`
		}
		fmt.Fprintf(w, `<form method="post" action="%s" style="display:inline-block;margin-right:.6rem">
		 <input type="hidden" name="token" value="%s"><input type="hidden" name="what" value="%s">%s
		 <button type="submit"%s>%s</button></form>`, firstRunPath, html.EscapeString(token), what, fields, class, html.EscapeString(label))
	}
	next := func(label string) { form("next", label, true, "") }
	if firstrun.HasBack(step) {
		// Last, under the step's own forms; the browser's back button only shows the step the device is on.
		defer form("back", tr("web_firstrun_page_back"), false, "")
	}

	switch step {
	case firstrun.Hello:
		hello := "web_firstrun_page_hello_s"
		if slices.Contains(firstrun.Steps(), firstrun.Language) {
			hello = "web_firstrun_page_hello_lang_s"
		}
		fmt.Fprintf(w, `<h2>%s</h2><p>%s</p>`, tr("web_firstrun_page_hello"), trf(hello, html.EscapeString(deviceName())))
		next(tr("web_firstrun_page_begin"))
	case firstrun.Language:
		firstRunLanguage(w, form)
	case firstrun.Wifi:
		st := firstrun.WifiStatus()
		fmt.Fprintf(w, `<h2>%s</h2>`, tr("web_firstrun_page_wifi"))
		if st.Connected {
			fmt.Fprintf(w, `<p>%s</p>`, trf("web_firstrun_page_on_s_at_s", html.EscapeString(st.SSID), html.EscapeString(st.Address)))
			if v6 := ipv6Words(); v6 != "" {
				fmt.Fprintf(w, `<p>%s</p>`, v6)
			}
		} else {
			fmt.Fprintf(w, `<p class="bad">%s</p>`, trf("web_firstrun_page_no_network_s", html.EscapeString(st.State)))
		}
		fmt.Fprintf(w, `<fieldset><legend>%s</legend><p class="note">%s</p>`,
			tr("web_firstrun_page_another_network"), tr("web_firstrun_page_another_network_note"))
		form("wifi", tr("web_firstrun_page_add_network"), false, `<label for="ssid">`+tr("web_firstrun_page_network_name")+`</label>
		 <input id="ssid" name="ssid" autocomplete="off">
		 `+passphraseField()+loginFieldsHTML()+`<br>`)
		macNote(w)
		fmt.Fprint(w, `</fieldset><p>`)
		next(tr("web_firstrun_page_next"))
		fmt.Fprint(w, `</p>`)
	case firstrun.Zone:
		fmt.Fprintf(w, `<h2>%s</h2><p>%s</p>`, tr("web_firstrun_page_zone"),
			trf("web_firstrun_page_clock_says_s", html.EscapeString(clockNow())))
		var b strings.Builder
		zoneSelectTo(&b)
		form("zone", tr("web_save"), false, b.String()+"<br>")
		next(tr("web_firstrun_page_next"))
	case firstrun.Name:
		fmt.Fprintf(w, `<h2>%s</h2>`, tr("web_firstrun_page_name_room"))
		form("name", tr("web_firstrun_page_rename"), false, fmt.Sprintf(`<label for="name">%s</label>
		 <input id="name" name="name" value="%s" maxlength="31" autocomplete="off">
		 <p class="note">%s</p>`,
			tr("web_firstrun_page_name"), html.EscapeString(deviceName()), tr("web_firstrun_page_rename_note")))
		if firstrun.HomeConnected() {
			fmt.Fprintf(w, `<p>%s</p>`, tr("web_firstrun_page_room_in_ha"))
		} else {
			room := deviceRoom()
			var b strings.Builder
			fmt.Fprintf(&b, `<label for="room">%s</label><select id="room" name="room">`, tr("web_firstrun_page_room"))
			for _, k := range firstrun.Rooms {
				on := k == room || (k == "Other" && room != "" && !isRoom(room))
				// The rooms are saved as they are and Home Assistant shows them as its areas, so they keep
				// their words, as on the screen; Other is a choice, not a room, and is in the page's words,
				// with its value kept as the form sends it.
				label, value := k, ""
				if k == "Other" {
					label = tr("web_firstrun_page_other")
					if label != k {
						value = ` value="Other"`
					}
				}
				fmt.Fprintf(&b, `<option%s%s>%s</option>`, value, selected(on), html.EscapeString(label))
			}
			other := ""
			if room != "" && !isRoom(room) {
				other = room
			}
			fmt.Fprintf(&b, `</select><label for="other">%s</label><input id="other" name="other" value="%s" maxlength="31" autocomplete="off">
			 <p class="note">%s</p>`, tr("web_firstrun_page_other"), html.EscapeString(other), tr("web_firstrun_page_room_note"))
			form("room", tr("web_firstrun_page_save_room"), false, b.String())
		}
		fmt.Fprint(w, `<p>`)
		next(tr("web_firstrun_page_next"))
		fmt.Fprint(w, `</p>`)
	case firstrun.Home:
		firstRunHome(w, form, next, showKey)
	case firstrun.Updates:
		firstrun.ArriveAtUpdates(nil)
		fmt.Fprintf(w, `<h2>%s</h2>`, tr("web_firstrun_page_updates"))
		v := firstrun.Offered()
		switch {
		case !firstrun.UpdatesChecked():
			fmt.Fprintf(w, `<p>%s</p><script>setTimeout(()=>location.reload(),3000)</script>`, tr("web_firstrun_page_looking"))
		case v == "":
			fmt.Fprintf(w, `<p>%s</p>`, tr("web_firstrun_page_up_to_date"))
		case firstrun.AutoInstall():
			fmt.Fprintf(w, `<p>%s</p>`, trf("web_firstrun_page_ready_tonight_s", html.EscapeString(v)))
		default:
			fmt.Fprintf(w, `<p>%s</p>`, trf("web_firstrun_page_ready_system_s", html.EscapeString(v)))
		}
		checked := ""
		if firstrun.AutoInstall() {
			checked = " checked"
		}
		form("auto", tr("web_save"), false, fmt.Sprintf(`<p><label><input type="checkbox" name="auto" value="yes"%s style="width:auto">
		 %s</label></p>
		 <p class="note">%s</p>`, checked, tr("web_firstrun_page_auto_install"), tr("web_firstrun_page_auto_note")))
		next(tr("web_firstrun_page_next"))
	case firstrun.Sound:
		fmt.Fprintf(w, `<h2>%s</h2><p>%s</p>`, tr("web_firstrun_page_sound_check"), tr("web_firstrun_page_sound_ask"))
		form("chime", tr("web_firstrun_page_play_sound"), false, "")
		next(tr("web_firstrun_page_heard_it"))
	case firstrun.Done:
		fmt.Fprintf(w, `<h2>%s</h2><p>%s</p>`, tr("web_firstrun_page_all_set"),
			trf(onThisDevice("web_firstrun_page_set_up_tap_s", "web_firstrun_page_set_up_press_s"), html.EscapeString(deviceName())))
		form("finish", tr("web_firstrun_page_finish"), true, "")
	}
}

// firstRunLanguage is the language step: the screen's language and its clock, as they are now, saved
// and on to the next step with one press. Choosing a language picks its usual clock, which can be
// changed before the press.
func firstRunLanguage(w http.ResponseWriter, form func(what, label string, primary bool, fields string)) {
	fmt.Fprintf(w, `<h2>%s</h2><p>%s</p>`, tr("web_firstrun_page_lang_clock"), tr("web_firstrun_page_lang_clock_intro"))
	now := firstrun.LanguageNow()
	var b strings.Builder
	fmt.Fprintf(&b, `<label for="language">%s</label><select id="language" name="language" onchange="frLang(this)">`, tr("web_firstrun_page_screen_language"))
	// The languages are named in their own words, whatever the page is in, so each can be found.
	for _, l := range firstrun.Languages {
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, l.Code, selected(l.Code == now), html.EscapeString(l.Name))
	}
	b.WriteString(`</select>`)
	on := config.Get().Screen.Clock24
	for _, c := range []struct {
		value, label string
		h24          bool
	}{{"12", "web_firstrun_page_clock_12", false}, {"24", "web_firstrun_page_clock_24", true}} {
		fmt.Fprintf(&b, `<p><label><input type="radio" name="clock" id="clock%s" value="%s"%s style="width:auto"> %s</label></p>`,
			c.value, c.value, checked(c.h24 == on), tr(c.label))
	}
	// Choosing a language picks the clock it usually goes with, as the screen's step does.
	b.WriteString(`<script>function frLang(s){document.getElementById(s.value==='en'?'clock12':'clock24').checked=true}</script>`)
	form("language", tr("web_firstrun_page_next"), true, b.String())
}

// saveLanguage saves the language step's form: the language only when it was changed, so a screen
// still matching every language's words keeps doing so, and the clock as it was chosen.
func saveLanguage(lang string, clock24 bool) string {
	known := false
	for _, l := range firstrun.Languages {
		known = known || l.Code == lang
	}
	if !known {
		return tr("web_firstrun_page_choose_language")
	}
	if err := firstrun.SaveLanguage(lang, clock24); err != nil {
		return err.Error()
	}
	return ""
}

// firstRunHome is the Home Assistant step: added with nothing typed (the setup page's window, api's
// adopt.go), or its key typed, with a QR code of it to scan; or the device on its own.
func firstRunHome(w http.ResponseWriter, form func(what, label string, primary bool, fields string), next func(string), showKey bool) {
	fmt.Fprint(w, `<h2>Home Assistant</h2>`)
	st := firstrun.WifiStatus()
	switch {
	case firstrun.HomeConnected():
		fmt.Fprintf(w, `<p>%s</p>`, tr("web_firstrun_page_ha_added"))
		next(tr("web_firstrun_page_next"))
		return
	case st.Address == "":
		fmt.Fprintf(w, `<p>%s</p>`, tr("web_firstrun_page_ha_no_network"))
		form("next", tr("web_firstrun_page_on_its_own"), true, "")
		return
	}
	// The page looks again by itself, so it says so once Home Assistant has added the device.
	fmt.Fprint(w, `<script>setTimeout(()=>location.reload(),5000)</script>`)
	if until := firstrun.AdoptUntil(); !until.IsZero() {
		left := max(1, int(time.Until(until).Minutes()+0.999))
		fmt.Fprintf(w, `<div class="banner ok">%s %s</div>
		 <p class="note">%s</p>`, tr("web_firstrun_page_add_now"), trf("web_firstrun_page_open_for_d", left), tr("web_firstrun_page_add_now_note"))
		form("next", tr("web_firstrun_page_skip"), false, "")
		return
	}
	if firstrun.Key() == "" {
		// No key at all (a gift install, a reset): any Home Assistant can add it, for as long as that lasts.
		fmt.Fprintf(w, `<div class="banner ok">%s</div>
		 <p class="note">%s</p>`, tr("web_firstrun_page_add_now"), tr("web_firstrun_page_no_key_note"))
		form("next", tr("web_firstrun_page_skip"), false, "")
		return
	}
	fmt.Fprintf(w, `<p>%s</p>`, tr("web_firstrun_page_add_or_key"))
	form("adopt", tr("web_firstrun_page_add_nothing"), true, "")
	form("key", tr("web_firstrun_page_type_key"), false, "")
	form("next", tr("web_firstrun_page_on_its_own"), false, "")
	if key := firstrun.Key(); showKey && key != "" {
		fmt.Fprintf(w, `<fieldset><legend>%s</legend><p>%s</p><p><code id="frkey" style="overflow-wrap:anywhere;word-break:break-all">%s</code></p>
		 <p><button type="button" class="quiet" onclick="frCopy(this)">%s</button></p>
		 <script>
		 // The page is plain HTTP, where a browser may refuse the clipboard: then the key is selected to copy.
		 function frCopy(b){const k=document.getElementById('frkey');
		  const pick=()=>{const r=document.createRange();r.selectNodeContents(k);const s=getSelection();s.removeAllRanges();s.addRange(r);b.textContent=%s};
		  if(navigator.clipboard&&window.isSecureContext){navigator.clipboard.writeText(k.textContent).then(()=>{b.textContent=%s},pick)}else{pick()}}
		 </script>`,
			tr("web_firstrun_page_the_key"), trf("web_firstrun_page_key_how_s", html.EscapeString(st.Address)), html.EscapeString(key),
			tr("web_firstrun_page_copy_key"), trJS("web_firstrun_page_selected_copy"), trJS("web_firstrun_page_copied"))
		if c, err := qr.Encode(key, qr.M); err == nil {
			c.Scale = 6
			fmt.Fprintf(w, `<p><img alt="%s" width="%d" height="%d" src="data:image/png;base64,%s"></p>
			 <p class="note">%s</p>`,
				trAttr("web_firstrun_page_key_qr_alt"), (c.Size+8)*6, (c.Size+8)*6, base64.StdEncoding.EncodeToString(c.PNG()),
				tr("web_firstrun_page_qr_note"))
		}
		fmt.Fprint(w, `</fieldset>`)
	}
}

// zoneSelectTo is zoneSelect, into a string for a form's fields.
func zoneSelectTo(b *strings.Builder) { zoneSelect(b) }

// clockNow is the time the device's clock shows.
func clockNow() string { return time.Now().Format("3:04 PM") }

// deviceRoom is the room first run chose.
func deviceRoom() string { return config.Get().Home.Area }

// isRoom is whether room is one of first run's listed rooms rather than one typed under Other.
func isRoom(room string) bool {
	for _, k := range firstrun.Rooms[:len(firstrun.Rooms)-1] {
		if k == room {
			return true
		}
	}
	return false
}

// resetSection clears the device for somebody else and starts first run (firstrun.Reset).
func resetSection(w http.ResponseWriter, token string) {
	sectionOpen(w, "giftreset", tr("web_firstrun_page_reset_title"))
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "giftreset")
	fmt.Fprintf(w, `<p style="margin:0">%s</p>
	 <p class="bad">%s</p>`, tr("web_firstrun_page_reset_what"), tr("web_firstrun_page_reset_warn"))
	if hass.Get().Ready() {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_firstrun_page_reset_ha_admin"))
	} else {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_firstrun_page_reset_ha_after"))
	}
	fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="understood" value="yes" style="width:auto">
	  %s</label></p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_firstrun_page_reset_understood"), tr("web_firstrun_page_reset_button"))
	sectionClose(w)
}
