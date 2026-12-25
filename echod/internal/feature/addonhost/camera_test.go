package addonhost

import (
	"bytes"
	"image"
	"image/jpeg"
	"math/rand"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeCameraBackend is a viewer with one view, as home keeps it.
type fakeCameraBackend struct {
	mu    sync.Mutex
	cams  []config.Camera
	v     home.CameraView
	why   string
	img   *image.RGBA
	stil  error
	shown []bool // asked, for each view put up
}

func (f *fakeCameraBackend) cameras(string) []config.Camera { return f.cams }
func (f *fakeCameraBackend) show(id, name, entity string, d time.Duration, askedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	asked := !askedAt.IsZero()
	if !asked && f.v.Addon != id {
		return home.ErrNobodyAsked
	}
	if d == 0 {
		d = time.Hour
	}
	f.shown = append(f.shown, asked)
	f.v = home.CameraView{Entity: entity, Addon: id, AddonName: name, View: f.v.View + 1, Until: time.Now().Add(d)}
	return nil
}
func (f *fakeCameraBackend) hide(_, why string) { f.end(why) }
func (f *fakeCameraBackend) end(why string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.v.Until, f.why = time.Time{}, why
}
func (f *fakeCameraBackend) still(string) (string, *image.RGBA, error) {
	return "camera.door", f.img, f.stil
}
func (f *fakeCameraBackend) view() (home.CameraView, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.v, time.Now().Before(f.v.Until)
}
func (f *fakeCameraBackend) ended(uint64) string { f.mu.Lock(); defer f.mu.Unlock(); return f.why }

type cameraRig struct {
	c    *deviceCamera
	b    *fakeCameraBackend
	mu   sync.Mutex
	told []addonapi.CameraState
}

// fakeCameraScreen is a screen that is on, put out by the night, or neither.
type fakeCameraScreen struct {
	on, nightDark bool
	lit           int
}

func (s *fakeCameraScreen) CameraSeen(asked bool) bool { return s.on || asked && s.nightDark }
func (s *fakeCameraScreen) CameraAsked()               { s.lit++ }

// A view somebody asked for lights a screen the night put out; nothing opens on one that is off, and no
// still is taken of a view nobody can see.
func TestDeviceCameraScreenOff(t *testing.T) {
	r := newCameraRig()
	r.b.img = image.NewRGBA(image.Rect(0, 0, 4, 4))
	s := &fakeCameraScreen{nightDark: true}
	r.c.scr = s
	door := home.CameraID("camera.door")
	if err := r.c.CameraOpen("look", door, 0, time.Now()); err != nil || s.lit != 1 {
		t.Fatalf("asked for at night: %v, lit %d times", err, s.lit)
	}
	if err := r.c.CameraOpen("look", door, 0, time.Time{}); addonapi.CodeOf(err) != addonapi.CodeBusy || s.lit != 1 {
		t.Errorf("switched in the dark: %v, lit %d times", err, s.lit)
	}
	if _, err := r.c.CameraStill("look"); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Errorf("a still in the dark: %v", err)
	}
	s.on = true
	if _, err := r.c.CameraStill("look"); err != nil {
		t.Errorf("a still with the screen on: %v", err)
	}
}

func newCameraRig() *cameraRig {
	r := &cameraRig{b: &fakeCameraBackend{cams: []config.Camera{{Entity: "camera.door", Name: "Front door"}, {Entity: "go2rtc:garden", Name: "Garden"}}}}
	r.c = &deviceCamera{b: r.b, name: func(id string) string { return "The " + id }, tell: func(_ string, st addonapi.CameraState) {
		r.mu.Lock()
		r.told = append(r.told, st)
		r.mu.Unlock()
	}}
	r.c.scr = &fakeCameraScreen{on: true}
	return r
}

// Before the display is there, nobody sees a view: none goes up and no still is taken.
func TestNoCameraViewWithoutADisplay(t *testing.T) {
	r := newCameraRig()
	r.c.scr = nil
	if err := r.c.CameraOpen("look", home.CameraID("camera.door"), 0, time.Now()); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Errorf("a view with no display: %v", err)
	}
	if _, err := r.c.CameraStill("look"); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Errorf("a still with no display: %v", err)
	}
}

