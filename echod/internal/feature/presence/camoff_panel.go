//go:build panel

package presence

import "github.com/HuskerMinion/techo5/echod/internal/hardware/camera"

// errCameraOff is the camera refused because nobody has turned it on: a panel's Android camera is off
// until Home Assistant's Camera streaming switch is, and presence sees nothing until then.
var errCameraOff = camera.ErrOff
