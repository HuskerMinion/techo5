//go:build linux

package btaudio

import (
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// A speaker the device plays to has buttons of its own (#1128). Its Play, Pause and skips reach the media
// player the device registers with bluetoothd (bluez.OfferPlayer, playerAsked). The other AVRCP
// passthrough keys it sends (Vol+, Vol-), and all of them where no player could be registered, bluetoothd
// turns into key presses on a virtual uinput node named "<speaker> (AVRCP)": while a speaker is the
// output, that one node is read here. Either way they do what the device's own buttons and Home
// Assistant's media player do. The volume goes through media.Adjust, so the speaker's level
// follows as for any change of the device's volume (speakervol.go). Nothing is written to the flash
// beyond what a volume button writes.

// Linux key codes BlueZ's AVRCP uinput node sends.
const (
	keyPlayPause   = 164
	keyVolumeDown  = 114
	keyVolumeUp    = 115
	keyNextSong    = 163
	keyPreviousSng = 165
	keyPlayCD      = 200
	keyPauseCD     = 201
	keyPlay        = 207
	keyPause       = 119
)

// volumeEvery is the least time between two volume steps from a speaker's buttons (about 5 a second).
const volumeEvery = 200 * time.Millisecond

type avrcpAction int

const (
	avrcpNone avrcpAction = iota
	avrcpVolUp
	avrcpVolDown
	avrcpToggle
	avrcpPlay
	avrcpPause
	avrcpNext
	avrcpPrev
)

// avrcpActionFor is what a key event on the AVRCP node asks for. Only a press acts, apart from a
// volume key's repeat while it is held; a release and a repeat of anything else do nothing.
func avrcpActionFor(ev input.Event) avrcpAction {
	if ev.Type != input.EvKey || (ev.Value != 1 && ev.Value != 2) {
		return avrcpNone
	}
	switch ev.Code {
	case keyVolumeUp:
		return avrcpVolUp
	case keyVolumeDown:
		return avrcpVolDown
	}
	if ev.Value != 1 {
		return avrcpNone
	}
	switch ev.Code {
	case keyPlayPause:
		return avrcpToggle
	case keyPlay, keyPlayCD:
		return avrcpPlay
	case keyPause, keyPauseCD:
		return avrcpPause
	case keyNextSong:
		return avrcpNext
	case keyPreviousSng:
		return avrcpPrev
	}
	return avrcpNone
}

// avrcpLimit says whether a volume action at now is let through, at most one in volumeEvery. last is
// the time of the one let through before.
func avrcpLimit(a avrcpAction, now time.Time, last *time.Time) bool {
	if a != avrcpVolUp && a != avrcpVolDown {
		return true
	}
	if !last.IsZero() && now.Sub(*last) < volumeEvery {
		return false
	}
	*last = now
	return true
}

// playGrace is how long after a speaker's node is opened its Play stays only that: some speakers send one
// by themselves as they connect, which must not pause what is already playing.
const playGrace = 5 * time.Second

// avrcpPlayKey is what a speaker's Play asks for. A speaker with one Play/Pause button may send Play for
// every press, not going by what the device says it plays (playback): so while something plays, Play is
// Pause. Not on a speaker that has sent a Pause of its own, which has
// both, nor just after it connected.
func avrcpPlayKey(playing, hasPause bool, open time.Duration) avrcpAction {
	if playing && !hasPause && open >= playGrace {
		return avrcpPause
	}
	return avrcpPlay
}

// keySource is an open AVRCP node; a test stands in for it.
type keySource interface {
	Read() (input.Event, error)
	Close() error
}

// Variables for the tests.
var (
	findAVRCP = func(name, address string) string { return input.AVRCPNode("/sys", "/dev", name, address) }
	openAVRCP = func(path string) (keySource, error) { return input.Open(path) }
	doAVRCP   = performAVRCP
	// avrcpPlaying is whether something is playing now, here or through a remote (Music Assistant).
	avrcpPlaying = func() bool {
		m := media.Get()
		here, herePaused := m.Playing()
		remote, remotePaused := m.RemotePlaying()
		return (here && !herePaused) || (remote && !remotePaused)
	}
	// avrcpRetry is the wait before a node is opened again when it failed sooner than this.
	avrcpRetry = 5 * time.Second
)

// performAVRCP does what a speaker's key asks of the device, through the calls its own buttons and
// Home Assistant use.
func performAVRCP(a avrcpAction) {
	m := media.Get()
	switch a {
	case avrcpVolUp:
		m.Adjust(1)
	case avrcpVolDown:
		m.Adjust(-1)
	case avrcpToggle:
		m.Transport(media.TransportToggle)
	case avrcpPlay:
		m.Transport(media.TransportPlay)
	case avrcpPause:
		m.Transport(media.TransportPause)
	case avrcpNext, avrcpPrev:
		// Only where there is a track to skip to (a remote's, a phone's): not a skip of nothing.
		if !m.SkipReaches() {
			return
		}
		if a == avrcpNext {
			m.Transport(media.TransportNext)
		} else {
			m.Transport(media.TransportPrevious)
		}
	}
}

// avrcpReader reads the AVRCP node of the speaker that is the output, if any.
type avrcpReader struct {
	mu   sync.Mutex
	addr string
	src  keySource
	// out is the speaker the stream plays to, with or without its node, and opened when it became that
	// or its node was opened, whichever is later. hasPause is whether it has sent a Pause since
	// (avrcpPlayKey).
	out      string
	opened   time.Time
	hasPause bool
}

// means is what a from the speaker asks for, going by what plays now.
func (r *avrcpReader) means(a avrcpAction) avrcpAction {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch a {
	case avrcpPause:
		r.hasPause = true
	case avrcpPlay:
		if r.opened.IsZero() {
			return avrcpPlay // the stream has only just opened: the speaker's own Play as it connects
		}
		return avrcpPlayKey(avrcpPlaying(), r.hasPause, time.Since(r.opened))
	}
	return a
}

// playback is what the device's player says it does: whether something plays, while a speaker is the
// output (out), and otherwise stopped, so a phone or a car connected to the device sees no player at work.
func playback(out, playing bool) string {
	switch {
	case !out:
		return bluez.PlaybackStopped
	case playing:
		return bluez.PlaybackPlaying
	}
	return bluez.PlaybackPaused
}

// playerActions is what each control asked of the device's player does. Stop is Pause, so that a Play
// after it goes on.
var playerActions = map[string]avrcpAction{
	"Play": avrcpPlay, "Pause": avrcpPause, "PlayPause": avrcpToggle, "Stop": avrcpPause,
	"Next": avrcpNext, "Previous": avrcpPrev,
}

// playerAsked acts on a control asked of the device's player: a speaker's own button. Not while no
// speaker is the output, when it is a phone or a car asking.
func (f *Feature) playerAsked(method string) {
	f.mu.Lock()
	out := f.stream != nil
	f.mu.Unlock()
	a, ok := playerActions[method]
	if !ok || !out {
		return
	}
	safe.Go("bluetooth speaker button", func() {
		a := f.keys.means(a)
		slog.Info("bluetooth: a speaker's own button", "asks", method, "pauses", a == avrcpPause)
		doAVRCP(a)
	})
}

// avrcpFor is called at each look with the speaker the stream plays to, nil for none: it stops
// reading a node that is no longer the output's, and finds and opens the node of the one that is
// (BlueZ makes it a moment after the connect, so a look that finds none tries again at the next).
func (f *Feature) avrcpFor(d *bluez.Device) {
	r := &f.keys
	r.mu.Lock()
	defer r.mu.Unlock()
	if d == nil || (r.src != nil && !strings.EqualFold(r.addr, d.Address)) {
		if r.src != nil {
			_ = r.src.Close()
			r.src, r.addr = nil, ""
		}
		if d == nil {
			r.out, r.opened, r.hasPause = "", time.Time{}, false
			return
		}
	}
	if !strings.EqualFold(r.out, d.Address) {
		r.out, r.opened, r.hasPause = d.Address, time.Now(), false
	}
	if r.src != nil {
		return
	}
	path := findAVRCP(d.Name, d.Address)
	if path == "" {
		return
	}
	src, err := openAVRCP(path)
	if err != nil {
		slog.Debug("bluetooth: opening a speaker's key node", "path", path, "err", err)
		return
	}
	r.src, r.addr = src, d.Address
	r.opened, r.hasPause = time.Now(), false
	slog.Info("bluetooth: reading the speaker's own buttons", "device", displayName(*d), "node", path)
	safe.Go("bluetooth speaker keys", func() { f.readKeys(src) })
}

// readKeys acts on the keys src reports until it fails (the node gone, or closed here), then lets go
// of it so the next look finds the node again.
func (f *Feature) readKeys(src keySource) {
	var last time.Time
	opened := time.Now()
	for {
		ev, err := src.Read()
		if err != nil {
			break
		}
		a := avrcpActionFor(ev)
		if a == avrcpNone || !avrcpLimit(a, time.Now(), &last) {
			continue
		}
		a = f.keys.means(a)
		slog.Info("bluetooth: a speaker's own button", "key", ev.Code, "value", ev.Value, "pauses", a == avrcpPause)
		doAVRCP(a)
	}
	_ = src.Close()
	if time.Since(opened) < avrcpRetry {
		time.Sleep(avrcpRetry) // a node that fails at once is not opened and logged again at once
	}
	f.keys.mu.Lock()
	if f.keys.src == src {
		f.keys.src, f.keys.addr = nil, ""
	}
	f.keys.mu.Unlock()
	f.wake()
}
