package setup

import (
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
)

// Every camera on the device's list is offered on the add-on's card, none ticked at first; what is ticked
// is saved for that add-on alone, a camera that was not offered never is, and one ticked before that is
// off the list for now is shown rather than dropped.
func TestAddonCamerasAreTickedOneByOne(t *testing.T) {
	wasShows, wasCams, wasSet := addonShowsCameras, deviceCameras, setAddonCameras
	t.Cleanup(func() { addonShowsCameras, deviceCameras, setAddonCameras = wasShows, wasCams, wasSet })
	addonShowsCameras = func(id string) bool { return id == "techo5-look" }
	deviceCameras = func() []config.Camera {
		return []config.Camera{{Entity: "local", Name: "This device"}, {Entity: "reolink:0", Name: "Yard <1>"}, {Entity: "camera.door", Name: "Front door"}}
	}
	setAddonCameras = func(id string, entities []string) error { return config.Set().Home().AddonCameras(id, entities) }
	f, c := in(t)
	card := func(id string) string {
		w := httptest.NewRecorder()
		addonCameras(w, "tok", addons.Status{ID: id})
		return w.Body.String()
	}

	if got := card("techo5-other"); got != "" {
		t.Errorf("drawn for an add-on without camera.view: %s", got)
	}
	got := card("techo5-look")
	if strings.Count(got, `type="checkbox"`) != 3 || strings.Contains(got, "checked") || !strings.Contains(got, "Yard &lt;1&gt;") {
		t.Errorf("at first: %s", got)
	}
	to := post(t, f, c, url.Values{"what": {"addon-cameras"}, "id": {"techo5-look"}, "camera": {"camera.door", "reolink:0", "camera.not_offered"}})
	if p := to.Query().Get("problem"); p != "" {
		t.Fatalf("saving: %s", p)
	}
	if got := config.Get().Home.AddonCameras; len(got) != 1 || !slices.Equal(got["techo5-look"], []string{"reolink:0", "camera.door"}) {
		t.Errorf("saved %v", got)
	}
	deviceCameras = func() []config.Camera { return []config.Camera{{Entity: "local", Name: "This device"}} }
	if got = card("techo5-look"); strings.Count(got, "checked") != 2 || !strings.Contains(got, "camera.door") {
		t.Errorf("with the ticked ones off the list: %s", got)
	}
	if to = post(t, f, c, url.Values{"what": {"addon-cameras"}, "id": {"techo5-other"}, "camera": {"local"}}); to.Query().Get("problem") == "" {
		t.Error("saved for an add-on without camera.view")
	}
	post(t, f, c, url.Values{"what": {"addon-cameras"}, "id": {"techo5-look"}})
	if got := config.Get().Home.AddonCameras; got != nil {
		t.Errorf("after unticking all: %v", got)
	}
}
