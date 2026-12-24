package home

import (
	"context"
	"errors"
	"image"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// addonFeature is a device with three cameras on its list, whose views fetch no pictures.
func addonFeature(t *testing.T) *Feature {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Home().Cameras([]config.Camera{{Entity: "camera.door", Name: "Front door"}, {Entity: "camera.garden", Name: "Garden"}}); err != nil {
		t.Fatal(err)
	}
	wasHeld := cameraHeldOff
	t.Cleanup(func() { cameraHeldOff = wasHeld })
	cameraHeldOff = func() string { return "" }
	f := newFeature(t)
	return f
}

func upFor(t *testing.T, f *Feature) CameraView {
	t.Helper()
	v, up := f.Camera()
	if !up {
		t.Fatal("no view is up")
	}
	return v
}

// An add-on may have the cameras ticked for it, of those on the list, and no others; the id it is given
// for one is always the same and says nothing of it.
func TestAddonCamerasAreTheTickedOnes(t *testing.T) {
	f := addonFeature(t)
	if got := f.AddonCameras("look"); len(got) != 0 {
		t.Errorf("before any is ticked: %+v", got)
	}
	if err := f.SetAddonCameras("look", []string{"camera.garden", "camera.gone"}); err != nil {
		t.Fatal(err)
	}
	if got := f.AddonCameras("look"); len(got) != 1 || got[0].Entity != "camera.garden" {
		t.Errorf("ticked: %+v", got)
	}
	if got := f.AddonCameras("other"); len(got) != 0 {
		t.Errorf("another add-on's: %+v", got)
	}
	if a, b := CameraID("camera.garden"), CameraID("camera.door"); a != CameraID("camera.garden") || a == b || len(a) != 20 {
		t.Errorf("ids %q and %q", a, b)
	}
}

// An add-on's view goes up when somebody asked, stays with no limit, and is not cut short by its own
// switch; it never takes a view that is not its own, and nobody asking brings no view back.
func TestAnAddonsViewComesLast(t *testing.T) {
	f := addonFeature(t)
	if err := f.ShowAddonCamera("look", "Lookout", "camera.door", 0, time.Time{}); !errors.Is(err, ErrNobodyAsked) {
		t.Fatalf("with nobody asking: %v", err)
	}
	if err := f.ShowAddonCamera("look", "Lookout", "camera.door", 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	v := upFor(t, f)
	if v.Addon != "look" || v.AddonName != "Lookout" || v.Name != "Front door" || time.Until(v.Until) < 300*24*time.Hour {
		t.Errorf("the view: %+v", v)
	}
	if err := f.ShowAddonCamera("other", "Other", "camera.door", 0, time.Now()); !errors.Is(err, ErrCameraTaken) {
		t.Errorf("another add-on's over it: %v", err)
	}
	if err := f.ShowAddonCamera("look", "Lookout", "camera.garden", time.Minute, time.Time{}); err != nil {
		t.Errorf("switching its own: %v", err)
	}
	if v = upFor(t, f); v.Entity != "camera.garden" || time.Until(v.Until) > time.Minute {
		t.Errorf("switched to %s until %v", v.Entity, v.Until)
	}
	beforeTap := time.Now()
	// A tap closes it, and it does not come back by itself.
	if !f.HideView(v.View) || f.AddonViewEnded(v.View) != "dismissed" {
		t.Errorf("closed by a tap: %q", f.AddonViewEnded(v.View))
	}
	if err := f.ShowAddonCamera("look", "Lookout", "camera.garden", 0, time.Time{}); !errors.Is(err, ErrNobodyAsked) {
		t.Errorf("back by itself: %v", err)
	}
	// Nor on what somebody asked before the tap: only on something asked since.
	if err := f.ShowAddonCamera("look", "Lookout", "camera.garden", 0, beforeTap); !errors.Is(err, ErrNobodyAsked) {
		t.Errorf("back on an ask from before it was closed: %v", err)
	}
	if err := f.ShowAddonCamera("look", "Lookout", "camera.garden", 0, time.Now()); err != nil {
		t.Errorf("asked for again after it was closed: %v", err)
	}
	// One the add-on closed itself may go up again on the ask it still has.
	asked := time.Now()
	f.HideAddonCamera("look", "addon")
	if err := f.ShowAddonCamera("look", "Lookout", "camera.door", 0, asked); err != nil {
		t.Errorf("after closing its own: %v", err)
	}
	// A camera somebody opened is theirs.
	f.ShowCamera("camera.door", time.Minute)
	if err := f.ShowAddonCamera("look", "Lookout", "camera.door", 0, time.Now()); !errors.Is(err, ErrCameraTaken) {
		t.Errorf("over somebody's own camera: %v", err)
	}
	if f.HideAddonCamera("look", "addon") {
		t.Error("an add-on closed somebody's own camera")
	}
}

// Whatever else shows a camera or a picture takes an add-on's view, the same camera's too, which then has
// the time it was asked for and nothing of the add-on's on it; a doorbell's still picture does not wait
// behind a view with no time limit.
func TestEverythingElseTakesAnAddonsView(t *testing.T) {
	for name, take := range map[string]func(f *Feature){
		"the same camera": func(f *Feature) { f.ShowCamera("camera.door", time.Minute) },
		"another camera":  func(f *Feature) { f.ShowCamera("camera.garden", time.Minute) },
		"a notification": func(f *Feature) {
			_ = f.ShowPicture("camera.door", Caption{ID: "1", Title: "Doorbell"}, time.Minute, "off")
		},
		"a still":  func(f *Feature) { _ = f.ShowPicture("/local/door.png", Caption{ID: "1"}, time.Minute, "off") },
		"the grid": func(f *Feature) { _ = f.ShowGrid(nil, time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			f := addonFeature(t)
			if err := f.ShowAddonCamera("look", "Lookout", "camera.door", 0, time.Now()); err != nil {
				t.Fatal(err)
			}
			was := upFor(t, f)
			take(f)
			v := upFor(t, f)
			if v.Addon != "" || v.AddonName != "" || v.View == was.View || time.Until(v.Until) > time.Minute {
				t.Errorf("up now: %+v", v)
			}
			if why := f.AddonViewEnded(was.View); why != "replaced" {
				t.Errorf("the add-on's view ended: %q", why)
			}
		})
	}
}

// Taking a camera's tick away takes the view of it down, and only that one's.
func TestUntickingClosesTheView(t *testing.T) {
	f := addonFeature(t)
	if err := f.SetAddonCameras("look", []string{"camera.door", "camera.garden"}); err != nil {
		t.Fatal(err)
	}
	if err := f.ShowAddonCamera("look", "Lookout", "camera.door", 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	v := upFor(t, f)
	if err := f.SetAddonCameras("look", []string{"camera.door"}); err != nil {
		t.Fatal(err)
	}
	upFor(t, f)
	if err := f.SetAddonCameras("look", nil); err != nil {
		t.Fatal(err)
	}
	if _, up := f.Camera(); up || f.AddonViewEnded(v.View) != "stopped" {
		t.Errorf("still up %v, ended %q", up, f.AddonViewEnded(v.View))
	}
	if got := config.Get().Home.AddonCameras; got != nil {
		t.Errorf("kept %v", got)
	}
}

// A still is a copy of the picture on the screen: none with no picture, with one that is no longer live,
// from another's view, or of the device's own camera while it is muted or covered.
func TestAnAddonsStillIsWhatIsOnTheScreen(t *testing.T) {
	f := addonFeature(t)
	pic := image.NewRGBA(image.Rect(0, 0, 4, 4))
	pic.Pix[0] = 7
	f.mu.Lock()
	f.cam = CameraView{Entity: LocalCamera, Addon: "look", Until: time.Now().Add(time.Hour), View: 1, gen: 1}
	f.mu.Unlock()
	if _, _, err := f.AddonStill("look"); !errors.Is(err, ErrNoPicture) {
		t.Errorf("with no picture: %v", err)
	}
	f.showFrame(LocalCamera, 1, pic, nil)
	entity, still, err := f.AddonStill("look")
	if err != nil || entity != LocalCamera || !slices.Equal(still.Pix, pic.Pix) || &still.Pix[0] == &pic.Pix[0] {
		t.Errorf("a still of %q: %v", entity, err)
	}
	if _, _, err := f.AddonStill("other"); !errors.Is(err, ErrNoCameraView) {
		t.Errorf("another add-on's: %v", err)
	}
	cameraHeldOff = func() string { return "muted" }
	if _, _, err := f.AddonStill("look"); !errors.Is(err, ErrCameraHeldOff) {
		t.Errorf("muted: %v", err)
	}
	f.HideCamera()
	if err := f.ShowAddonCamera("look", "Lookout", LocalCamera, 0, time.Now()); !errors.Is(err, ErrCameraHeldOff) {
		t.Errorf("opened while muted: %v", err)
	}
	cameraHeldOff = func() string { return "" }
	f.mu.Lock()
	f.cam = CameraView{Entity: "camera.door", Addon: "look", Until: time.Now().Add(time.Hour), Frame: pic, Error: "timeout", View: 2, gen: 2}
	f.mu.Unlock()
	if _, _, err := f.AddonStill("look"); !errors.Is(err, ErrNoPicture) {
		t.Errorf("a picture no longer live: %v", err)
	}
}

// The device's own camera shown again as somebody's own view stops writing for the add-on's, which had
// the same entity.
func TestTheOwnCamerasFramesAreOneViews(t *testing.T) {
	f := addonFeature(t)
	f.mu.Lock()
	f.cam = CameraView{Entity: LocalCamera, Until: time.Now().Add(time.Hour), gen: 2}
	f.mu.Unlock()
	if f.viewUp(context.Background(), LocalCamera, 1) || !f.viewUp(context.Background(), LocalCamera, 2) {
		t.Error("frames for an earlier view of the own camera are not told from this one's")
	}
}
