//go:build spot

package display

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// An add-on's camera view on the round face says whose it is and how to close it, under the camera's
// name, also with the sound's bar at the foot; and a long name stays within the circle.
func TestAnAddonsCameraViewSaysWhoseItIs(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 30, 0, 0, time.Local)
	face := func(addon string, sound bool) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		v := home.CameraView{Entity: "camera.door", Name: "Front door", Frame: testPicture()}
		if addon != "" {
			v.Addon, v.AddonName = "look", addon
		}
		newRoundRenderer(img).draw(roundScene{now: at, phase: "idle", showCamera: true, cameraSound: sound, camera: v})
		return img
	}
	band := image.Rect(0, 84, side, 118)
	differs := func(a, b *image.RGBA) bool {
		for y := band.Min.Y; y < band.Max.Y; y++ {
			for x := band.Min.X; x < band.Max.X; x++ {
				if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
					return true
				}
			}
		}
		return false
	}
	for _, sound := range []bool{false, true} {
		if !differs(face("", sound), face("Lookout", sound)) {
			t.Errorf("sound %v: the view does not say whose it is", sound)
		}
	}
	long := face("The longest name an add-on in the catalog could ever have been given by its author", false)
	plain := face("", false)
	for y := band.Min.Y; y < band.Max.Y; y++ {
		for _, x := range []int{center - 185, center + 185} {
			if long.RGBAAt(x, y) != plain.RGBAAt(x, y) {
				t.Fatalf("a long name reaches %d,%d: %v", x, y, color.RGBA(long.RGBAAt(x, y)))
			}
		}
	}
}
