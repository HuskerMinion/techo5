package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/doorbell"
)

// doorbellSection picks which camera on the Reolink recorder is a doorbell (feature/doorbell), and
// says whether the device is hearing it.
func doorbellSection(w http.ResponseWriter, token string) {
	c := config.Get()
	r := c.Home.Reolink
	var st *doorbell.Status
	if r.Base != "" && c.Doorbell.Camera != "" {
		s := doorbell.Get().Status()
		st = &s
	}
	sectionOpen(w, "doorbell", tr("web_doorbell_title"), doorbellSummary(r, c.Doorbell.Camera, st)...)
	if r.Base == "" {
		fmt.Fprintf(w, `<p class="note" style="margin:0">%s</p>`, tr("web_doorbell_set_up_recorder_first"))
		sectionClose(w)
		return
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "doorbell")
	if st != nil {
		s := *st
		state := tr("web_doorbell_starting")
		switch {
		case s.Camera != c.Doorbell.Camera: // just saved: the doorbell has not caught up yet
		case s.Listening:
			state = tr("web_doorbell_listening_for_button")
		case s.Problem != "":
			state = trf("web_doorbell_not_hearing_s", html.EscapeString(s.Problem))
		}
		if !s.LastPress.IsZero() {
			state += " " + trf("web_doorbell_last_pressed_s", s.LastPress.Local().Format("Jan 2, 3:04 PM"))
		}
		fmt.Fprintf(w, `<p style="margin:0">%s</p>`, state)
	}
	fmt.Fprintf(w, `<label for="dbcam">%s</label><select id="dbcam" name="camera"><option value="">%s</option>`,
		tr("web_doorbell_camera"), tr("web_doorbell_none"))
	for _, cam := range r.Cameras {
		sel := ""
		if cam.Entity == c.Doorbell.Camera {
			sel = " selected"
		}
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(cam.Entity), sel, html.EscapeString(cam.Name))
	}
	note := tr("web_doorbell_note_screen")
	if !hasScreen {
		note = tr("web_doorbell_note_no_screen") // a Dot has no screen to show the camera on
	}
	fmt.Fprintf(w, `</select>
	 <label for="dbport">%s</label>
	 <input id="dbport" name="port" value="%d" inputmode="numeric" autocomplete="off">
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_doorbell_onvif_port"), c.Doorbell.ONVIFPort(), note, tr("web_save"))
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "doorbell-chime")
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_doorbell_play_chime"))
	sectionClose(w)
}

// doorbellSummary is the line on the shut card: Off with no doorbell camera chosen, or the camera and
// whether the device is hearing it (s, nil when there is none to ask about).
func doorbellSummary(r config.Reolink, camera string, s *doorbell.Status) []string {
	if r.Base == "" || camera == "" {
		return []string{tr("web_off")}
	}
	name := camera
	for _, cam := range r.Cameras {
		if cam.Entity == camera && cam.Name != "" {
			name = cam.Name
		}
	}
	out := []string{name}
	switch {
	case s == nil || s.Camera != camera:
	case s.Listening:
		out = append(out, tr("web_doorbell_listening"))
	case s.Problem != "":
		out = append(out, tr("web_doorbell_not_hearing_it"))
	}
	return out
}

// chimeDoorbell plays the chime, for hearing it from the page.
func chimeDoorbell() {
	doorbell.Get().Chime()
	slog.Info("setup page: doorbell chime played")
}

func saveDoorbell(r *http.Request) string {
	camera := strings.TrimSpace(r.PostFormValue("camera"))
	port := config.DefaultONVIFPort
	if p := strings.TrimSpace(r.PostFormValue("port")); p != "" && camera != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return tr("web_doorbell_port_range")
		}
		port = n
	}
	if camera != "" {
		listed := false
		for _, cam := range config.Get().Home.Reolink.Cameras {
			listed = listed || cam.Entity == camera
		}
		if !listed {
			return tr("web_doorbell_camera_not_on_recorder")
		}
	}
	if err := config.Set().Doorbell().Save(camera, port); err != nil {
		return trf("web_doorbell_save_failed_s", err.Error())
	}
	doorbell.Get().Poke()
	slog.Info("setup page: doorbell set", "camera", camera, "port", port)
	return ""
}
