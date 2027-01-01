package setup

import (
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// The settings as a file, from the System tab: saved, and given back to this device after a reinstall,
// or to another to start it off the same way (config.Export, config.Restored). Restoring asks first,
// with what it would change, and then restarts the daemon, since everything reads its settings as it
// starts.

const (
	// maxSettings is far more than any device's settings.
	maxSettings = 512 << 10

	// restoreFor is how long a file looked at waits to be applied.
	restoreFor = 10 * time.Minute
)

// waiting is a settings file that has been looked at and not yet applied: one, for the browser that
// sent it.
//
// What is held is the file itself, not what it made of the settings then: it is applied to the settings
// as they are when somebody says yes (config.Writer.Restore), so nothing changed in between is undone.
var waiting struct {
	sync.Mutex
	token string
	file  []byte
	at    time.Time
}

// forgetWaiting drops the file held, applied or not.
func forgetWaiting() {
	waiting.Lock()
	waiting.token, waiting.file, waiting.at = "", nil, time.Time{}
	waiting.Unlock()
}

// settingsFileSection offers the file and takes one back.
func settingsFileSection(w http.ResponseWriter, token string) {
	sectionOpen(w, "settingsfile", tr("web_settingsfile_title"))
	fmt.Fprintf(w, `<p>%s</p>
	 <p class="note">%s</p>`, tr("web_settingsfile_download"), tr("web_settingsfile_left_out"))
	fmt.Fprintf(w, `<form method="post" action="/setup/restore" enctype="multipart/form-data"%s>
	 <input type="hidden" name="token" value="%s">
	 <label for="settingsfile">%s</label>
	 <input id="settingsfile" name="file" type="file" accept=".json,application/json" required>
	 <p class="note">%s</p>
	 <div class="btns"><button type="submit">%s</button></div></form>`,
		busy(busyLook), html.EscapeString(token), tr("web_settingsfile_restore_from"), tr("web_settingsfile_shown_first"),
		tr("web_settingsfile_look"))
	sectionClose(w)
}

// settingsFile hands over the settings as a file.
func (f *Feature) settingsFile(w http.ResponseWriter, r *http.Request) {
	if _, in := f.session(r); !in {
		notLetIn(w)
		return
	}
	b, err := config.Export(config.Get(), layout.Model, layout.Version)
	if err != nil {
		http.Error(w, trf("web_settingsfile_write_failed_s", err.Error()), http.StatusInternalServerError)
		return
	}
	slog.Info("setup page: settings downloaded")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="techo5-settings.json"`)
	_, _ = w.Write(b)
}

// restore looks at a settings file and asks, or applies the one looked at once asked.
func (f *Feature) restore(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		notLetIn(w)
		return
	}
	if r.Method != http.MethodPost {
		web.Refuse(w, tr("web_settingsfile_post_a_file"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSettings+64<<10)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		if err := r.ParseMultipartForm(maxSettings); err != nil {
			http.Error(w, tr("web_settingsfile_too_big"), http.StatusBadRequest)
			return
		}
	} else if err := r.ParseForm(); err != nil {
		http.Error(w, tr("web_settingsfile_form_too_big"), http.StatusBadRequest)
		return
	}
	// The form carries the session it came from, as every save does, so another site's page cannot
	// restore settings here with a browser's cookie.
	if !sameToken(r.FormValue("token"), token) {
		http.Error(w, tr("web_settingsfile_not_ours"), http.StatusForbidden)
		return
	}
	f.used()

	if r.FormValue("apply") == "yes" {
		f.applyRestore(w, r, token)
		return
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		http.Redirect(w, r, back("settingsfile", "problem", tr("web_settingsfile_choose_first")), http.StatusSeeOther)
		return
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, maxSettings))
	if err != nil {
		http.Redirect(w, r, back("settingsfile", "problem", tr("web_settingsfile_not_whole")), http.StatusSeeOther)
		return
	}
	rs, err := config.Restored(config.Get(), b, layout.Model)
	if err != nil {
		http.Redirect(w, r, back("settingsfile", "problem", err.Error()), http.StatusSeeOther)
		return
	}
	if len(rs.Changed) == 0 {
		http.Redirect(w, r, back("settingsfile", "problem", tr("web_settingsfile_already")), http.StatusSeeOther)
		return
	}
	waiting.Lock()
	waiting.token, waiting.file, waiting.at = token, b, time.Now()
	waiting.Unlock()
	slog.Info("setup page: a settings file looked at", "changes", rs.Changed, "reenter", rs.Reenter, "from_model", rs.FromModel)
	restorePage(w, token, rs)
}

// restorePage asks before a restore.
func restorePage(w http.ResponseWriter, token string, rs config.Restoration) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	head(w)
	fmt.Fprintf(w, `<div class="wrap"><h1>%s</h1><p class="sub">%s</p>
	 <fieldset><legend>%s</legend><ul>`, html.EscapeString(deviceName()), tr("web_settingsfile_restore_title"), tr("web_settingsfile_would_change"))
	for _, part := range rs.Changed {
		fmt.Fprintf(w, `<li>%s</li>`, html.EscapeString(partName(part)))
	}
	fmt.Fprint(w, `</ul>`)
	if rs.FromModel != "" {
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_settingsfile_other_model_s", html.EscapeString(rs.FromModel)))
	}
	if len(rs.Servers) > 0 {
		fmt.Fprintf(w, `<p>%s</p><ul>`, tr("web_settingsfile_servers"))
		for _, sc := range rs.Servers {
			fmt.Fprintf(w, `<li>%s: %s → %s</li>`, html.EscapeString(sc.What), html.EscapeString(orNone(sc.Old)), html.EscapeString(orNone(sc.New)))
		}
		fmt.Fprint(w, `</ul>`)
	}
	if len(rs.Reenter) > 0 {
		fmt.Fprintf(w, `<p>%s</p><ul>`, tr("web_settingsfile_reenter"))
		for _, what := range rs.Reenter {
			fmt.Fprintf(w, `<li>%s</li>`, html.EscapeString(what))
		}
		fmt.Fprint(w, `</ul>`)
	}
	fmt.Fprintf(w, `
	 <p class="note">%s</p>
	 <form method="post" action="/setup/restore"%s><input type="hidden" name="token" value="%s">
	  <input type="hidden" name="apply" value="yes">
	  <div class="btns"><button type="submit">%s</button>
	  <a href="/setup?tab=system">%s</a></div></form></fieldset></div>`, tr("web_settingsfile_replaced"), busy(busyRestore),
		html.EscapeString(token), tr("web_settingsfile_restore_restart"), tr("web_cancel"))
	pageScript(w) // the busy line above (script.go)
}

// applyRestore applies the file this browser looked at, and restarts.
func (f *Feature) applyRestore(w http.ResponseWriter, r *http.Request, token string) {
	waiting.Lock()
	ok := sameToken(waiting.token, token) && time.Since(waiting.at) < restoreFor
	file := waiting.file
	waiting.Unlock()
	forgetWaiting()
	if !ok {
		http.Redirect(w, r, back("settingsfile", "problem", tr("web_settingsfile_not_looked_at")), http.StatusSeeOther)
		return
	}
	rs, err := config.Set().Restore(file, layout.Model)
	if err != nil {
		http.Redirect(w, r, back("settingsfile", "problem", trf("web_settingsfile_restore_failed_s", err.Error())), http.StatusSeeOther)
		return
	}
	slog.Warn("settings restored from a file on the setup page; restarting to use them", "changes", rs.Changed, "reenter", rs.Reenter)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	head(w)
	fmt.Fprintf(w, `<div class="wrap"><h1>%s</h1><p class="sub">%s</p>
	 <div class="banner ok">%s</div>
	 <p><a href="/setup?tab=system">%s</a></p></div>`, html.EscapeString(deviceName()), tr("web_settingsfile_restore_title"),
		tr("web_settingsfile_restored"), tr("web_back_to_setup"))

	restartAfterRestore()
}

// restartAfterRestore restarts the daemon once the page has answered: the daemon, not the device, as a
// rename does. A variable for the tests.
var restartAfterRestore = func() {
	safe.Go("restart after restoring settings", func() {
		time.Sleep(3 * time.Second)
		update.Restart("settings restored")
	})
}

// orNone is an address, or a word for none.
func orNone(s string) string {
	if s == "" {
		return tr("web_settingsfile_none")
	}
	return s
}

// partName is a part of the settings as people know it.
func partName(part string) string {
	if key, ok := partNames[part]; ok {
		return tr(key)
	}
	return strings.ReplaceAll(part, "_", " ")
}

// partNames are the keys of the parts' names, translated where they are shown.
var partNames = map[string]string{
	"alarms":          "web_settingsfile_part_alarms",
	"brain":           "web_settingsfile_part_brain",
	"calendar":        "web_settingsfile_part_calendar",
	"dashboard":       "web_settingsfile_part_dashboard",
	"deck":            "web_settingsfile_part_deck",
	"doorbell":        "web_settingsfile_part_doorbell",
	"home":            "web_settingsfile_part_home",
	"media":           "web_settingsfile_part_media",
	"microphone":      "web_settingsfile_part_microphone",
	"music_assistant": "web_settingsfile_part_music_assistant",
	"presence":        "web_settingsfile_part_presence",
	"ring":            "web_settingsfile_part_ring",
	"screen":          "web_settingsfile_part_screen",
	"sendspin":        "web_settingsfile_part_sendspin",
	"speaker":         "web_settingsfile_part_speaker",
	"talk_back":       "web_settingsfile_part_talk_back",
	"update":          "web_settingsfile_part_update",
	"video":           "web_settingsfile_part_video",
	"wake":            "web_settingsfile_part_wake",
}
