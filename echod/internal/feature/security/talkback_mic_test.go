//go:build !dot && !spot && !panel

package security

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// Talk through cameras needs microphones to talk with: the Skylight Calendar 15, a Show build with
// none, does not offer the switch to Home Assistant.
func TestTalkBackSwitchNeedsMicrophones(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := Get()
	offered := func() bool {
		for _, e := range f.Entities() {
			if e.Object() == "talk_back" {
				return true
			}
		}
		return false
	}
	saved := layout.Board
	defer func() { layout.Board = saved }()

	layout.Board = "cronos"
	if webPages && !offered() {
		t.Error("a Show 5 does not offer Talk through cameras")
	}
	layout.Board = "skylight"
	if offered() {
		t.Error("the Skylight offers Talk through cameras with no microphone")
	}
}
