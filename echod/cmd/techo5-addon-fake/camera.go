package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"slices"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The fake daemon's camera viewer (camera1): three cameras, ticked for the add-on, and a view that goes
// up, says so, and is closed from the keyboard as somebody at the device would. Its stills are plain
// colored pictures. Omitted on -family dot, where every camera.* op answers unavailable.

var fakeCameras = []addonapi.CameraInfo{
	{ID: "cam-0000000000000001", Name: "Front door"},
	{ID: "cam-0000000000000002", Name: "Garden"},
	{ID: "cam-0000000000000003", Name: "This device"},
}

type fakeCamera struct{ d *fake }

func (c fakeCamera) CameraList(string) []addonapi.CameraInfo { return slices.Clone(fakeCameras) }

func (c fakeCamera) CameraOpen(id, camera string, d time.Duration, askedAt time.Time) error {
	i := slices.IndexFunc(fakeCameras, func(i addonapi.CameraInfo) bool { return i.ID == camera })
	if i < 0 {
		return addonapi.Errorf(addonapi.CodeNotFound, "no camera with that id is ticked for this add-on")
	}
	c.d.mu.Lock()
	if c.d.cameraUp == "" && askedAt.IsZero() {
		c.d.mu.Unlock()
		return addonapi.Errorf(addonapi.CodeBusy, "camera.open is only in answer to a person, unless the add-on's own view is up (type a command, or tap)")
	}
	c.d.cameraUp = camera
	if c.d.cameraTimer != nil {
		c.d.cameraTimer.Stop()
		c.d.cameraTimer = nil
	}
	if d > 0 {
		c.d.cameraTimer = time.AfterFunc(d, func() { c.d.cameraEnd(addonapi.CameraWhyTime) })
	}
	c.d.mu.Unlock()
	if d > 0 {
		c.d.say("shows the camera %s for %v", fakeCameras[i].Name, d)
	} else {
		c.d.say("shows the camera %s until it is closed (camera close)", fakeCameras[i].Name)
	}
	c.d.srv.CameraChanged(id, addonapi.CameraState{Open: true, Camera: camera})
	return nil
}

func (c fakeCamera) CameraClose(string) { c.d.cameraEnd(addonapi.CameraWhyAddon) }

func (c fakeCamera) CameraStill(string) (addonapi.CameraStill, error) {
	c.d.mu.Lock()
	up := c.d.cameraUp
	c.d.mu.Unlock()
	i := slices.IndexFunc(fakeCameras, func(i addonapi.CameraInfo) bool { return i.ID == up })
	if i < 0 {
		return addonapi.CameraStill{}, addonapi.Errorf(addonapi.CodeUnavailable, "no camera view of the add-on's is up")
	}
	const w, h = 640, 360
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), uint8(80 * i), 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		return addonapi.CameraStill{}, err
	}
	return addonapi.CameraStill{Camera: up, Width: w, Height: h, JPEG: b.Bytes()}, nil
}

// cameraEnd ends the view, if one is up, and tells the add-on why. It says whether one was.
func (d *fake) cameraEnd(why string) bool {
	d.mu.Lock()
	was := d.cameraUp
	d.cameraUp = ""
	if d.cameraTimer != nil {
		d.cameraTimer.Stop()
		d.cameraTimer = nil
	}
	d.mu.Unlock()
	if was == "" {
		return false
	}
	d.say("the camera view is closed: %s", why)
	d.srv.CameraChanged(d.id, addonapi.CameraState{Camera: was, Why: why})
	return true
}

// cameraKeys is the keyboard's camera command: what ends an add-on's view on a device.
func (d *fake) cameraKeys(rest string) {
	if d.family == "dot" {
		d.say("a dot has no camera viewer")
		return
	}
	why := ""
	switch strings.TrimSpace(rest) {
	case "close":
		why = addonapi.CameraWhyClosed
	case "replace":
		why = addonapi.CameraWhyReplaced
	case "untick":
		why = addonapi.CameraWhyStopped
	default:
		d.say("camera takes close, replace or untick")
		return
	}
	if !d.cameraEnd(why) {
		d.say("no camera view is up")
	}
}