func (r *cameraRig) said() []addonapi.CameraState {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.told
	r.told = nil
	return out
}

// An add-on gets names and ids, opens by id, and hears of each view once: as it goes up, as it changes
// camera, and why it ended, however often home says to look.
func TestDeviceCameraTellsWhatBecameOfTheView(t *testing.T) {
	r := newCameraRig()
	door, garden := home.CameraID("camera.door"), home.CameraID("go2rtc:garden")
	if got := r.c.CameraList("look"); !reflect.DeepEqual(got, []addonapi.CameraInfo{{ID: door, Name: "Front door"}, {ID: garden, Name: "Garden"}}) {
		t.Errorf("listed %+v", got)
	}
	if err := r.c.CameraOpen("look", "camera.door", 0, time.Now()); addonapi.CodeOf(err) != addonapi.CodeNotFound {
		t.Errorf("opened by its entity: %v", err)
	}
	if err := r.c.CameraOpen("look", door, 0, time.Time{}); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Errorf("with nobody asking: %v", err)
	}
	if err := r.c.CameraOpen("look", door, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	if v, _ := r.b.view(); v.AddonName != "The look" {
		t.Errorf("the name on the view is %q", v.AddonName)
	}
	r.c.check()
	r.c.check()
	if err := r.c.CameraOpen("look", garden, 0, time.Time{}); err != nil {
		t.Fatal(err)
	}
	r.b.end("dismissed")
	r.c.check()
	r.c.check()
	if got, want := r.said(), []addonapi.CameraState{{Open: true, Camera: door}, {Open: true, Camera: garden}, {Camera: garden, Why: addonapi.CameraWhyClosed}}; !reflect.DeepEqual(got, want) {
		t.Errorf("told %+v, want %+v", got, want)
	}
	_ = r.c.CameraOpen("look", door, 0, time.Now())
	r.c.CameraClose("look")
	if got := r.said(); len(got) != 2 || got[1].Why != addonapi.CameraWhyAddon {
		t.Errorf("closed by the add-on: %+v", got)
	}
}

// A view given a time says so when it is up, with nothing else happening on the device.
func TestDeviceCameraTimeUp(t *testing.T) {
	r := newCameraRig()
	if err := r.c.CameraOpen("look", home.CameraID("camera.door"), 30*time.Millisecond, time.Now()); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		r.mu.Lock()
		n := len(r.told)
		r.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("told %+v", r.said())
		}
	}
	if got := r.said(); got[1].Open || got[1].Why != addonapi.CameraWhyTime {
		t.Errorf("told %+v", got)
	}
}

// Nothing goes up and no still is taken while the device needs its screen, and a still always fits.
func TestDeviceCameraStill(t *testing.T) {
	r := newCameraRig()
	r.b.img = image.NewRGBA(image.Rect(0, 0, 1280, 800))
	rand.New(rand.NewSource(1)).Read(r.b.img.Pix) // noise: the largest a JPEG gets
	s, err := r.c.CameraStill("look")
	if err != nil || len(s.JPEG) == 0 || len(s.JPEG) > addonapi.MaxImage || s.Width != 1280 || s.Height != 800 || s.Camera != home.CameraID("camera.door") {
		t.Fatalf("a still of %d bytes, %dx%d: %v", len(s.JPEG), s.Width, s.Height, err)
	}
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(s.JPEG)); err != nil || cfg.Width != 1280 {
		t.Errorf("it reads as %+v: %v", cfg, err)
	}
	r.b.stil = home.ErrNoPicture
	if _, err := r.c.CameraStill("look"); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Errorf("no picture: %v", err)
	}
	r.c.scr = &fakeCameraScreen{}
	if _, err := r.c.CameraStill("look"); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Errorf("a still during a call: %v", err)
	}
	if err := r.c.CameraOpen("look", home.CameraID("camera.door"), 0, time.Now()); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Errorf("opened during a call: %v", err)
	}
}
