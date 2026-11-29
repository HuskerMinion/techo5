//go:build linux

package btaudio

import (
	"log/slog"
	"slices"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// A phone playing here names its song over AVRCP where it does (bluez.PlayerTrack), and the song
// goes to Now Playing and Home Assistant's now-playing sensors as an AirPlay sender's does
// (media.Player.SetReceivedTrack), with how far into it the phone is where it gives a length
// (media.SetPosition). A phone that names nothing is shown by its own name, as before. Cover art is
// not read: a phone sends it only over a separate OBEX connection, which this device does not run.

// phoneSong is a phone's song as followed here.
type phoneSong struct {
	title, artist, album string
	pos                  media.Position // Dur zero for a song with no length said
}

func (s phoneSong) named(o phoneSong) bool {
	return s.title == o.title && s.artist == o.artist && s.album == o.album
}

// songNow is the clock songs are followed on; a variable for the tests.
var songNow = time.Now

// receivingNow is the received track loaded, songShown puts a phone's song with the track item, and
// songPosition says how far into it the phone is; variables for the tests.
var (
	receivingNow = func() string { return media.Get().Receiving() }
	songShown    = func(item string, s phoneSong) { media.Get().SetReceivedTrack(item, s.title, s.artist, s.album) }
	songPosition = func(s, before phoneSong) {
		switch {
		case s.title != "" && s.pos.Dur > 0:
			media.SetPosition(s.pos)
		case before.title != "":
			// Only the phone's own position: another source's is left as it is.
			if _, ok := media.TrackPosition(before.title); ok {
				media.ClearPosition()
			}
		}
	}
)

// nextSong is where t leaves the song before: how far into it the phone is, at now. A position said
// is taken as it is, a new song starts at the top, and otherwise the song runs on from where it
// was, at the speed it was going, and on at the speed its status says from here.
func nextSong(before phoneSong, t bluez.PlayerTrack, now time.Time) phoneSong {
	s := phoneSong{title: t.Title, artist: t.Artist, album: t.Album}
	var at time.Duration
	switch {
	case t.PositionSaid:
		at = t.Position
	case !s.named(before):
	default:
		at = before.pos.Now(now)
	}
	rate := 0.0
	if t.Status == "playing" {
		rate = 1
	}
	s.pos = media.Position{Title: t.Title, At: now, Pos: at, Dur: t.Duration, Rate: rate}
	return s
}

// followTrack hands t on to be followed on a goroutine of its own, as followPlayer does a status:
// it is heard on the BlueZ signal goroutine, and a new song tells Home Assistant. A change still
// waiting for the same phone gives way to t.
func (f *Feature) followTrack(t bluez.PlayerTrack) {
	f.songMu.Lock()
	f.songQueue = slices.DeleteFunc(f.songQueue, func(w bluez.PlayerTrack) bool { return w.Device == t.Device })
	f.songQueue = append(f.songQueue, t)
	if f.songFollowing {
		f.songMu.Unlock()
		return
	}
	f.songFollowing = true
	f.songMu.Unlock()
	safe.Go("bluetooth follow a song", f.followSongs)
}

// followSongs follows what is waiting until nothing is; one that panics is let go of, as in follow.
func (f *Feature) followSongs() {
	for {
		f.songMu.Lock()
		if len(f.songQueue) == 0 {
			f.songFollowing = false
			f.songMu.Unlock()
			return
		}
		t := f.songQueue[0]
		f.songQueue = f.songQueue[1:]
		f.songMu.Unlock()
		func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("recovered from a panic", "in", "bluetooth follow a song", "panic", r)
				}
			}()
			f.songChanged(t, f.itemOf(t.Device))
		}()
	}
}

// itemOf is the received track the phone at device plays under, empty when it is not known.
func (f *Feature) itemOf(device dbus.ObjectPath) string {
	f.mu.Lock()
	a := f.adapter
	f.mu.Unlock()
	if a == nil {
		return ""
	}
	for _, d := range a.Devices() {
		if d.Path == device {
			return media.BluetoothPrefix + displayName(d)
		}
	}
	return ""
}

// songChanged keeps the phone's song, and shows it if the phone's track, item, is the one playing
// here; a phone that does not have the speaker has its song shown when it takes it (showSong).
func (f *Feature) songChanged(t bluez.PlayerTrack, item string) {
	f.songMu.Lock()
	if f.songs == nil {
		f.songs = map[dbus.ObjectPath]phoneSong{}
	}
	before := f.songs[t.Device]
	s := nextSong(before, t, songNow())
	f.songs[t.Device] = s
	f.songMu.Unlock()
	if item == "" || receivingNow() != item {
		return
	}
	if !s.named(before) {
		songShown(item, s)
	}
	songPosition(s, before)
}

// showSong puts the phone's song with its track as it takes the speaker, the song as its player
// says it now, so one from before it last went is not shown for a phone that names nothing.
func (f *Feature) showSong(a *bluez.Adapter, d bluez.Device, item string) {
	t := a.Song(d.Path)
	f.songMu.Lock()
	if f.songs == nil {
		f.songs = map[dbus.ObjectPath]phoneSong{}
	}
	s := nextSong(f.songs[d.Path], t, songNow())
	f.songs[d.Path] = s
	f.songMu.Unlock()
	songShown(item, s)
	songPosition(s, phoneSong{})
}
