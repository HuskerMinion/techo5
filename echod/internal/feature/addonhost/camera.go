package addonhost

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"log/slog"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The device's camera viewer for add-ons (camera1): bridges serve.Camera to feature/home, on the Shows
// and the Spot. The owner ticks each camera for each add-on on the setup page (Config.Home.AddonCameras);
// an add-on is given a camera's name and an id of ours for it (home.CameraID), never its entity, address
// or login. Whose view may go up in place of whose is home's, decided as it goes up.

// cameraBackend is the slice of home that deviceCamera uses, small enough for a test to stand in for it.
type cameraBackend interface {
	cameras(id string) []config.Camera
	show(id, name, entity string, d time.Duration, askedAt time.Time) error
	hide(id, why string)
	still(id string) (string, *image.RGBA, error)
	view() (home.CameraView, bool)
	ended(view uint64) string
}

type realCameraBackend struct{}

func (realCameraBackend) cameras(id string) []config.Camera { return home.Get().AddonCameras(id) }
func (realCameraBackend) show(id, name, entity string, d time.Duration, askedAt time.Time) error {
	return home.Get().ShowAddonCamera(id, name, entity, d, askedAt)
}
func (realCameraBackend) hide(id, why string) { home.Get().HideAddonCamera(id, why) }
func (realCameraBackend) still(id string) (string, *image.RGBA, error) {
	return home.Get().AddonStill(id)
}
func (realCameraBackend) view() (home.CameraView, bool) { return home.Get().Camera() }
func (realCameraBackend) ended(view uint64) string      { return home.Get().AddonViewEnded(view) }

type deviceCamera struct {
	b    cameraBackend
	name func(id string) string
	tell func(id string, st addonapi.CameraState)

	mu    sync.Mutex
	scr   CameraScreen // the display's side (SetCameraScreen); nil until it is there
	last  home.CameraView
	until time.Time
	timer *time.Timer
}

// CameraList is the cameras the owner ticked for the add-on, by name.
func (c *deviceCamera) CameraList(id string) []addonapi.CameraInfo {
	var out []addonapi.CameraInfo
	for _, cam := range c.b.cameras(id) {
		out = append(out, addonapi.CameraInfo{ID: home.CameraID(cam.Entity), Name: addonapi.StripHidden(cam.Name)})
	}
	return out
}

// CameraScreen is the display's side of an add-on's camera view.
type CameraScreen interface {
	// CameraSeen is whether an add-on's view would be seen now: the screen is on and nothing of the
	// device's own has it (a call, a ring, a keypad). With asked, for a view somebody just asked for, a
	// screen the night put out counts as on, since CameraAsked lights it.
	CameraSeen(asked bool) bool
	// CameraAsked is a view somebody asked for having gone up: it lights the screen at night, as an add-on's
	// page somebody asked for does.
	CameraAsked()
}

func (c *deviceCamera) screen() CameraScreen {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.scr
}

func (c *deviceCamera) seen(asked bool) bool {
	scr := c.screen()
	return scr != nil && scr.CameraSeen(asked) // no display yet: nobody sees anything
}

var errCameraScreenBusy = addonapi.Errorf(addonapi.CodeBusy, "this device's screen is off, or it needs it now")

// CameraOpen shows one of the add-on's cameras.
func (c *deviceCamera) CameraOpen(id, camera string, d time.Duration, askedAt time.Time) error {
	entity := ""
	for _, cam := range c.b.cameras(id) {
		if home.CameraID(cam.Entity) == camera {
			entity = cam.Entity
		}
	}
	if entity == "" {
		return addonapi.Errorf(addonapi.CodeNotFound, "no camera with that id is ticked for this add-on")
	}
	asked := !askedAt.IsZero()
	if !c.seen(asked) {
		return errCameraScreenBusy
	}
	if err := c.b.show(id, c.name(id), entity, d, askedAt); err != nil {
		return cameraRefusal(err)
	}
	if scr := c.screen(); asked && scr != nil {
		scr.CameraAsked()
	}
	c.check()
	return nil
}

// CameraClose takes the add-on's view down.
func (c *deviceCamera) CameraClose(id string) {
	c.b.hide(id, addonapi.CameraWhyAddon)
	c.check()
}

