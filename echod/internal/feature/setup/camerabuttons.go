package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
)

func init() { saves["camerabuttons"] = saveCameraButtons }

// cameraButtonsSection is the buttons on the cameras' views that run a Home Assistant action, a camera a
// line: its entity, a colon, and its buttons as home_camera_buttons takes them.
func cameraButtonsSection(w http.ResponseWriter, token string) {
	cams := home.Get().Cameras()
	if len(cams) == 0 && !camera.Available() {
		return
	}
	text := cameraButtonsText(cams, config.Get().Home.CameraButtons)
	var names []string
	for _, c := range cams {
		names = append(names, html.EscapeString(c.Name)+" <code>"+html.EscapeString(c.Entity)+"</code>")
	}
	sectionOpen(w, "camerabuttons", tr("web_camerabuttons_title"), cameraButtonsSummary(config.Get().Home.CameraButtons)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "camerabuttons")
	fmt.Fprintf(w, `<label for="cambuttons">%s</label>
	 <textarea id="cambuttons" name="buttons" rows="%d" maxlength="4000" placeholder="camera.front_door: Open gate=script.open_gate, Unlock=lock.unlock:lock.front_door">%s</textarea>
	 <input type="hidden" name="was_buttons" value="%s">
	 <p class="note">%s</p>`,
		tr("web_camerabuttons_buttons"), max(3, min(strings.Count(text, "\n")+2, 10)), html.EscapeString(text), html.EscapeString(text),
		trf("web_camerabuttons_note_d", home.CameraButtonsMax))
	if len(names) > 0 {
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_camerabuttons_cameras_s", strings.Join(names, ", ")))
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

// cameraButtonsSummary is the line on the shut card: how many buttons there are, on how many cameras.
func cameraButtonsSummary(all map[string][]config.CameraButton) []string {
	buttons, cams := 0, 0
	for _, b := range all {
		if len(b) > 0 {
			buttons += len(b)
			cams++
		}
	}
	if buttons == 0 {
		return []string{tr("web_camerabuttons_none")}
	}
	return []string{trf("web_camerabuttons_s_on_s",
		trf(plural(buttons, "web_camerabuttons_d_button", "web_camerabuttons_d_buttons"), buttons),
		trf(plural(cams, "web_camerabuttons_d_camera", "web_camerabuttons_d_cameras"), cams))}
}

// cameraButtonsText is every camera's buttons as the box shows them: the cameras in the list's order,
// then any the list does not have now, by entity.
func cameraButtonsText(cams []config.Camera, all map[string][]config.CameraButton) string {
	var order []string
	for _, c := range cams {
		if len(all[c.Entity]) > 0 && !slices.Contains(order, c.Entity) {
			order = append(order, c.Entity)
		}
	}
	var rest []string
	for entity, buttons := range all {
		if len(buttons) > 0 && !slices.Contains(order, entity) {
			rest = append(rest, entity)
		}
	}
	slices.Sort(rest)
	var lines []string
	for _, entity := range append(order, rest...) {
		lines = append(lines, entity+": "+home.FormatCameraButtons(all[entity]))
	}
	return strings.Join(lines, "\n")
}

func saveCameraButtons(r *http.Request) string {
	text := r.PostFormValue("buttons")
	if norm(text) == norm(r.PostFormValue("was_buttons")) {
		return "" // nothing changed
	}
	all, problem := parseCameraButtonsText(text)
	if problem != "" {
		return problem
	}
	if err := home.SetAllCameraButtons(all); err != nil {
		return trf("web_camerabuttons_save_failed_s", err.Error())
	}
	slog.Info("setup page: camera buttons set", "cameras", len(all))
	return ""
}

// parseCameraButtonsText reads the box: a camera a line, "entity: Label=domain.service, …". A camera's
// entity can have a colon of its own ("go2rtc:porch"), so it ends at the first space, and that word ends
// with the colon. A camera given twice is refused, and so is any bad button, by its line.
func parseCameraButtonsText(text string) (map[string][]config.CameraButton, string) {
	all := map[string][]config.CameraButton{}
	for _, l := range strings.Split(norm(text), "\n") {
		if l == "" {
			continue
		}
		word, rest := l, ""
		if i := strings.IndexFunc(l, unicode.IsSpace); i >= 0 {
			word, rest = l[:i], l[i:]
		}
		entity, ok := strings.CutSuffix(word, ":")
		if !ok || entity == "" {
			return nil, trf("web_camerabuttons_start_line_q", l)
		}
		if _, twice := all[entity]; twice {
			return nil, trf("web_camerabuttons_two_lines_s", entity)
		}
		buttons, err := home.ParseCameraButtons(rest)
		if err != nil {
			return nil, entity + ": " + err.Error()
		}
		all[entity] = buttons
	}
	return all, ""
}
