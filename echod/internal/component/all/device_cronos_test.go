//go:build !dot && !spot

package all

import (
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
)

// notOnThisDevice is what the Echo Show 5 does not put up: it has no LED ring, so nothing that sets
// what a ring shows (led.HasRing). A panel, built on the Show's, differs a little (notOnPanel,
// onlyOnPanel).
//
// The On-device dashboard layout is the Spot's alone for now (dashboard.HasRooms): shared, but not put
// up here.
var notOnThisDevice = append(append(append([]string(nil), ringOnly...), append(notOnPanel, "screen_dashboard_drawn_layout", "screen_dashboard_rooms_menu")...), noLightLevels()...)

// deviceSpecific is what the Show has beyond the shared list: AirPlay and Spotify Connect (which the
// Spot has too, by its own list), the video player (feature/video), which neither the Spot nor the
// Dot has, the next alarm on the night clock, which only an Echo Show 5 or Show 8 offers (the tests
// run as a Show 5: a machine with no panel named is read as the 2nd gen, layout.Show5), and Show
// Microphone off, which only a board with a red mute light offers (not the Skylight or a panel).
// A panel's list goes without what notOnPanel names and has onlyOnPanel's besides.
var deviceSpecific = append(slices.DeleteFunc([]string{"airplay", "airplay_sets_volume", "spotify_connect", "video", "dlna_video", "video_state", "video_title", "video_error", "clock_hold_gesture", "screen_night_alarm", "screen_microphone_off"},
	func(id string) bool { return slices.Contains(notOnPanel, id) }), onlyOnPanel...)

// The Show plays videos from Home Assistant: the actions an automation calls are there. A panel has no
// video player (video.Here), and no actions for one.
func TestTheShowHasTheVideoActions(t *testing.T) {
	have := map[string]bool{}
	for _, a := range component.Default().Actions() {
		have[a.Name] = true
	}
	for _, name := range []string{"play_video", "stop_video", "pause_video", "resume_video"} {
		if have[name] != video.Here {
			t.Errorf("%s action: %v, want %v", name, have[name], video.Here)
		}
	}
}

// actionsNotOnThisDevice: the Show offers every action the shared code has.
var actionsNotOnThisDevice = map[string]string{}
