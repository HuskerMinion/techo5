// Package streaming makes the device a speaker other apps play to: AirPlay, from an iPhone, iPad or
// Mac (shairport-sync), and Spotify Connect, from the Spotify app (librespot). Each is a switch, off on
// a new device, in Home Assistant, on the settings screen and on the setup page.
//
// Both programs are found on the network by avahi, which runs only while one of them is on; the
// daemon's own announcements (ESPHome, Sendspin) go on beside it. Each program hands the daemon raw
// audio on its standard output, which plays as a received track, as a phone over Bluetooth does: a
// voice turn ducks or pauses it, an alarm sounds over it, and whatever is started last has the
// speaker. Each is restarted if it stops, after a pause that grows while it keeps stopping.
//
// A pause, a play and a skip on the device reach an AirPlay sender over DACP, its remote control
// (dacp.go), or under AirPlay 2 through shairport-sync's own (askShairport), so the phone pauses with
// the speaker and the track stays paused on the screen: until half an hour after the phone ends its
// session, if it does not play again (airplayKeptFor). A pause on the phone shows there too. Spotify
// Connect has no such way back, nor has a classic AirPlay sender whose session names none: a pause on
// the device stops its track, and the phone plays on to a speaker that drops what it sends until it
// goes quiet.
//
// Where the image carries it, AirPlay is AirPlay 2 (airplay.go), which an iPhone can group with other speakers;
// otherwise, or when it will not start, it is the classic receiver, which plays on its own.
//
// AirPlay has been tried with an iPhone on a Show: playing, pausing and skipping from either end, and
// stopping. AirPlay 2 from an iPhone (Apple Music) on an Echo Dot 2nd gen: pause, play and next from
// Home Assistant reach the phone through shairport-sync's D-Bus remote control; previous, and senders
// other than Apple Music, not yet. Spotify Connect has been tried on a Show as well.
package streaming

