//go:build !dot && !spot

package display

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// A face that shows Music Assistant's music itself ("face": {"music": true}) stays up over it, and only
// over it: a followed room, this player's own streams (AirPlay, Spotify), another face and a face with
// no page all have Now Playing as before.
func TestAddonFaceShowsItsOwnMusic(t *testing.T) {
	fh, d, _ := useFaceHost(t)
	sh := &fakeHost{tiles: []addonhost.ScreenTile{{ID: "desk", Name: "Desk"}, {ID: "plain", Name: "Plain"}}}
	useHost(t, sh)
	fh.mu.Lock()
	fh.addons = []addonhost.FaceAddon{{ID: "desk", Name: "Desk", OwnMusic: true}, {ID: "plain", Name: "Plain"}}
	fh.mu.Unlock()
	refreshAddonFaces()

	var following, assistant, playing, paused bool
	oldFollows, oldAssistant, oldOwn := followsRoom, musicAssistantShowing, ownPlaying
	t.Cleanup(func() { followsRoom, musicAssistantShowing, ownPlaying = oldFollows, oldAssistant, oldOwn })
	followsRoom = func() bool { return following }
	musicAssistantShowing = func() bool { return assistant }
	ownPlaying = func() (bool, bool) { return playing, paused }

	style := func(s string) {
		t.Helper()
		if err := config.Set().Screen().ClockStyle(s); err != nil {
			t.Fatal(err)
		}
	}
	style("addon:desk")
	assistant = true
	if !d.nowPlaying() {
		t.Error("a face with no page kept Now Playing away")
	}
	at := time.Now()
	sh.set("desk", addonapi.OnPage, sampleFacePage(), at)
	sh.set("plain", addonapi.OnPage, sampleFacePage(), at)

	for _, c := range []struct {
		name                                  string
		style                                 string
		following, assistant, playing, paused bool
		want                                  bool
	}{
		{"Music Assistant", "addon:desk", false, true, false, false, false},
		{"Music Assistant on a face without music", "addon:plain", false, true, false, false, true},
		{"Music Assistant on the Classic clock", styleClassic, false, true, false, false, true},
		{"a followed room", "addon:desk", true, false, false, false, true},
		{"a followed room beside Music Assistant", "addon:desk", true, true, false, false, true},
		{"AirPlay", "addon:desk", false, false, true, false, true},
		{"AirPlay paused", "addon:desk", false, false, false, true, true},
		{"AirPlay while Music Assistant waits paused", "addon:desk", false, true, true, false, true},
	} {
		style(c.style)
		following, assistant, playing, paused = c.following, c.assistant, c.playing, c.paused
		if got := d.nowPlaying(); got != c.want {
			t.Errorf("%s: Now Playing %v, want %v", c.name, got, c.want)
		}
	}
}
