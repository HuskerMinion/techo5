package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/camstream"
)

func init() { saves["camstream"] = saveCamStream }

// camStreamSection is the login for the camera over RTSP (feature/camstream), on a device with a camera.
// The password is never shown: it is written, or left alone.
func camStreamSection(w http.ResponseWriter, token string) {
	if !camstream.Offered() {
		return
	}
	c := config.Get().CamStream
	user, _ := c.Login()
	state := tr("web_camstream_is_off")
	switch {
	case c.On && c.Pass != "":
		state = tr("web_camstream_is_on")
	case c.On:
		state = tr("web_camstream_is_waiting")
	}
	sectionOpen(w, "camstream", tr("web_camstream_title"), camStreamSummary(c)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "camstream")
	fmt.Fprintf(w, `<p style="margin:0">%s</p>
	 <label for="csuser">%s</label>
	 <input id="csuser" name="user" value="%s" placeholder="%s" autocomplete="off">
	 %s
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		state, tr("web_camstream_user"), html.EscapeString(user), config.DefaultCamStreamUser,
		secretField("cspass", trf("web_camstream_password_d", camstream.MinPass), "pass", c.Pass != "", ""),
		trf("web_camstream_note_s_s", camstream.Port, camstream.Path), tr("web_save"))
	sectionClose(w)
}

// camStreamSummary is the line on the shut card: on, off, or on and waiting for a password. The
// password is never said.
func camStreamSummary(c config.CamStream) []string {
	switch {
	case c.On && c.Pass != "":
		return []string{tr("web_on")}
	case c.On:
		return []string{tr("web_on"), tr("web_camstream_waiting")}
	}
	return []string{tr("web_off")}
}

func saveCamStream(r *http.Request) string {
	user := strings.TrimSpace(r.PostFormValue("user"))
	pass := r.PostFormValue("pass")
	if err := camstream.SetLogin(user, pass); err != nil {
		return err.Error()
	}
	slog.Info("setup page: camera streaming login set")
	return ""
}
