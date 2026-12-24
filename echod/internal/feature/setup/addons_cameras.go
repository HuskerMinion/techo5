package setup

import (
	"fmt"
	"html"
	"net/http"
	"slices"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The cameras an add-on with camera.view may show (camera1), ticked on its card one by one: every camera
// on the device's list is offered, and none is ticked at first.

// Variables for unit tests.
var (
	addonShowsCameras = func(id string) bool {
		g, ok := addons.Get().APIGrantOf(id)
		return ok && addons.Family() != "dot" && slices.Contains(g.Capabilities(), addonapi.CapCameraView)
	}
	deviceCameras   = func() []config.Camera { return home.Get().Cameras() }
	setAddonCameras = func(id string, entities []string) error { return home.Get().SetAddonCameras(id, entities) }
)

func init() { saves["addon-cameras"] = saveAddonCameras }

// addonCameraChoices is the cameras offered for add-on id: the device's list, and after it any ticked
// before that is not on the list now (Home Assistant is away, say), by its entity, so that saving the
// form neither drops it unseen nor keeps it unseen.
func addonCameraChoices(id string) []config.Camera {
	cams := slices.Clone(deviceCameras())
	for _, e := range config.Get().Home.AddonCameras[id] {
		if !slices.ContainsFunc(cams, func(c config.Camera) bool { return c.Entity == e }) {
			cams = append(cams, config.Camera{Entity: e, Name: e})
		}
	}
	return cams
}

func addonCameras(w http.ResponseWriter, token string, s addons.Status) {
	if !addonShowsCameras(s.ID) {
		return
	}
	cams := addonCameraChoices(s.ID)
	fmt.Fprintf(w, `<details><summary>%s</summary><div class="body">`, tr("web_addons_cameras_title"))
	if len(cams) == 0 {
		fmt.Fprintf(w, `<p class="note">%s</p></div></details>`, tr("web_addons_cameras_none"))
		return
	}
	ticked := config.Get().Home.AddonCameras[s.ID]
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "addon-cameras")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><p class="note">%s</p>`,
		html.EscapeString(s.ID), tr("web_addons_cameras_note"))
	for _, c := range cams {
		on := ""
		if slices.Contains(ticked, c.Entity) {
			on = " checked"
		}
		fmt.Fprintf(w, `<p style="margin:.2rem 0"><label><input type="checkbox" name="camera" value="%s"%s> %s</label></p>`,
			html.EscapeString(c.Entity), on, html.EscapeString(c.Name))
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form></div></details>`, tr("web_save"))
}

func saveAddonCameras(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	if !addonShowsCameras(id) {
		return tr("web_addons_cameras_not_here")
	}
	_ = r.PostFormValue("id") // the form is parsed, so PostForm is filled
	var on []string
	for _, c := range addonCameraChoices(id) { // only what was offered, in the list's order
		if slices.Contains(r.PostForm["camera"], c.Entity) {
			on = append(on, c.Entity)
		}
	}
	if err := setAddonCameras(id, on); err != nil {
		return err.Error()
	}
	return ""
}
