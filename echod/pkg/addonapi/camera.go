package addonapi

import (
	"context"
	"time"
)

// The device's camera viewer (camera1): an add-on granted camera.view can list the cameras the owner
// ticked for it, put one up on the screen in the device's own viewer, switch to another, take a still of
// the picture on the screen, and close the view again. It never gets a camera's address or login.
//
// A view has no time limit unless the add-on asks for one: it stays until somebody taps it, the add-on
// closes it, or something else takes the screen's camera view. The add-on's name and how to close the
// view are on it the whole time. Opening one is in answer to a person, as screen.open is; switching
// while the add-on's own view is up is not held to that. Shows and the Spot; a Dot answers unavailable.

// LevelCamera1 is the catalog requires level for the camera viewer (camera.view).
const LevelCamera1 = "camera1"

// CapCameraView ("camera1") lets an add-on show the cameras the owner ticked for it in the device's own
// viewer, and take stills of them while they are shown. Its consent line is in bold.
const CapCameraView = "camera.view"

// Camera viewer ops and event, with the camera.view capability.
const (
	OpCameraList     = "camera.list"
	OpCameraOpen     = "camera.open"
	OpCameraStill    = "camera.still"
	OpCameraClose    = "camera.close"
	EventCameraState = "camera.state"
)

// Limits of the camera viewer: camera.open is held to CameraOpenBurst at once and one every
// CameraOpenEvery after, and camera.still to one every CameraStillEvery.
const (
	CameraOpenBurst  = 5
	CameraOpenEvery  = time.Second
	CameraStillEvery = time.Second
	// MinCameraSeconds and MaxCameraSeconds are what camera.open's seconds may be when it gives any.
	MinCameraSeconds = 5
	MaxCameraSeconds = 24 * 60 * 60
)

// CameraState.Why values: why the add-on's view ended.
const (
	CameraWhyClosed   = "closed"   // somebody at the device closed it
	CameraWhyTime     = "time"     // the seconds camera.open gave are up
	CameraWhyReplaced = "replaced" // another camera, a doorbell or a notification's picture took its place
	CameraWhyAddon    = "addon"    // the add-on closed it (camera.close)
	CameraWhyStopped  = "stopped"  // the owner took the camera away from the add-on
)

// CameraInfo is a camera the owner ticked for the add-on: an id that stays the same for that camera, and
// its name as the device shows it. The id says nothing of what the camera is or where.
type CameraInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CameraList answers camera.list, in the device's own order. It is empty until the owner ticks one.
type CameraList struct {
	Cameras []CameraInfo `json:"cameras"`
}

// CameraOpen is the arguments to camera.open: a camera's id from camera.list, and for how many seconds
// to show it. No seconds (0) is until it is closed.
type CameraOpen struct {
	Camera  string `json:"camera"`
	Seconds int    `json:"seconds,omitempty"`
}

// CameraStill answers camera.still: the picture on the screen, as a JPEG of at most MaxImage bytes
// (base64 in the message), and which camera it is of.
type CameraStill struct {
	Camera string `json:"camera"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	JPEG   []byte `json:"jpeg"`
}

// CameraState is the data of a camera.state event: the add-on's view went up or changed camera (Open
// with the camera's id), or ended, and why (CameraWhy*).
type CameraState struct {
	Open   bool   `json:"open"`
	Camera string `json:"camera"`
	Why    string `json:"why,omitempty"`
}

// CameraList asks which cameras the owner ticked for the add-on, with the camera.view capability
// (camera1).
func (c *Client) CameraList(ctx context.Context) ([]CameraInfo, error) {
	var l CameraList
	err := c.Call(ctx, OpCameraList, None{}, &l)
	return l.Cameras, err
}

// CameraOpen puts a camera from camera.list up on the screen, or switches the add-on's own view to it,
// with the camera.view capability (camera1). d is how long; 0 is until it is closed. It is only in
// answer to a person unless the add-on's view is up already, and answers busy otherwise, and while a
// call, an alarm or a camera view that is not the add-on's has the screen.
func (c *Client) CameraOpen(ctx context.Context, camera string, d time.Duration) error {
	seconds := int(d / time.Second)
	if d != 0 && seconds == 0 {
		seconds = 1 // not 0, which is no limit: the device says it is too short
	}
	return c.Call(ctx, OpCameraOpen, CameraOpen{Camera: camera, Seconds: seconds}, nil)
}

// CameraStill takes a still of the picture the add-on's view shows now, with the camera.view capability
// (camera1). It answers unavailable while there is no picture, and with no view of the add-on's up.
func (c *Client) CameraStill(ctx context.Context) (CameraStill, error) {
	var s CameraStill
	err := c.Call(ctx, OpCameraStill, None{}, &s)
	return s, err
}

// CameraClose closes the add-on's own view, and no other, with the camera.view capability (camera1).
// It answers ok when none is up.
func (c *Client) CameraClose(ctx context.Context) error {
	return c.Call(ctx, OpCameraClose, None{}, nil)
}
