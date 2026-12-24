//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
)

// An add-on's camera view says whose it is on every Show beside the way out, whatever the camera is called
// and with the microphone's pill or the sound's control up; the top of the page is any camera's.
func TestAnAddonsCameraViewSaysWhoseItIs(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 30, 0, 0, time.Local)
	for _, panel := range showPanels() {
		var r *renderer
		frame := func(name, addon string, muted, sound bool) *image.RGBA {
			img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
			r = newRenderer(img)
			v := home.CameraView{Entity: "camera.door", Name: name, Until: at.Add(300 * 24 * time.Hour)}
			if addon != "" {
				v.Addon, v.AddonName = "look", addon
			}
			r.draw(scene{now: at, phase: "idle", showCamera: true, camera: v, muted: muted, cameraSound: sound})
			return img
		}
		long := "The camera over the side gate by the garage and the old apple tree at the far end of the garden, facing the road"
		for _, name := range []string{"Front door", long} {
			for _, muted := range []bool{false, true} {
				for _, sound := range []bool{false, true} {
					plain, one := frame(name, "", muted, sound), frame(name, "Lookout", muted, sound)
					foot := image.Rect(0, panel.high-r.s(110), panel.wide, panel.high)
					if changedIn(plain, one, foot) == 0 {
						t.Errorf("%s: %.10q muted %v sound %v: the add-on's name is not on its view", panel.name, name, muted, sound)
					}
					if changedIn(one, frame(name, "Other one", muted, sound), foot) == 0 {
						t.Errorf("%s: %.10q muted %v sound %v: another add-on's name draws the same", panel.name, name, muted, sound)
					}
					top := image.Rect(0, 0, panel.wide, r.s(110))
					if n := changedIn(plain, one, top); n != 0 {
						t.Errorf("%s: %.10q muted %v sound %v: the top is not as any camera's (%d pixels)", panel.name, name, muted, sound, n)
					}
				}
			}
		}
	}
}

// The night leaves the screen on while an add-on's camera is up, for as long as somebody watches it, and
// puts it out once the view is closed. A view somebody asked for lights a screen the night put out, and
// none is seen on one switched off by hand.
func TestTheNightLeavesAWatchedCameraLit(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "config.json"))
	hour := time.Now().Hour()
	if err := config.Set().Screen().Night(fmt.Sprintf("%d-%d", (hour+23)%24, (hour+2)%24)); err != nil {
		t.Fatal(err)
	}
	d := &Display{
		poke: make(chan struct{}, 1),
		view: voice.State{Phase: "idle"},
		light: &esphome.Light{
			Base:                esphome.Base{ObjectID: "screen", Name: "Screen", Icon: "mdi:monitor"},
			SupportedColorModes: []esphome.ColorMode{esphome.ColorModeBrightness},
		},
		on: true, ceiling: 60,
	}
	d.touchedAt = time.Now().Add(-time.Hour)
	d.viewAt = time.Now().Add(-time.Hour)
	idle := voice.State{Phase: "idle"}
	h := home.Get()
	if err := h.ShowAddonCamera("look", "Lookout", "camera.door", 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.HideAddonCamera("look", "stopped") })
	d.night(time.Now(), true, idle)
	d.mu.Lock()
	on := d.on
	d.mu.Unlock()
	if !on {
		t.Fatal("the night put the screen out under a camera being watched")
	}
	h.HideAddonCamera("look", "stopped")
	d.night(time.Now(), true, idle)
	k := addonCameraScreen{d}
	d.mu.Lock()
	on, dark := d.on, d.nightDark
	d.mu.Unlock()
	if on || !dark {
		t.Fatalf("on=%v dark=%v, want the night to put the screen out once the view is closed", on, dark)
	}
	if k.CameraSeen(false) || !k.CameraSeen(true) {
		t.Error("in the night's dark a view is seen only when somebody just asked for it")
	}
	d.addonLightNight()
	if !k.CameraSeen(false) {
		t.Error("lit for a view somebody asked for, the screen still counts as off")
	}
	d.apply(false, 50, true) // switched off by hand
	if k.CameraSeen(true) {
		t.Error("a view counts as seen on a screen switched off by hand")
	}
}
