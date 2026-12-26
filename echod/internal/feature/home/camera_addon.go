package home

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"log/slog"
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
)

// An add-on's camera view (camera1, feature/addonhost): the device's own viewer, put up for an add-on
// with a camera its owner ticked for it. It is a view like any other but for four things: it says whose
// it is and how to close it, it has no time limit unless the add-on gives one, it never takes the place
// of a view that is not the add-on's own, and anything else that shows a camera or a picture takes its.

// Why an add-on's view was refused, or a still of it.
var (
	ErrCameraTaken   = errors.New("another camera view is on the screen")
	ErrNobodyAsked   = errors.New("nobody asked for a camera view")
	ErrNoCameraView  = errors.New("no camera view of the add-on's is up")
	ErrNoPicture     = errors.New("there is no picture from the camera now")
	ErrCameraHeldOff = errors.New("this device's camera is off")
	errNoSuchCamera  = errors.New("no such camera")
)

// addonView is who a view is being put up for: the add-on's id and name, and whether a person just asked
// something of it.
type addonView struct {
	id, name string
	askedAt  time.Time
}

// cameraHeldOff is what keeps the device's own camera off now, "" for nothing; a variable for tests.
var cameraHeldOff = camera.HeldOff

// CameraID is a camera's id as add-ons are given it: the same for as long as the camera is on the list
// under its entity, and saying nothing of it. An entity can be a Home Assistant id or a stream's name.
func CameraID(entity string) string {
	sum := sha256.Sum256([]byte("camera1:" + entity))
	return "cam-" + hex.EncodeToString(sum[:8])
}

// AddonCameras are the cameras on the device's list that the owner ticked for add-on id, in the list's
// order.
func (f *Feature) AddonCameras(id string) []config.Camera {
	ticked := config.Get().Home.AddonCameras[id]
	if len(ticked) == 0 {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(f.Cameras()), func(c config.Camera) bool { return !slices.Contains(ticked, c.Entity) })
}

// SetAddonCameras saves the cameras add-on id may show, writing only a change, and takes its view down
// when that camera is no longer among them.
func (f *Feature) SetAddonCameras(id string, entities []string) error {
	if !slices.Equal(config.Get().Home.AddonCameras[id], entities) {
		if err := config.Set().Home().AddonCameras(id, entities); err != nil {
			return err
		}
	}
	if v, up := f.Camera(); up && v.Addon == id && !slices.Contains(entities, v.Entity) {
		f.HideAddonCamera(id, "stopped")
	}
	return nil
}

// ShowAddonCamera puts entity up for add-on id, for d, or until closed when d is 0. askedAt is when
// a person just asked something of the add-on, or zero: without it, or with somebody or something else
// having closed the add-on's view since, the view may only take the place of the add-on's own. The caller has checked that the camera is the add-on's to show (AddonCameras). It starts
// without sound: nobody in the room chose to hear it, and an add-on is not told whether they do.
func (f *Feature) ShowAddonCamera(id, name, entity string, d time.Duration, askedAt time.Time) error {
	if entity == LocalCamera && cameraHeldOff() != "" {
		return ErrCameraHeldOff
	}
	if d <= 0 {
		d = untilClosed
	}
	return f.putCamera(entity, d, audioOff, nil, &addonView{id: id, name: name, askedAt: askedAt})
}

// untilClosed is how long a view with no time limit is up: a year, which a tap ends long before.
const untilClosed = 365 * 24 * time.Hour

// addonMayShow is whether own's view may go up now, with up whether a view is up at all. The caller
// holds f.mu, across this and the view going up: a view somebody closes meanwhile is not brought back.
func (f *Feature) addonMayShow(own *addonView, up bool) error {
	mine := up && f.cam.Addon == own.id
	switch {
	case up && !mine:
		return ErrCameraTaken
	case !mine && (own.askedAt.IsZero() || !own.askedAt.After(f.addonClosed[own.id])):
		return ErrNobodyAsked
	}
	return nil
}

// endAddonView notes why the add-on's view up now is going, if one is, for AddonViewEnded. The caller
// holds f.mu.
func (f *Feature) endAddonView(why string) {
	if f.cam.Addon != "" && f.cam.Entity != "" && time.Now().Before(f.cam.Until) {
		f.addonEnded, f.addonEndedWhy = f.cam.View, why
		if why != "addon" {
			if f.addonClosed == nil {
				f.addonClosed = map[string]time.Time{}
			}
			f.addonClosed[f.cam.Addon] = time.Now()
		}
	}
}

// AddonViewEnded is why the add-on's view numbered view went: "dismissed" by a tap or the camera page
// closing, "replaced" by another view, what HideAddonCamera gave, or "" when its time ran out.
func (f *Feature) AddonViewEnded(view uint64) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addonEnded != view {
		return ""
	}
	return f.addonEndedWhy
}

// HideAddonCamera takes the view down if it is add-on id's, with why, and says whether it did.
func (f *Feature) HideAddonCamera(id, why string) bool {
	f.mu.Lock()
	ours := id != "" && f.cam.Addon == id && f.cam.Entity != "" && time.Now().Before(f.cam.Until)
	if ours {
		f.endAddonView(why)
		f.stopCameraFetch()
		f.cam.Until = time.Time{}
	}
	f.mu.Unlock()
	if ours {
		slog.Info("camera down", "addon", id, "why", why)
		f.Changed.Emit(struct{}{})
	}
	return ours
}

// AddonStill is a copy of the picture add-on id's view shows now, and the camera it is of. It is what is
// on the screen and nothing more: no picture is fetched for it, there is none while the camera has no
// picture, and none of the device's own camera while the mute or the lens cover keeps it off.
func (f *Feature) AddonStill(id string) (string, *image.RGBA, error) {
	v, up := f.Camera()
	switch {
	case !up || id == "" || v.Addon != id:
		return "", nil, ErrNoCameraView
	case v.Entity == LocalCamera && cameraHeldOff() != "":
		return "", nil, ErrCameraHeldOff
	case v.Frame == nil || v.Error != "":
		return "", nil, ErrNoPicture
	}
	var still *image.RGBA
	ReadFrame(func() {
		still = &image.RGBA{Pix: slices.Clone(v.Frame.Pix), Stride: v.Frame.Stride, Rect: v.Frame.Rect}
	})
	return v.Entity, still, nil
}
