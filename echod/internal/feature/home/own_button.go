package home

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// Starting the device's own radio without a screen.
//
// A station kept on the device is a name and a stream, played by the device with nothing else
// involved — which is the whole point of it, and which the Dot could not use: starting one happened
// from the radio page, the radio page is a screen, and the Dot has no screen. The device that most
// needs radio without Home Assistant was the one device that could not have it.
//
// So: OwnToggle, which the action button calls (own_button_dot.go). It plays the first station kept
// here, or the one playing before, and stops what is playing if something already is.

// OwnToggle starts the device's own radio, or stops what is playing. It reports what it did, for a
// caller that wants to say so.
func (f *Feature) OwnToggle() (started bool) {
	// ScreenState, not Playing: music Music Assistant carries over Sendspin is not this player's own
	// stream, and a press over it has to stop it rather than start the radio on top.
	if playing, paused := media.Get().ScreenState(); playing || paused {
		slog.Info("home: stopping what is playing")
		media.Get().StopByUser()
		return false
	}
	return f.PlayOwn(f.nextOwn())
}

// PlayOwn starts a station kept on the device by name, whatever the radio page is set to show. It is
// the way in for anything that is not the radio page: the action button, and the setup page's own
// play buttons.
func (f *Feature) PlayOwn(name string) bool {
	if name == "" {
		return false
	}
	if !f.playOwn(name, nil) {
		slog.Warn("home: no station of that name is kept on this device", "station", name)
		return false
	}
	f.Changed.Emit(struct{}{})
	f.pokeMeta()
	return true
}

// PlayStream plays a stream this device was handed directly — the setup page's play buttons, which
// carry whatever is typed in the row rather than what was last saved, and a station the voice
// assistant found in Radio Browser. Typing an address and hearing
// it is how somebody finds out they typed it wrong, which is the whole use of the button.
func (f *Feature) PlayStream(name, url string) bool { return f.playStream(name, url, nil) }

// playStream is PlayStream; with gen, only while the station's generation still is *gen (play).
func (f *Feature) playStream(name, url string, gen *uint64) bool {
	if !playableURL(url) {
		// Not the address: one typed wrong can hold a login where nothing finds it.
		slog.Warn("home: that is not a stream address", "station", name)
		return false
	}
	f.mu.Lock()
	if gen != nil && f.stationGen != *gen {
		f.mu.Unlock()
		return false
	}
	f.chosen, f.listed, f.listedAt = name, "", time.Time{}
	f.askStation(name)
	f.playingOwn(name, url)
	f.mu.Unlock()
	slog.Info("home: playing a station from the setup page", "station", name)
	playURL(url)
	f.Changed.Emit(struct{}{})
	f.pokeMeta()
	return true
}

// PlayStreamChecked is PlayStream for the voice assistant: it waits, up to within, for the stream to
// make a sound, and says why when it does not, so the assistant never says a station is playing when
// nothing is.
func (f *Feature) PlayStreamChecked(name, url string, within time.Duration) error {
	if !playableURL(url) {
		return fmt.Errorf("%s has no stream address this device can play", name)
	}
	f.mu.Lock()
	f.chosen, f.listed, f.listedAt = name, "", time.Time{}
	f.askStation(name)
	f.playingOwn(name, url)
	f.mu.Unlock()
	slog.Info("home: playing a station, checked", "station", name)
	f.Changed.Emit(struct{}{})
	err := playURLChecked(url, within)
	if err != nil {
		f.mu.Lock()
		if f.chosen == name {
			f.chosen = ""
		}
		// Nothing of it plays: its name does not stay on what plays, and its end is not put back.
		if f.ownURL == url {
			f.urlName, f.ownURL = "", ""
		}
		if f.asked == name {
			f.forgetStation()
		}
		f.mu.Unlock()
	}
	f.Changed.Emit(struct{}{})
	f.pokeMeta()
	return err
}

// StreamOf is the stream address of a station on the list shown, when the device plays it itself
// (its own stations, and the lists from Radio Browser on a device without Home Assistant); false for
// one Home Assistant plays.
func (f *Feature) StreamOf(name string) (string, bool) {
	for _, s := range OwnStations() {
		if s.Name == name {
			return s.URL, true
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range []*radioList{&f.lists.local, &f.lists.popular} {
		for _, s := range l.stations {
			if s.Name == name && s.URL != "" {
				return s.URL, true
			}
		}
	}
	return "", false
}

// NowPlaying is what the device is playing and whether it is playing anything, for a page that would
// otherwise be a remote control with no display.
func (f *Feature) NowPlaying() (station string, playing bool) {
	on, paused := media.Get().Playing()
	f.mu.Lock()
	defer f.mu.Unlock()
	name := f.urlName
	if name == "" {
		name = f.chosen
	}
	if name == "" {
		name = f.asked
	}
	return name, on || paused
}

// nextOwn is which station a press starts: the one this device played last, if it is still kept
// here, and otherwise the first in the list. Somebody with one station gets that one; somebody with
// several gets the one they were listening to.
func (f *Feature) nextOwn() string {
	stations := OwnStations()
	if len(stations) == 0 {
		return ""
	}
	f.mu.Lock()
	last := f.asked
	f.mu.Unlock()
	for _, s := range stations {
		if s.Name == last {
			return last
		}
	}
	return stations[0].Name
}

// playURL starts a stream the device plays itself (media's PlayURL); a variable for the tests.
var playURL = func(url string) { media.Get().PlayURL(url) }

// playURLChecked is media's PlayURLChecked; a variable for the tests.
var playURLChecked = func(url string, within time.Duration) error { return media.Get().PlayURLChecked(url, within) }
