//go:build linux

package bluez

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/godbus/dbus/v5"
)

// A phone playing to this device says over AVRCP what it is playing: bluetoothd puts it in its
// MediaPlayer1's Track (Title, Artist, Album, Duration in milliseconds), with Status and Position
// (milliseconds) beside it, and says each change of them in a PropertiesChanged. They are followed
// from those, never asked for. A phone that sends nothing leaves Track empty.

// songProps are the MediaPlayer1 properties songOf reads, kept from what bluetoothd says of them.
var songProps = []string{"Track", "Status", "Position"}

// PlayerTrack is the song a device's AVRCP player, the one Control asks (playerOf), says it is on,
// and what it is doing with it. A device with no player, or one that names nothing, has an empty
// Title.
type PlayerTrack struct {
	Device dbus.ObjectPath
	Player dbus.ObjectPath // empty with no player

	Title, Artist, Album string
	Duration             time.Duration // zero when not said

	Status string // as PlayerStatus's
	// Position is how far into the song it was when it said so. PositionSaid is whether this change
	// is that: bluetoothd says the position only when it moves other than by playing (a seek, a new
	// song, the phone asked), and between those it runs on by itself while the song plays.
	Position     time.Duration
	PositionSaid bool
}

// songOf is device's song in players, as its player said it last.
func songOf(players map[dbus.ObjectPath]map[string]map[string]dbus.Variant, device dbus.ObjectPath) PlayerTrack {
	t := PlayerTrack{Device: device}
	p, ok := playerOf(players, device)
	if !ok {
		return t
	}
	t.Player = p
	props := players[p][playerIfc]
	t.Status, _ = props["Status"].Value().(string)
	if ms, ok := props["Position"].Value().(uint32); ok {
		t.Position = time.Duration(ms) * time.Millisecond
	}
	track, _ := props["Track"].Value().(map[string]dbus.Variant)
	t.Title = songText(track["Title"])
	t.Artist = songText(track["Artist"])
	t.Album = songText(track["Album"])
	if ms, ok := track["Duration"].Value().(uint32); ok {
		t.Duration = time.Duration(ms) * time.Millisecond
	}
	return t
}

// playerChanged follows a change of a MediaPlayer1's: its Status for PlayerChanged, and its song for
// TrackChanged.
func (a *Adapter) playerChanged(s *dbus.Signal) {
	st, status := playerStatus(s)
	addressed := status && a.addressed(st)
	a.mu.Lock()
	t, song := a.keepPlayerLocked(s)
	a.mu.Unlock()
	if addressed {
		a.PlayerChanged.Emit(st)
	}
	if song {
		a.TrackChanged.Emit(t)
	}
}

// keepPlayerLocked keeps what a MediaPlayer1's PropertiesChanged says of its song, and says whether
// its device's song changed with it (songChangedLocked). Called with mu held.
func (a *Adapter) keepPlayerLocked(s *dbus.Signal) (PlayerTrack, bool) {
	if a.players[s.Path] == nil {
		a.players[s.Path] = map[string]map[string]dbus.Variant{}
	}
	kept := a.players[s.Path][playerIfc]
	if kept == nil {
		kept = map[string]dbus.Variant{}
		a.players[s.Path][playerIfc] = kept
	}
	props, _ := s.Body[1].(map[string]dbus.Variant)
	for _, k := range songProps {
		if v, ok := props[k]; ok {
			kept[k] = v
		}
	}
	if len(s.Body) >= 3 {
		gone, _ := s.Body[2].([]string)
		for _, k := range songProps {
			if slices.Contains(gone, k) {
				delete(kept, k)
			}
		}
	}
	_, said := props["Position"]
	return a.songChangedLocked(deviceOf(s.Path), said)
}

// songChangedLocked is device's song now, and whether it is not the one last given for it: another
// player addressed, another song, or the same one paused, played or moved. Called with mu held.
func (a *Adapter) songChangedLocked(device dbus.ObjectPath, said bool) (PlayerTrack, bool) {
	if a.songs == nil {
		a.songs = map[dbus.ObjectPath]PlayerTrack{}
	}
	cur := songOf(a.players, device)
	last, had := a.songs[device]
	last.PositionSaid = false
	if (had && last == cur) || (!had && cur.Player == "") {
		return PlayerTrack{}, false
	}
	cur.PositionSaid = said
	if cur.Player == "" {
		delete(a.songs, device)
	} else {
		a.songs[device] = cur
	}
	return cur, true
}

// Song is device's song as last given (TrackChanged), with PositionSaid false: where it is now is
// not known from that alone. A device with no player gives an empty one.
func (a *Adapter) Song(device dbus.ObjectPath) PlayerTrack {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.songs[device]
	if !ok {
		return PlayerTrack{Device: device}
	}
	t.PositionSaid = false
	return t
}

// Songs is every device's song as read when the adapter was opened, or as changed since, each with
// its position as read then: for a listener on TrackChanged to start from.
func (a *Adapter) Songs() []PlayerTrack {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]PlayerTrack, 0, len(a.songs))
	for _, t := range a.songs {
		out = append(out, t)
	}
	return out
}

// songLen is the most runes of a title, artist or album kept, as the Home Assistant sensors keep.
const songLen = 255

// songText is a phone's title, artist or album as it may be shown: the phone is not trusted, so
// newlines, direction overrides and other characters that are not printable are dropped, and the rest
// is cut to songLen runes.
func songText(v dbus.Variant) string {
	s, _ := v.Value().(string)
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
	if r := []rune(s); len(r) > songLen {
		s = string(r[:songLen])
	}
	return strings.TrimSpace(s)
}
