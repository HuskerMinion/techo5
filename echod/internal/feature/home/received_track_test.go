package home

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// What another sender plays to this device is marked as received; what Music Assistant carries is not.
func TestCarriedMarksReceivedTrack(t *testing.T) {
	for _, from := range []string{AirPlayName, SpotifyName, DLNAName, media.LineInName,
		media.AddonPrefix + "lms", media.BluetoothPrefix + "Phone"} {
		r := carriedFrom(Radio{}, playingSnapshot{recvFrom: from, recvTitle: "Africa", ownPlaying: true})
		if !r.Received || r.Title != "Africa" {
			t.Errorf("%s: Received %v title %q", from, r.Received, r.Title)
		}
	}
	if r := carriedFrom(Radio{}, playingSnapshot{extTitle: "Africa", carried: true}); r.Received {
		t.Errorf("Music Assistant's track is marked as received: %+v", r)
	}
}

// Audio an add-on plays with media.play is a titled track of this player's own, not a station either.
func TestCarriedMarksAddonsTitledAudio(t *testing.T) {
	for _, addon := range []bool{true, false} {
		r := carriedFrom(Radio{}, playingSnapshot{ownPlaying: true, titled: true,
			own: media.Title{Title: "Africa", Source: "Player", Addon: addon}})
		if r.Received != addon {
			t.Errorf("addon %v: Received %v", addon, r.Received)
		}
	}
}

// The star's press is checked again at save time: the page it was drawn on may be a track behind, and
// a failed Music Assistant favorite falls back to here.
func TestFavoriteNowRefusesReceivedTrack(t *testing.T) {
	was := addFavorite
	var saved []string
	addFavorite = func(s string) error { saved = append(saved, s); return nil }
	t.Cleanup(func() { addFavorite = was })

	from := media.AddonPrefix + "lms"
	media.Get().SetAddonTrack(from, media.AddonNames{Source: "Squeezelite", Title: "Africa"}, true,
		func(media.Transport) func() { return func() {} }, nil)
	t.Cleanup(func() { media.Get().ClearAddonTrack(from) })

	if err := (&Feature{}).FavoriteNow(); err == nil || len(saved) > 0 {
		t.Errorf("err %v, saved %q: a received track was saved", err, saved)
	}
}
