package main

import (
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The fake daemon's built-in radio (radio1): a small fixed station list covering favorite, saved
// and nearby so an add-on author can try radio.list, radio.play, radio.stop, radio.status and
// radio.state without a device. Omitted on -family dot, where every radio.* op answers unavailable.

func defaultFakeStations() []addonapi.RadioStation {
	return []addonapi.RadioStation{
		{Name: "KEXP 90.3", Source: addonapi.RadioSourceFavorite},
		{Name: "BBC Radio 6 Music", Source: addonapi.RadioSourceFavorite},
		{Name: "SomaFM Groove Salad", Source: addonapi.RadioSourceSaved},
		{Name: "KCRW 89.9", Source: addonapi.RadioSourceNearby},
	}
}

type fakeRadio struct {
	d *fake
}

func (r fakeRadio) RadioList() []addonapi.RadioStation {
	r.d.mu.Lock()
	defer r.d.mu.Unlock()
	return slices.Clone(r.d.radioStations)
}

func (r fakeRadio) RadioPlay(station string) error {
	r.d.mu.Lock()
	found := slices.ContainsFunc(r.d.radioStations, func(s addonapi.RadioStation) bool { return s.Name == station })
	if found {
		r.d.radio = addonapi.RadioState{
			Playing: true,
			Station: station,
			Title:   "Live Broadcast",
			Artist:  station,
			Live:    true,
		}
	}
	r.d.mu.Unlock()
	if !found {
		return addonapi.Errorf(addonapi.CodeNotFound, "no station named %q on this device's radio list", station)
	}
	r.d.say("plays radio station %q", station)
	return nil
}

func (r fakeRadio) RadioStop() error {
	r.d.mu.Lock()
	active := r.d.radio.Playing || r.d.radio.Live
	if active {
		r.d.radio = addonapi.RadioState{}
	}
	r.d.mu.Unlock()
	if !active {
		return addonapi.Errorf(addonapi.CodeBadRequest, "no built-in radio station is playing")
	}
	r.d.say("stops the built-in radio")
	return nil
}

func (r fakeRadio) RadioStatus() addonapi.RadioState {
	r.d.mu.Lock()
	defer r.d.mu.Unlock()
	return r.d.radio
}

// radioKeys is the keyboard's radio command: simulates changing the built-in radio on the device so
// an add-on receives radio.state events.
func (d *fake) radioKeys(rest string) {
	if d.family == "dot" {
		d.say("a dot has no built-in radio")
		return
	}
	verb, arg, _ := strings.Cut(rest, " ")
	arg = strings.TrimSpace(arg)
	switch verb {
	case "list":
		for _, st := range (fakeRadio{d: d}).RadioList() {
			d.say("radio station: %s (%s)", st.Name, st.Source)
		}
	case "play":
		if arg == "" {
			d.say("radio play takes a station name (type radio list)")
			return
		}
		if err := (fakeRadio{d: d}).RadioPlay(arg); err != nil {
			d.say("radio play: %v", err)
			return
		}
		d.srv.RadioChanged()
	case "stop":
		d.mu.Lock()
		d.radio = addonapi.RadioState{}
		d.mu.Unlock()
		d.srv.RadioChanged()
		d.say("the built-in radio is stopped")
	case "pause", "resume":
		d.mu.Lock()
		live := d.radio.Live
		if live {
			d.radio.Playing = verb == "resume"
		}
		d.mu.Unlock()
		if !live {
			d.say("no built-in radio station is playing")
			return
		}
		d.srv.RadioChanged()
		d.say("the built-in radio is %s", map[bool]string{true: "playing", false: "paused"}[verb == "resume"])
	case "title", "artist":
		d.mu.Lock()
		live := d.radio.Live
		if live {
			if verb == "title" {
				d.radio.Title = arg
			} else {
				d.radio.Artist = arg
			}
		}
		d.mu.Unlock()
		if !live {
			d.say("no built-in radio station is playing")
			return
		}
		d.srv.RadioChanged()
		d.say("the built-in radio's %s is now %q", verb, arg)
	default:
		d.say("radio takes list, play NAME, stop, pause, resume, title TEXT or artist TEXT")
	}
}