// CameraStill is the picture on the screen as a JPEG, no larger than any other picture on the API. It is
// refused while the screen is off or something of the device's covers the view: nobody could see what is
// being taken.
func (c *deviceCamera) CameraStill(id string) (addonapi.CameraStill, error) {
	if !c.seen(false) {
		return addonapi.CameraStill{}, errCameraScreenBusy
	}
	entity, img, err := c.b.still(id)
	if err != nil {
		return addonapi.CameraStill{}, cameraRefusal(err)
	}
	jpg, err := cameraJPEG(img)
	if err != nil {
		slog.Warn("addonhost: a camera still would not encode", "addon", id, "err", err)
		return addonapi.CameraStill{}, addonapi.Errorf(addonapi.CodeInternal, "the picture could not be made")
	}
	return addonapi.CameraStill{Camera: home.CameraID(entity), Width: img.Rect.Dx(), Height: img.Rect.Dy(), JPEG: jpg}, nil
}

// cameraJPEG is img as a JPEG of at most addonapi.MaxImage bytes, coarser until it fits.
func cameraJPEG(img image.Image) ([]byte, error) {
	for _, q := range []int{85, 70, 50, 30, 10} {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, err
		}
		if b.Len() <= addonapi.MaxImage {
			return b.Bytes(), nil
		}
	}
	return nil, errors.New("the picture is too large at any quality")
}

// cameraRefusal is home's refusal in the API's words.
func cameraRefusal(err error) error {
	switch {
	case errors.Is(err, home.ErrNobodyAsked):
		return addonapi.Errorf(addonapi.CodeBusy,
			"camera.open is only in answer to a person, unless the add-on's own view is up: within %v of one of the add-on's commands, switches or texts, or a tap on its tile, its card or its page",
			addonapi.ScreenOpenWindow)
	case errors.Is(err, home.ErrCameraTaken):
		return addonapi.Errorf(addonapi.CodeBusy, "%v", err)
	case errors.Is(err, home.ErrCameraHeldOff), errors.Is(err, home.ErrNoCameraView), errors.Is(err, home.ErrNoPicture):
		return addonapi.Errorf(addonapi.CodeUnavailable, "%v", err)
	}
	return addonapi.Errorf(addonapi.CodeInternal, "the camera could not be shown")
}

// check looks at the view up now and tells the add-ons concerned what changed since the last look: one's
// view went up, changed camera, or ended. home says when to look (Changed), many times a second while a
// camera plays; the time of a view that has one running out changes nothing there, so a timer looks then.
// mu is held across the look and the telling, so that two looks cannot tell an add-on out of order.
func (c *deviceCamera) check() {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, up := c.b.view()
	if !up || v.Addon == "" {
		v = home.CameraView{}
	}
	last := c.last
	c.last = home.CameraView{Entity: v.Entity, Addon: v.Addon, View: v.View}
	if last.Addon != "" && last.View != v.View && last.Addon != v.Addon {
		c.tell(last.Addon, addonapi.CameraState{Camera: home.CameraID(last.Entity), Why: cameraWhy(c.b.ended(last.View))})
	}
	if v.Addon != "" && last.View != v.View {
		c.tell(v.Addon, addonapi.CameraState{Open: true, Camera: home.CameraID(v.Entity)})
	}
	if v.Until.Equal(c.until) {
		return
	}
	c.until = v.Until
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if v.Addon != "" {
		c.timer = time.AfterFunc(time.Until(v.Until)+10*time.Millisecond, c.check)
	}
}

// cameraWhy is home's word for why a view ended as camera.state says it.
func cameraWhy(ended string) string {
	switch ended {
	case "":
		return addonapi.CameraWhyTime
	case "dismissed":
		return addonapi.CameraWhyClosed
	}
	return ended // "replaced", "addon", "stopped"
}

// startCamera connects the server to the device's camera viewer. Called only on devices with a screen.
func (h *Host) startCamera() {
	h.camera = h.startCameraWith(realCameraBackend{})
	home.Get().Changed.Listen(func(struct{}) { h.camera.check() })
}

func (h *Host) startCameraWith(b cameraBackend) *deviceCamera {
	c := &deviceCamera{b: b, tell: h.srv.CameraChanged, name: func(id string) string {
		if h.names != nil {
			if n := h.names()[id]; n != "" {
				return n
			}
		}
		return id
	}}
	h.srv.SetCamera(c)
	return c
}

// SetCameraScreen gives the host the display's side of an add-on's camera view.
func (h *Host) SetCameraScreen(scr CameraScreen) {
	if h.camera == nil {
		return
	}
	h.camera.mu.Lock()
	h.camera.scr = scr
	h.camera.mu.Unlock()
}

// cameraForget takes away the cameras ticked for an add-on that is gone or no longer asks for them: a
// later version or install starts with none.
func (h *Host) cameraForget(id string) {
	if len(config.Get().Home.AddonCameras[id]) == 0 {
		return
	}
	if err := home.Get().SetAddonCameras(id, nil); err != nil {
		slog.Warn("addonhost: the cameras ticked for an add-on could not be let go", "addon", id, "err", err)
	}
}
