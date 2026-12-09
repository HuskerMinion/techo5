//go:build !dot && !spot && !panel

package talkback

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// A Show talks through cameras; the Skylight Calendar 15, with no microphone, does not, so its camera
// page never shows Talk.
func TestAvailableNeedsMicrophones(t *testing.T) {
	saved := layout.Board
	defer func() { layout.Board = saved }()
	layout.Board = "cronos"
	if !Available() {
		t.Error("a Show 5 cannot talk through cameras")
	}
	layout.Board = "skylight"
	if Available() {
		t.Error("the Skylight can talk through cameras with no microphone")
	}
	if Offered("camera.front_door") {
		t.Error("the Skylight offers Talk on the camera page")
	}
}
