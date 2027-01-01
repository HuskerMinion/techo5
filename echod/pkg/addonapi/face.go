package addonapi

import "context"

// Home faces (face1): an add-on with the screen.face capability can be chosen as the device's home
// screen on the Clock style select (clock_style = "addon:<id>"), shown instead of the clock whenever
// nothing else is on the screen during the day. It draws its own page scene (scene.set/scene.patch,
// its images) on the whole screen with no name bar and no close button; everything that outranks the
// clock outranks the face too, and if the add-on is not running, crashes, or has set no scene, the
// device draws the Classic clock instead and keeps the owner's choice.
//
// While the add-on is shown as a face, scene.patch on its page is held to one a second: rapid
// patches are merged and applied on the next second, not refused, so a ticking face does not keep
// the device busy all day.

// LevelFace1 is an add-on's page as the home screen (screen.face): offered at the end of Clock style
// beside the built-in styles (face.go).
const LevelFace1 = "face1"

// LevelFace2 is a home face that draws the running timers itself (FaceOptions.Timers). A version whose
// addon.json sets "timers" requires face2 beside face1: firmware from before it refuses the key.
const LevelFace2 = "face2"

// LevelFace3 is a home face that shows Music Assistant's music itself (FaceOptions.Music). A version
// whose addon.json sets "music" requires face3 beside face1: firmware from before it refuses the key.
const LevelFace3 = "face3"

// CapScreenFace ("face1") lets the owner choose the add-on's page as the home screen instead of the
// clock when nothing else is on the screen. It needs CapScreen, and never goes with CapScreenHold or
// CapPanel.
const CapScreenFace = "screen.face"

// Home faces, with the screen.face capability.
const (
	OpFaceStatus   = "face.status"
	EventFaceState = "face.state"
)

// FaceStatus.Reason values: why the add-on's face is or is not on the screen right now.
const (
	FaceReasonUnchosen  = "unchosen"
	FaceReasonShown     = "shown"
	FaceReasonPreempted = "preempted"
	FaceReasonNight     = "night"
	FaceReasonOff       = "off"
)

// FaceOptions is addon.json's optional "face" object, allowed only with the screen.face capability.
// When Time is true, the device draws a small time over the face in the owner's 12/24-hour format
// (top left on a Show, top of the circle on the Spot); absent or false, the add-on draws its own
// time or none.
type FaceOptions struct {
	Time bool `json:"time,omitempty"`

	// Timers is true for a face that draws the running timers itself (face2): a Show leaves its own
	// timer display off that face, in every Timers on the clock style. It needs CapAlarmsRead. A timer
	// that finishes still rings on the device's own page, and the Classic clock that stands in for an
	// add-on that is not running still shows the timers.
	Timers bool `json:"timers,omitempty"`

	// Music is true for a face that shows what Music Assistant plays on the device itself (face3): a
	// Show leaves Now Playing and the music strip off that face for it. Everything else that plays, and a
	// followed room, still has them, and so has Music Assistant while the add-on has no page to show.
	Music bool `json:"music,omitempty"`
}

// FaceStatus answers face.status and is the data of a face.state event: whether the owner has chosen
// this add-on as the home screen, whether its face is shown now, and why. An add-on can stop
// redrawing while Shown is false.
type FaceStatus struct {
	Chosen bool   `json:"chosen"`
	Shown  bool   `json:"shown"`
	Reason string `json:"reason"`
}

// FaceStatus asks whether this add-on is chosen as the home screen and whether its face is shown
// now, with the screen.face capability (face1). The face.state event says it again whenever any
// field changes; it arrives on Events (Event.Decode).
func (c *Client) FaceStatus(ctx context.Context) (FaceStatus, error) {
	var st FaceStatus
	err := c.Call(ctx, OpFaceStatus, None{}, &st)
	return st, err
}
