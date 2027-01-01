package home

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

type sentCall struct {
	service string
	data    map[string]any
}

func modeCalls(t *testing.T) *[]sentCall {
	t.Helper()
	var sent []sentCall
	was := followCall
	followCall = func(domain, service string, data map[string]any) error {
		if domain != "media_player" {
			t.Errorf("domain %q, want media_player", domain)
		}
		sent = append(sent, sentCall{service, data})
		return nil
	}
	t.Cleanup(func() { followCall = was })
	return &sent
}

func playingWith(features float64, extra map[string]any) hass.LiveEntity {
	attrs := map[string]any{"friendly_name": "Kitchen", "media_title": "Song", "media_artist": "Band", "supported_features": features}
	for k, v := range extra {
		attrs[k] = v
	}
	return hass.LiveEntity{ID: "media_player.kitchen", State: "playing", Attrs: attrs}
}

// Each button is there only for its own supported_features bit, and the page's state is the player's.
func TestShuffleAndRepeatAreShownPerFeatureBit(t *testing.T) {
	const kitchen = "media_player.kitchen"
	cases := []struct {
		name         string
		features     float64
		shuf, repeat bool
	}{
		{"neither", 0, false, false},
		{"shuffle only", shuffleSetFeature, true, false},
		{"repeat only", repeatSetFeature, false, true},
		{"both", shuffleSetFeature | repeatSetFeature | 4, true, true},
	}
	for _, tc := range cases {
		setFollowed(t, kitchen)
		Get().heard(kitchen, playingWith(tc.features, map[string]any{"shuffle": true, "repeat": "one"}))
		m := Get().Radio().Modes
		if m.ShuffleShown() != tc.shuf || m.RepeatShown() != tc.repeat {
			t.Errorf("%s: shown shuffle=%v repeat=%v, want %v %v", tc.name, m.ShuffleShown(), m.RepeatShown(), tc.shuf, tc.repeat)
		}
		if tc.shuf && !m.Shuffle || tc.repeat && m.Repeat != RepeatOne {
			t.Errorf("%s: state shuffle=%v repeat=%q was not taken from the attributes", tc.name, m.Shuffle, m.Repeat)
		}
	}
}

func TestRepeatCyclesOffAllOneOff(t *testing.T) {
	for cur, want := range map[string]string{"off": "all", "": "all", "all": "one", "one": "off", "junk": "all"} {
		if got := NextRepeat(cur); got != want {
			t.Errorf("NextRepeat(%q) = %q, want %q", cur, got, want)
		}
	}
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	sent := modeCalls(t)
	Get().heard(kitchen, playingWith(repeatSetFeature, map[string]any{"repeat": "off"}))
	for _, want := range []string{"all", "one", "off"} {
		Get().CycleRepeat()
		last := (*sent)[len(*sent)-1]
		if last.service != "repeat_set" || last.data["repeat"] != want || last.data["entity_id"] != kitchen {
			t.Fatalf("sent %s %v, want repeat_set %s on the kitchen", last.service, last.data, want)
		}
		if got := Get().Radio().Modes.Repeat; got != want {
			t.Errorf("page shows repeat %q right after the tap, want %q", got, want)
		}
	}
}

func TestShuffleToggles(t *testing.T) {
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	sent := modeCalls(t)
	Get().heard(kitchen, playingWith(shuffleSetFeature, map[string]any{"shuffle": false}))
	Get().ToggleShuffle()
	Get().ToggleShuffle()
	if len(*sent) != 2 {
		t.Fatalf("%d calls, want 2", len(*sent))
	}
	for i, want := range []bool{true, false} {
		c := (*sent)[i]
		if c.service != "shuffle_set" || c.data["shuffle"] != want || c.data["entity_id"] != kitchen {
			t.Errorf("call %d: %s %v, want shuffle_set shuffle=%v", i, c.service, c.data, want)
		}
	}
}

// A state Home Assistant sent before it heard the tap does not put the old mode back over it.
func TestAModeSetFromHereStandsOverAnOlderState(t *testing.T) {
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	modeCalls(t)
	Get().heard(kitchen, playingWith(shuffleSetFeature, map[string]any{"shuffle": false}))
	Get().ToggleShuffle()
	Get().heard(kitchen, playingWith(shuffleSetFeature, map[string]any{"shuffle": false}))
	if !Get().Radio().Modes.Shuffle {
		t.Error("an older state undid the shuffle just set")
	}
}

// With no button for the mode, a tap sends nothing.
func TestNoSendWithoutTheFeatureBit(t *testing.T) {
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	sent := modeCalls(t)
	Get().heard(kitchen, playingWith(0, nil))
	Get().ToggleShuffle()
	Get().CycleRepeat()
	if len(*sent) != 0 {
		t.Errorf("%d calls for a player without the bits", len(*sent))
	}
}

