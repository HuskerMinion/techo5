//go:build !dot && !spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// An add-on's camera view says whose it is on every Show, whatever the camera is called: the camera's own
// name gives way, and neither reaches the clock at the other end.
func TestAnAddonsCameraViewSaysWhoseItIs(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 30, 0, 0, time.Local)
	for _, panel := range showPanels() {
		var r *renderer
		frame := func(name, addon string) *image.RGBA {
			img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
			r = newRenderer(img)
			v := home.CameraView{Entity: "camera.door", Name: name, Until: at.Add(300 * 24 * time.Hour)}
			if addon != "" {
				v.Addon, v.AddonName = "look", addon
			}
			r.draw(scene{now: at, phase: "idle", showCamera: true, camera: v})
			return img
		}
		for _, name := range []string{"Front door", "The camera over the side gate by the garage and the old apple tree at the far end of the garden, facing the road"} {
			plain, one := frame(name, ""), frame(name, "Lookout")
			top := image.Rect(0, 0, panel.wide, r.s(110))
			if changedIn(plain, one, top) == 0 {
				t.Errorf("%s: %.10q: the add-on's name is not on its view", panel.name, name)
			}
			if changedIn(one, frame(name, "Other one"), top) == 0 {
				t.Errorf("%s: %.10q: another add-on's name draws the same", panel.name, name)
			}
			clock := image.Rect(panel.wide-r.s(32)-r.width(r.small, clockHM(at)), 0, panel.wide, r.s(110))
			if n := changedIn(one, frame("Door", "Lookout"), clock); n != 0 {
				t.Errorf("%s: %.10q: the names reach the clock (%d pixels)", panel.name, name, n)
			}
		}
	}
}
