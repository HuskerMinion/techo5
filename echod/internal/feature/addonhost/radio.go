package addonhost

import (
	"slices"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The device's built-in radio (radio1): bridges serve.Radio to home.Get() and media.Get() on
// devices that have a Radio page (Shows and Spot). A Dot has no Radio page, so startRadio is not
// called there and every radio.* op answers unavailable.
//
// Everything reported through radio.status and radio.state, and everything radio.stop may stop, is
// strictly the built-in radio: never a followed room's player, never a carried Music Assistant
// stream, and never Bluetooth, AirPlay, Spotify, DLNA, add-on audio or plain Home Assistant media.
// home.Get().Radio() overlays those onto its Now/Title/Artist fields for the Now Playing screen,
// so deviceRadio gates on builtInActive() before reading them.

// radioBackend is the slice of home and media that deviceRadio reads and drives: a small interface
// so tests can cover source mapping, not_found, stop gating and status filtering without touching
// the package globals.
type radioBackend interface {
	radio() home.Radio
	play(station string)
	stop()
	following() bool
	carried() bool
	live() bool
	playing() (playing, paused bool)
	claiming() bool
	listen(onChange func())
}

type realRadioBackend struct{}

func (realRadioBackend) radio() home.Radio     { return home.Get().Radio() }
func (realRadioBackend) play(station string)   { home.Get().Play(station) }
func (realRadioBackend) stop()                 { home.Get().Stop() }
func (realRadioBackend) following() bool       { return home.Following() }
func (realRadioBackend) carried() bool         { return media.Get().Carried() }
func (realRadioBackend) live() bool            { return media.Get().Live() }
func (realRadioBackend) playing() (bool, bool) { return media.Get().Playing() }
func (realRadioBackend) claiming() bool        { return home.Get().StationClaiming() }
func (realRadioBackend) listen(onChange func()) {
	home.Get().Changed.Listen(func(struct{}) { onChange() })
	media.Get().OnNowPlaying.Listen(func(struct{}) { onChange() })
}

type deviceRadio struct {
	b radioBackend
}

// builtInActive reports whether what the device is playing (or starting to play) is a station from
// its built-in radio rather than another room, a carried stream, or non-radio audio.
func (r *deviceRadio) builtInActive() bool {
	if r.b.following() || r.b.carried() {
		return false
	}
	return r.b.live() || r.b.claiming()
}

// radioSourceName maps home.Radio.Source (the Radio page's active source list) to radio1's source
// vocabulary ("favorite", "saved", "nearby"). Radio Browser's "popular" worldwide list shares
// "nearby" with "local" because radio1 has three sources and Radio() serves one active list at a
// time.
func radioSourceName(src string) string {
	switch src {
	case config.RadioFavorites:
		return addonapi.RadioSourceFavorite
	case config.RadioOwn:
		return addonapi.RadioSourceSaved
	case config.RadioLocal, config.RadioPopular:
		return addonapi.RadioSourceNearby
	default:
		return addonapi.RadioSourceNearby
	}
}

// RadioList returns the stations currently on the device's Radio page, tagged with the active
// list's source.
func (r *deviceRadio) RadioList() []addonapi.RadioStation {
	hr := r.b.radio()
	src := radioSourceName(hr.Source)
	out := make([]addonapi.RadioStation, len(hr.Stations))
	for i, name := range hr.Stations {
		out[i] = addonapi.RadioStation{Name: name, Source: src}
	}
	return out
}

// RadioPlay plays a station from the device's Radio page, refusing any name not on that list with
// CodeNotFound so an add-on cannot invent arbitrary station names or URLs.
func (r *deviceRadio) RadioPlay(station string) error {
	hr := r.b.radio()
	if !slices.Contains(hr.Stations, station) {
		return addonapi.Errorf(addonapi.CodeNotFound, "no station named %q on this device's radio list", station)
	}
	r.b.play(station)
	return nil
}

// RadioStop stops the built-in radio, refusing when no built-in radio station is playing so an
// add-on granted radio.control cannot stop Bluetooth, AirPlay, Spotify, Music Assistant or another
// add-on's media.
func (r *deviceRadio) RadioStop() error {
	if !r.builtInActive() {
		return addonapi.Errorf(addonapi.CodeBadRequest, "no built-in radio station is playing")
	}
	r.b.stop()
	return nil
}

// RadioStatus returns what the built-in radio is doing now, or the zero RadioState when nothing of
// the built-in radio is playing. When not live (only claiming), it returns only the chosen station
// so overlaid metadata from other audio sources cannot leak through home.Get().Radio().
func (r *deviceRadio) RadioStatus() addonapi.RadioState {
	if r.b.following() || r.b.carried() {
		return addonapi.RadioState{}
	}
	live := r.b.live()
	if !live {
		if !r.b.claiming() {
			return addonapi.RadioState{}
		}
		return addonapi.RadioState{Station: r.b.radio().Chosen}
	}
	hr := r.b.radio()
	ownPlaying, _ := r.b.playing()
	station := hr.Now
	if station == "" {
		station = hr.Chosen
	}
	return addonapi.RadioState{
		Playing: ownPlaying,
		Station: station,
		Title:   hr.Title,
		Artist:  hr.Artist,
		Live:    true,
	}
}

// startRadio connects the server to the device's built-in radio and listens for changes so
// radio.state stays in step. Called only on devices with a screen (Shows and Spot).
func (h *Host) startRadio() {
	h.startRadioWith(realRadioBackend{})
}

func (h *Host) startRadioWith(b radioBackend) {
	h.srv.SetRadio(&deviceRadio{b: b})
	b.listen(h.srv.RadioChanged)
}

// HasRadioControl reports whether running add-on id was granted radio.control: used by the
// display's faceKeepsRadio hook so a chosen home face stays over Now Playing while a built-in
// radio station plays.
func (h *Host) HasRadioControl(id string) bool {
	g, ok := h.srv.Grant(id)
	return ok && g.Has(addonapi.CapRadioControl)
}