// Radio, which every part of the program calls, never asks Home Assistant for the modes; only the page
// that draws the buttons does, and only while it is up on a screen that is on.
func TestOnlyTheNowPlayingPageReadsTheOwnModes(t *testing.T) {
	var reads atomic.Int32
	wasRead, wasReady, wasEvery := ownModesRead, ownReady, ownModesEvery
	ownModesRead = func() (PlayModes, error) {
		reads.Add(1)
		return PlayModes{Entity: "media_player.show", CanShuffle: true, CanRepeat: true, Repeat: RepeatOne}, nil
	}
	ownReady, ownModesEvery = func() bool { return true }, 0
	t.Cleanup(func() {
		ownModesRead, ownReady, ownModesEvery = wasRead, wasReady, wasEvery
		own.Lock()
		own.modes, own.seen = PlayModes{}, time.Time{}
		own.Unlock()
	})
	f := &Feature{}
	settle := func() {
		for i := 0; i < 200; i++ {
			own.Lock()
			busy := own.fetching
			own.Unlock()
			if !busy {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	for i := 0; i < 3; i++ {
		_ = f.Radio() // the Spot strip, the add-on host, the assistant, the drawer
	}
	settle()
	if reads.Load() != 0 {
		t.Fatalf("Radio read the player's state %d times", reads.Load())
	}
	f.OwnModes(Radio{MA: true}, false) // the screen is off
	f.OwnModes(Radio{Playing: true}, true)
	f.OwnModes(Radio{MA: true, Followed: true}, true)
	settle()
	if reads.Load() != 0 {
		t.Fatalf("a page that is not up read the player's state %d times", reads.Load())
	}
	f.OwnModes(Radio{MA: true}, true)
	settle()
	if reads.Load() != 1 {
		t.Fatalf("the page up read the state %d times, want 1", reads.Load())
	}
	if m := f.OwnModes(Radio{MA: true}, true).Modes; !m.ShuffleShown() || m.Repeat != RepeatOne {
		t.Errorf("the page has modes %+v", m)
	}
	settle()
}

// The modes are forgotten when the Music Assistant track goes, and a tap then sends nothing.
func TestOwnModesAreForgottenWhenTheTrackEnds(t *testing.T) {
	wasReady := ownReady
	ownReady = func() bool { return false }
	t.Cleanup(func() { ownReady = wasReady })
	own.Lock()
	own.modes = PlayModes{Entity: "media_player.show", CanShuffle: true, CanRepeat: true}
	own.Unlock()
	f := &Feature{}
	if m := f.OwnModes(Radio{MA: true}, true).Modes; !m.ShuffleShown() {
		t.Fatal("a Music Assistant track lost its modes")
	}
	if m := f.OwnModes(Radio{Playing: true}, true).Modes; m.ShuffleShown() || m.RepeatShown() {
		t.Error("the modes outlived the Music Assistant track")
	}
	own.Lock()
	gone := own.modes
	own.Unlock()
	if gone.Entity != "" {
		t.Errorf("own modes %+v kept after the track", gone)
	}
}

// A call that fails puts the mode back; one that Home Assistant ignores shows what it last said once the
// hold is over.
func TestAFailedOrIgnoredModeIsNotLeftOnScreen(t *testing.T) {
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	was := followCall
	followCall = func(string, string, map[string]any) error { return errors.New("refused") }
	t.Cleanup(func() { followCall = was })
	Get().heard(kitchen, playingWith(shuffleSetFeature|repeatSetFeature, map[string]any{"shuffle": false, "repeat": "off"}))
	Get().ToggleShuffle()
	Get().CycleRepeat()
	if m := Get().Radio().Modes; m.Shuffle || m.Repeat != RepeatOff {
		t.Errorf("a refused call left shuffle=%v repeat=%q on screen", m.Shuffle, m.Repeat)
	}

	followCall = func(string, string, map[string]any) error { return nil }
	Get().ToggleShuffle()
	if !Get().Radio().Modes.Shuffle {
		t.Fatal("the tap is not shown at once")
	}
	followed.mu.Lock()
	followedPlayer(kitchen).modesHeld = time.Now().Add(-time.Second) // the hold is over; HA said nothing new
	followed.mu.Unlock()
	if Get().Radio().Modes.Shuffle {
		t.Error("a change Home Assistant ignored stays on screen after the hold")
	}
}

func TestAudiobooksAndPodcastsHaveNoModes(t *testing.T) {
	for _, kind := range []string{"audiobook", "podcast", "podcast_episode"} {
		m := modesOf("media_player.x", map[string]any{"supported_features": float64(shuffleSetFeature | repeatSetFeature), "media_content_type": kind})
		if m.ShuffleShown() || m.RepeatShown() {
			t.Errorf("%s shows shuffle or repeat", kind)
		}
	}
	if m := modesOf("media_player.x", map[string]any{"supported_features": float64(shuffleSetFeature), "media_content_type": "music"}); !m.ShuffleShown() {
		t.Error("music has no shuffle")
	}
}