import (
	"context"
	"log/slog"
	"os"
	"sync"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rootonly"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

func init() {
	if Here {
		component.Register(component.Network, Get(), component.Order(80))
		media.ReceiverControl(home.AirPlayName, airplayRemote.control)
		media.TellPending(home.AirPlayName, airplayPending)
		media.StopOnPause(home.SpotifyName)
	}
}

// Where the programs are in the image (tools/linux/packages-rootfs.txt, build-librespot.sh,
// build-shairport-sync.sh). The classic AirPlay receiver is Alpine's; the AirPlay 2 one, and nqptp, the clock
// it needs, are built here, and an image may not carry them.
var (
	avahiPath      = "/usr/sbin/avahi-daemon"
	shairportPath  = "/usr/bin/shairport-sync"
	shairport2Path = "/usr/local/bin/techo5-shairport-sync"
	nqptpPath      = "/usr/local/bin/techo5-nqptp"
	librespotPath  = "/usr/local/bin/techo5-librespot"
)

// runDir holds what the programs are given: their configuration, and the pipes for what they say.
const runDir = "/run/techo5-streaming"

type Feature struct {
	airplay, spotify *esphome.Switch
	airplay2         *esphome.Switch // where the image carries AirPlay 2 (Has2)
	airplayVolume    *esphome.Switch // AirPlay sets the volume (airplayvolume.go)

	mu      sync.Mutex
	running context.CancelFunc // what runs for the switches as they were last settled
	done    chan struct{}      // closed once what running stops has stopped
	wanted  wanted             // the switches and Spotify's choices, as last settled
	wake    chan struct{}

	// Changed fires when a switch changes; listeners must not block.
	Changed hook.Hook[struct{}]
}

var shared = build()

func Get() *Feature { return shared }

func build() *Feature {
	f := &Feature{wake: make(chan struct{}, 1)}
	f.airplay = &esphome.Switch{
		Base:      esphome.Base{ObjectID: "airplay", Name: "AirPlay", Icon: "mdi:apple-airplay", Category: esphome.CategoryConfig},
		OnCommand: f.SetAirPlay,
	}
	f.spotify = &esphome.Switch{
		Base:      esphome.Base{ObjectID: "spotify_connect", Name: "Spotify Connect", Icon: "mdi:spotify", Category: esphome.CategoryConfig},
		OnCommand: f.SetSpotify,
	}
	f.airplay2 = &esphome.Switch{
		Base:      esphome.Base{ObjectID: "airplay_2", Name: "AirPlay 2", Icon: "mdi:speaker-multiple", Category: esphome.CategoryConfig},
		OnCommand: f.SetAirPlay2,
	}
	f.airplayVolume = &esphome.Switch{
		Base:      esphome.Base{ObjectID: "airplay_sets_volume", Name: "AirPlay sets the volume", Icon: "mdi:volume-source", Category: esphome.CategoryConfig},
		OnCommand: f.SetAirPlaySetsVolume,
	}
	return f
}

func (f *Feature) Name() string { return "streaming" }

// Entities are the switches; AirPlay 2's only where the image carries it, since elsewhere it could only
// ever be on and do nothing. AirPlay sets the volume follows AirPlay.
func (f *Feature) Entities() []esphome.Entity {
	if Has2() {
		return []esphome.Entity{f.airplay, f.airplay2, f.airplayVolume, f.spotify}
	}
	return []esphome.Entity{f.airplay, f.airplayVolume, f.spotify}
}

// Has2 is whether this image carries AirPlay 2: its receiver and nqptp. Whether it runs is up to the
// AirPlay 2 switch, and to the loopback and /dev/shm being there (airplay2Missing).
func Has2() bool {
	for _, p := range []string{shairport2Path, nqptpPath} {
		if _, err := os.Stat(p); err != nil {
			return false
		}
	}
	return true
}

func (f *Feature) Restore(c config.Config) {
	f.airplay.Set(c.Streaming.AirPlay)
	f.airplay2.Set(!c.Streaming.AirPlayClassic)
	f.airplayVolume.Set(c.Streaming.AirPlaySetsVolume)
	f.spotify.Set(c.Streaming.Spotify)
}

// SetAirPlay and SetSpotify are the switches, from Home Assistant, the screen or the setup page.
func (f *Feature) SetAirPlay(on bool) { f.set(f.airplay, on, config.Set().Streaming().AirPlay) }
func (f *Feature) SetSpotify(on bool) { f.set(f.spotify, on, config.Set().Streaming().Spotify) }

// SetAirPlay2 is the AirPlay 2 switch: off keeps AirPlay to the classic receiver, which plays on its own
// rather than in a group. AirPlay starts again on the one chosen.
func (f *Feature) SetAirPlay2(on bool) {
	f.set(f.airplay2, on, func(on bool) error { return config.Set().Streaming().AirPlayClassic(!on) })
}

// SetAirPlaySetsVolume is the AirPlay sets the volume switch. It changes shairport-sync's configuration,
// which it reads once as it starts, so the receivers start again, as for the other switches (settle).
func (f *Feature) SetAirPlaySetsVolume(on bool) {
	f.set(f.airplayVolume, on, config.Set().Streaming().AirPlaySetsVolume)
}

// SetSpotifyChoices saves Spotify Connect's quality, in kbit/s, and whether it evens out the loudness
// between songs, from the setup page. librespot takes them as it starts, so it starts again with them
// (settle), as for the switches.
func (f *Feature) SetSpotifyChoices(kbps int, normalize bool) error {
	if err := config.Set().Streaming().SpotifyBitrate(kbps); err != nil {
		return err
	}
	if err := config.Set().Streaming().SpotifyNormalize(normalize); err != nil {
		return err
	}
	slog.Info("setting changed", "setting", "spotify", "bitrate", kbps, "normalize", normalize)
	select {
	case f.wake <- struct{}{}:
	default:
	}
	return nil
}

func (f *Feature) set(s *esphome.Switch, on bool, save func(bool) error) {
	if err := save(on); err != nil {
		slog.Error("saving a setting failed", "setting", s.ObjectID, "err", err)
		s.Set(!on)
		return
	}
	s.Set(on)
	slog.Info("setting changed", "setting", s.ObjectID, "using", on)
	f.Changed.Emit(struct{}{})
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// Installed is whether this image carries what the switches start: an older image, or one built
// without them, offers the switches but cannot keep them.
func Installed() (airplay, spotify bool) {
	have := func(p string) bool { _, err := os.Stat(p); return err == nil }
	return have(avahiPath) && (have(shairportPath) || have(shairport2Path) && have(nqptpPath)),
		have(avahiPath) && have(librespotPath)
}

// Run keeps what runs matching the switches.
func (f *Feature) Run(ctx context.Context) error {
	// A daemon that stopped with AirPlay 2's senders let in (airplay2_door.go) left them so: they are let
	// in again only while its receiver runs.
	airplay2Door(false)
	defer f.stop()
	for {
		f.settle(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-f.wake:
		}
	}
}

// wanted is what settle last started the receivers for. Spotify's quality and normalization are in it:
// librespot takes them as it starts, so a change starts it again, as a switch does.
type wanted struct {
	airplay, spotify, airplayClassic, airplaySetsVolume bool
	spotifyKbps                                         int
	spotifyNormalize                                    bool
}

// settle starts or stops the receivers, and avahi with them, to match the switches. Any change stops
// everything and starts again what is wanted: the switches are seldom touched, and one start keeps the
// order (avahi first) simple.
func (f *Feature) settle(parent context.Context) {
	c := config.Get().Streaming
	want := wanted{c.AirPlay, c.Spotify, c.AirPlayClassic, c.AirPlaySetsVolume, c.SpotifyKbps(), c.SpotifyNormalize}
	f.mu.Lock()
	same := want == f.wanted && (f.running != nil || (!want.airplay && !want.spotify))
	f.mu.Unlock()
	if same {
		return
	}
	f.stop()
	if !want.spotify {
		forgetSpotify()
	}
	if !want.airplay && !want.spotify {
		f.mu.Lock()
		f.wanted = want
		f.mu.Unlock()
		slog.Info("streaming: off")
		return
	}
	haveAirPlay, haveSpotify := Installed()
	if want.airplay && !haveAirPlay {
		slog.Error("streaming: AirPlay is on, but this image does not carry shairport-sync and avahi")
	}
	if want.spotify && !haveSpotify {
		slog.Error("streaming: Spotify Connect is on, but this image does not carry librespot and avahi")
	}
	runAirPlay, runSpotify := want.airplay && haveAirPlay, want.spotify && haveSpotify
	ctx, cancel := context.WithCancel(parent)
	f.mu.Lock()
	f.running, f.wanted = cancel, want
	f.mu.Unlock()
	if !runAirPlay && !runSpotify {
		return
	}
	// The receivers' configuration and the pipes their events come back on, which the daemon reads and
	// writes as root: the folder has to be root's own, not a link or a folder another user made at the
	// name while /run was writable by anyone (an older initramfs mounted it so).
	if !rootonly.MkdirAll(runDir, 0o755) {
		slog.Error("streaming: its run folder is missing, or is not root's; the receivers are not started", "dir", runDir)
		return
	}
	name := config.Get().Device.Name
	done := make(chan struct{})
	f.mu.Lock()
	f.done = done
	f.mu.Unlock()
	safe.Go("streaming", func() {
		defer close(done)
		runGroup(ctx, name, runAirPlay, runSpotify)
	})
	slog.Info("streaming: on", "airplay", runAirPlay, "spotify", runSpotify, "name", name)
}

// stop ends whatever runs and waits for it to be gone, so a new avahi never starts beside one still
// on its way out.
func (f *Feature) stop() {
	f.mu.Lock()
	cancel, done := f.running, f.done
	f.running, f.done = nil, nil
	f.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}
