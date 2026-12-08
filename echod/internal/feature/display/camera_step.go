//go:build !dot

package display

import (
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// Stepping through cameras on a sideways swipe, shared by the Echo Show (#930) and the Echo Spot:
// left goes to the next camera in the Camera list order (the same order as the drawer, the grid and
// the Spot's camera dial), right to the one before, wrapping around either end.

// showCameraAlone puts entity up for the device's Camera time setting; a variable so that tests can
// see a grid tap or a sideways swipe ask for a camera without starting a live fetch.
var showCameraAlone = func(entity string) { home.Get().ShowCamera(entity, cameraScreenTime()) }

// canStepCamera reports whether view v may be stepped to another camera by a sideways swipe.
// A captioned view is a notification's, and stepping to the next camera would replace it without a
// word to Home Assistant; it stays until dismissed. The camera grid is several cameras at once, not
// one place on the list.
func canStepCamera(v home.CameraView) bool {
	return v.Caption == nil && len(v.Grid) == 0 && v.Entity != home.GridEntity
}

// nextCamera is the entity by steps from current in cams, wrapping around either end, or "" when
// there is no other camera to step to.
func nextCamera(cams []config.Camera, current string, by int) string {
	if len(cams) == 0 {
		return ""
	}
	i := 0
	for k, c := range cams {
		if c.Entity == current {
			i = k
		}
	}
	i = ((i+by)%len(cams) + len(cams)) % len(cams)
	if cams[i].Entity == current {
		return ""
	}
	return cams[i].Entity
}

// stepCamera shows the camera after (or before) the one up, round the list.
func stepCamera(current string, by int) {
	if next := nextCamera(home.Get().Cameras(), current, by); next != "" {
		showCameraAlone(next)
	}
}

// stepCameraView steps view v by cameras in the list when v allows stepping (canStepCamera).
func stepCameraView(v home.CameraView, by int) {
	if !canStepCamera(v) {
		return
	}
	stepCamera(v.Entity, by)
}
