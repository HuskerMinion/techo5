//go:build !dot

package display

import (
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// The radio and player lookups transport and station stepping use; tests put their own in.
var (
	radioNow      = func() home.Radio { return home.Get().Radio() }
	playStation   = func(station string) { home.Get().Play(station) }
	followingRoom = home.Following
	skipReaches   = func() bool { return media.Get().SkipReaches() }
	sendTransport = transport
)

// transport is a play, pause, back or forward button on the music: the followed player's when the page
// is showing it (home/follow.go), this device's music otherwise.
func transport(t media.Transport) {
	if followingRoom() {
		go home.Get().FollowTransport(t)
		return
	}
	media.Get().Transport(t)
}

// currentStation is the station playing, or the one tapped last until Home Assistant says.
func currentStation(rd home.Radio) string {
	if rd.Now != "" {
		return rd.Now
	}
	return rd.Chosen
}

// stationListed reports whether name matches one of stations without regard to case.
func stationListed(stations []string, name string) bool {
	for _, s := range stations {
		if strings.EqualFold(s, name) {
			return true
		}
	}
	return false
}

// stepFrom is the station a step counts from: the one tapped last while it is still on its way
// (Chosen, until Now catches up), so two quick taps go two stations on rather than asking for the
// same one twice; what is playing otherwise. Chosen is only used when Now is empty or is one of the
// device's stations, so a stale Chosen never makes Next/Previous step stations while non-station
// audio is playing.
func stepFrom(rd home.Radio) string {
	if rd.Chosen != "" && (rd.Now == "" || stationListed(rd.Stations, rd.Now)) {
		return rd.Chosen
	}
	return rd.Now
}

// stationIndex is the position of the station a step counts from in rd.Stations, matched without case,
// or -1 when it is not one of the device's stations.
func stationIndex(rd home.Radio) int {
	i := -1
	cur := stepFrom(rd)
	for k, s := range rd.Stations {
		if strings.EqualFold(s, cur) {
			i = k
		}
	}
	return i
}

// stepStation plays the station after (or before) the one playing, round the current list. On another
// room's player it is that player's next or previous track: it has no stations of this device's. So is
// it for a track this device plays that is not one of its stations and whose source can skip (Music
// Assistant's queue, a DLNA controller that is listening: SkipReaches), as the Show's buttons are
// (techo5-spot#20: a Music Assistant queue on the Spot itself swiped to the radio).
func stepStation(by int) {
	rd := radioNow()
	i := stationIndex(rd)
	if followingRoom() || (i < 0 && skipReaches()) {
		if by > 0 {
			sendTransport(media.TransportNext)
		} else {
			sendTransport(media.TransportPrevious)
		}
		return
	}
	if len(rd.Stations) == 0 {
		return
	}
	i = ((i+by)%len(rd.Stations) + len(rd.Stations)) % len(rd.Stations)
	playStation(rd.Stations[i])
}
