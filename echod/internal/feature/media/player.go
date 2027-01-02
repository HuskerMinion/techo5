// Package media is the speaker as Home Assistant sees it: one media_player entity carrying the
// level, the mute and what is playing, plus the playback behind it.
//
// A turn takes the speaker away from a track and gives it back, so music through the middle of a
// conversation is heard by neither the room nor the microphones.
package media

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	neturl "net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/noise"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/service"
)

func init() {
	// Supervised for its loop, the night volume (night.go): a fault there should not end it for good.
	component.Register(component.Device, Get(), component.Order(25),
		component.Supervise(service.Restart(time.Second, time.Minute)))
}

// VolumeSteps runs 0..30, the range Android gives STREAM_MUSIC and the one the vendor's volume
// curves are indexed by, so a step here is a step there. Home Assistant works in 0..1.
const VolumeSteps = speaker.VolumeSteps

// volumeFlash is how long the ring shows the level after a change.
const volumeFlash = 2 * time.Second

// stoppedFor is how long a stopped track stays paused before it is ended.
const stoppedFor = 30 * time.Minute

// Audio output options shown in Home Assistant.
const (
	outputAutomatic = "Automatic"
	outputSpeaker   = "Internal speaker"
	outputHeadphone = "Headphones / AUX"
	outputBoth      = "Speaker and headphones"
	outputLineIn    = "Internal speaker, jack is line in"
)

type Player struct {
	mp     *esphome.MediaPlayer
	vol    *esphome.Number
	jack   *esphome.BinarySensor
	output *esphome.Select
	stream *Stream

	// nextTrack and previousTrack are a skip from Home Assistant, which has no media command for one
	// (skip_buttons.go).
	nextTrack, previousTrack *esphome.Button

	// resampling is how voice is stretched to the playback rate. A reply arrives at the pipeline's
	// rate and the speaker runs at the codec's, so something has to bridge them and which filter does
	// it is audible.
	resampling *esphome.Select
	onTurn     *esphome.Select
	duck       *esphome.Number

	// asp is the driver's tuning: on applies it, off sends the signal as it came.
	asp *esphome.Switch
	// stereo plays athena's two internal speakers in stereo; there only on a board that can.
	stereo       *esphome.Switch
	bass, treble *esphome.Number
	gain         *esphome.Number
	gainApply    func(int) error
	gainMu       sync.Mutex
	quiet        *esphome.Select
	quietStart   *esphome.Select
	quietEnd     *esphome.Select

	// night is the night volume, the most quiet hours play at (night.go).
	night *esphome.Number

	// voiceVol and callVol are the assistant's voice and a call's audio, as steps from the volume (lanes.go).
	voiceVol, callVol *esphome.Number

	// nearMiss ducks a playing track for a few seconds after a wake word that nearly fired, so the
	// next try is heard; see feature/detect/nearmiss.go.
	nearMiss *esphome.Switch

	// haSounds is the Home Assistant satellites' recorded sounds for muting and a finished timer, or
	// TECHO5's own notes (hardware/speaker/clips.go).
	haSounds *esphome.Switch
	// louder is the Louder speech switch (Louder, #304).
	louder *esphome.Switch
	// clearer is the Clearer speech switch (speaker.Player.SetClearerSpeech, techo5-dot#25).
	clearer *esphome.Switch
	// top is the Louder top volume switch (speaker.Player.SetLouderTop, #304), nil where no tuning
	// this build plays has a lift for it.
	top *esphome.Switch
	// jackSleep is the Headphone jack sleeps when idle switch (speaker.Player.SetJackSleep, #537), nil
	// where the build has no jack.
	jackSleep *esphome.Switch

	// sleep stops what is playing after a while, the way a clock radio does.
	sleep *sleeper

	// layers are sounds the device makes on its own, for as long as they are left set. More than one,
	// because a bed with a texture over it — crickets under wind — is worth having and the native API
	// has no entity that holds more than one value.
	layers []*esphome.Select

	// speaking is set while a reply or an announcement is sounding, which Home Assistant is told is
	// playing: its mapper has no case for announcing and raises on it.
	speaking atomic.Bool
	// announced is the last announcement sent to the media player (announce), for a stop meant for it alone.
	announced atomic.Pointer[speaker.Claim]

	// over is the sound playing over the music rather than instead of it — a camera's own stream — the
	// requests waiting for one, and what became of the last few of them. See overlay.go.
	overSeq  atomic.Uint64
	overMu   sync.Mutex
	over     *overSound
	overAsks []overAsk
	overDone map[OverToken]OverState

	// addon is the track an audio.play add-on says it plays (addon.go), nil when none does.
	addon atomic.Pointer[addonTrack]

	// remote is the speaker lent to something this player did not start, and who is holding it now.
	remote claim

	// remoteLast is whether the last thing the room heard came from a remote. A paused stream ends, so
	// the mark comes off while the track is still the remote's to resume: this is what sends a play back
	// to it rather than to a stream this player is not playing.
	remoteLast atomic.Bool

	// remoteState is what the server says the stream it is sending is doing: playing, paused or
	// stopped. It is the only account of whether a carried stream is paused, because the audio never
	// passes through this player.
	remoteState atomic.Value  // string
	remoteGen   atomic.Uint64 // counts RemoteState, so a pause's timeout knows whether it still stands
	haFwdAt     atomic.Int64  // when a Home Assistant play or pause was last passed on to a remote (fromHA)

	// held is a remote's track paused from here, kept for the screen. Music Assistant does not pause a
	// Sendspin stream: it ends it and clears the track, so without this the page went back to the clock
	// the moment somebody paused, with no play button to come back with.
	held atomic.Value // heldTrack

	// extTrack is what a remote says it is playing: a phone over Bluetooth, or Music Assistant over
	// Sendspin. The stream is the remote's business; this is only what to call it.
	extTrack atomic.Value // remoteTrack

	// recvTrack is what a receiver this device runs says it is playing (feature/streaming: AirPlay,
	// Spotify Connect), for the screen, with the name of the track it belongs to.
	recvTrack atomic.Value // receivedTrack

	// nextTitle is what the next play_media is to be named, and when (title.go); nil for nothing.
	nextTitle atomic.Pointer[pendingTitle]

	// lastExt is the last track a remote named, kept when it stops naming one: Music Assistant clears
	// the track just before it says it stopped, so what was playing has to come from here. Only just
	// before: a name kept longer is whatever played hours ago, and a stream that never named its track
	// would be held and shown as that.
	lastExt atomic.Value // lastTrack

	// stoppedAt counts stops, so the timer that ends a stopped track knows whether a later stop or a
	// play has come since.
	stoppedAt atomic.Uint64

	// stops counts definite stops of the music in this room (StopCount): the Stop buttons, Home
	// Assistant's stop, and a server that has stayed stopped. Unlike stoppedAt a play does not move
	// it, and neither does a gap while a track is switched.
	stops atomic.Uint64

	// settleGen counts the plays asked for here (a play or toggle, anything that starts a track), so a
	// server's "stopped" that is still settling (RemoteState) is not counted once somebody has since
	// asked for music: the server may be slow to say "playing".
	settleGen atomic.Uint64

	// toSender carries what is passed on to a received track's sender, one at a time and in order: a
	// pause and the play straight after it must reach the phone that way round (tellSender). Only the
	// latest play or pause, and the latest skip, wait behind the one under way (senderQueue).
	toSender senderQueue

	// step is the level, written by the buttons, Home Assistant, the setup page, Music Assistant,
	// Spotify and the night volume alike.
	step atomic.Int32
	// muted is Home Assistant's mute: the speaker is silent whatever the level.
	muted atomic.Bool
	// alarmStep is the level the speaker is held at for an alarm's music (HoldVolume), plus one; 0
	// for none.
	alarmStep atomic.Int32
	// nightMu keeps one night volume change at a time (night.go).
	nightMu sync.Mutex

	// OnVolume fires with the new step whenever the level is changed on purpose — a button, a swipe,
	// Home Assistant — so a screen can show it. A restore is silent, as it is on the ring.
	OnVolume hook.Hook[int]

	// OnLevel fires with the new step whenever the level is applied, for any reason: a restore and
	// night volume too, which OnVolume leaves out. It is for what keeps its own copy of the level, such
	// as the Spotify app's slider.
	OnLevel hook.Hook[int]

	// OnMute fires with the new state whenever the speaker is muted or unmuted, by anyone: Home
	// Assistant, a button that brings a muted speaker back, or a Music Assistant command. It is for
	// what keeps its own copy, as OnLevel is.
	OnMute hook.Hook[bool]

	// OnPlay fires with the URL whenever a track (not an announcement) is started, so a screen can
	// find out what it is.
	OnPlay hook.Hook[string]

	// OnResumeRemote fires when play is asked for on a remote's track that was paused from here and
	// has since been let go. The remote has to be asked some other way than over its own connection -
	// Music Assistant ignores a play from the player it ended - and what knows how lives elsewhere.
	OnResumeRemote hook.Hook[struct{}]

	// OnTakeOver fires when this player starts a track of its own while a remote still holds the
	// speaker: the room is going its own way, and the remote's stream to it has to end rather than wait
	// behind the new one. What that means is not this player's to decide - a room playing along with a
	// house has to leave the group before anything is stopped, or the stop takes the house with it - so
	// it is a hook, like OnResumeRemote.
	OnTakeOver hook.Hook[struct{}]

	// OnStop fires when the track is stopped here (Stop: the screen, Home Assistant, the sleep timer), so
	// what would otherwise pick something up again once the speaker is free knows somebody stopped it.
	OnStop hook.Hook[struct{}]

	// OnTransport fires when a track's own controls are asked for — the screen's buttons, or Home
	// Assistant — so that whoever is playing the track hears. It is not an instruction to this player:
	// see Transport.
	OnTransport hook.Hook[Transport]

	// OnEnd fires when a track stops of its own accord, with the URL that ended. A track that was
	// stopped or replaced does not fire: the difference is the whole use of it, since a radio stream
	// that ends by itself has been dropped and one that was stopped was stopped by somebody.
	OnEnd hook.Hook[string]

	// OnUnplayable fires with the URL of a stream Play started that the device cannot decode, when
	// there is no music library set up to hand it to and nothing else was asked for since. Such a
	// stream does not fire OnEnd, so without this the radio would go quiet with nothing said (#649).
	OnUnplayable hook.Hook[string]

	// OnSong fires with the StreamTitle a station playing on the device sends in its stream, each time it
	// sends a different one (icy.go): what it says it plays now, as it says it.
	OnSong hook.Hook[string]

	// OnNowPlaying fires whenever what the room is playing, or the name of it, may have changed: a track
	// starting, pausing or ending, a receiver's or a remote's song, a held track let go. It says only
	// that something may have, not what, and fires for much that changes nothing - an announcement too
	// - so a listener works out for itself whether anything did, on the far side of a channel.
	OnNowPlaying hook.Hook[struct{}]

	// OnNamedEnd fires once for each track started with a title (PlayNamed, and a named play_media)
	// when it stops being the one loaded, saying how: what a program that started its own track (an
	// add-on) is told about it, without being told what came next. Listeners must not block, and must not
	// call back into the player: it runs on whatever stopped or replaced the track.
	OnNamedEnd hook.Hook[NamedEnd]

	// OnReceiverPlays fires with a received track's name when its sender, having paused on its own,
	// is heard playing again without saying so (senderPlaysAgain). Listeners must not block: it runs
	// on the goroutine reading the sender's audio.
	OnReceiverPlays hook.Hook[string]
}

var (
	once   sync.Once
	shared *Player
)

func Get() *Player {
	once.Do(func() { shared = build() })
	return shared
}

func build() *Player {
	p := &Player{
		sleep: newSleeper(),
		mp: &esphome.MediaPlayer{
			Base: esphome.Base{ObjectID: "speaker", Name: "Speaker", Icon: "mdi:speaker"},
			Features: esphome.MediaPlayerFeatureVolumeSet |
				esphome.MediaPlayerFeatureVolumeStep |
				esphome.MediaPlayerFeatureVolumeMute |
				esphome.MediaPlayerFeaturePlayMedia |
				esphome.MediaPlayerFeaturePlay |
				esphome.MediaPlayerFeaturePause |
				esphome.MediaPlayerFeatureStop |
				esphome.MediaPlayerFeatureBrowseMedia |
				esphome.MediaPlayerFeatureAnnounce,
			SupportsPause:    true,
			SupportedFormats: Formats,
		},
		// Master volume as a number slider on the main device's Controls card: Home Assistant hides a
		// media_player's volume slider while it is idle, whereas this slider is always reachable and stays
		// in step with buttons, swipes, Night volume and every media source.
		vol: &esphome.Number{
			Base: esphome.Base{ObjectID: "volume", Name: "Volume", Icon: "mdi:volume-high"},
			Min:  0, Max: VolumeSteps, Step: 1,
			Mode: esphome.NumberSlider,
		},
		jack: &esphome.BinarySensor{
			Base: esphome.Base{
				ObjectID: "headphones",
				Name:     "Headphones",
				Icon:     "mdi:headphones",
				Category: esphome.CategoryDiagnostic,
			},
			DeviceClass: "plug",
		},
		output: &esphome.Select{
			Base: esphome.Base{
				ObjectID: "audio_output",
				Name:     "Audio output",
				Icon:     "mdi:speaker-multiple",
				Category: esphome.CategoryConfig,
			},
			Options: OutputChoices(),
		},
		resampling: &esphome.Select{
			Base: esphome.Base{
				ObjectID: "voice_resampling",
				Name:     "Voice resampling",
				Icon:     "mdi:sine-wave",
				Category: esphome.CategoryConfig,
			},
		},
		onTurn: &esphome.Select{
			Base: esphome.Base{
				ObjectID: "media_on_turn",
				Name:     "Music during a turn",
				Icon:     "mdi:music-note-eighth",
				Category: esphome.CategoryConfig,
			},
		},
		duck: &esphome.Number{
			Base: esphome.Base{
				ObjectID: "media_duck_level",
				Name:     "Music ducking",
				Icon:     "mdi:volume-medium",
				Category: esphome.CategoryConfig,
			},
			Min: -40, Max: -3, Step: 1, Unit: "dB",
			Mode: esphome.NumberBox,
		},
		asp: &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "speaker_eq",
				Name:     "Speaker EQ",
				Icon:     "mdi:equalizer",
				Category: esphome.CategoryConfig,
			},
		},
		stereo: &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "speaker_stereo",
				Name:     "Stereo speakers",
				Icon:     "mdi:speaker-multiple",
				Category: esphome.CategoryConfig,
			},
		},
		bass: &esphome.Number{
			Base: esphome.Base{
				ObjectID: "bass",
				Name:     "Bass",
				Icon:     "mdi:tune-vertical",
				Category: esphome.CategoryConfig,
			},
			Min: -asp.ToneRange, Max: asp.ToneRange, Step: 1, Unit: "dB",
			Mode: esphome.NumberBox,
		},
		treble: &esphome.Number{
			Base: esphome.Base{
				ObjectID: "treble",
				Name:     "Treble",
				Icon:     "mdi:tune-vertical",
				Category: esphome.CategoryConfig,
			},
			Min: -asp.ToneRange, Max: asp.ToneRange, Step: 1, Unit: "dB",
			Mode: esphome.NumberBox,
		},
		haSounds: &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "home_assistant_sounds",
				Name:     "Home Assistant sounds for muting and timers",
				Icon:     "mdi:home-sound-in",
				Category: esphome.CategoryConfig,
			},
		},
		louder: &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "louder_speech",
				Name:     "Louder speech",
				Icon:     "mdi:account-voice",
				Category: esphome.CategoryConfig,
			},
		},
		clearer: &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "clearer_speech",
				Name:     "Clearer speech",
				Icon:     "mdi:account-voice",
				Category: esphome.CategoryConfig,
			},
		},
		nearMiss: &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "duck_on_near_miss",
				Name:     "Duck after a near miss",
				Icon:     "mdi:volume-low",
				Category: esphome.CategoryConfig,
			},
		},
	}
	p.quiet, p.quietStart, p.quietEnd = newQuiet(p)
	p.night = newNight()
	p.voiceVol = newLaneOffset("voice_volume", "Voice volume", "mdi:account-voice")
	p.callVol = newLaneOffset("call_volume", "Call volume", "mdi:phone-in-talk")
	p.layers = noiseLayers()
	// Built wherever the amplifier may be (GainPossible), not only where the mixer has already said
	// so: the card may not be up yet as this builds, and the saved gain is restored then all the same,
	// for the speaker to write once it is sure. Whether it is there is asked again where it is shown.
	if speaker.GainPossible() {
		p.gain = &esphome.Number{
			Base: esphome.Base{ObjectID: "speaker_gain", Name: "Speaker gain",
				Icon: "mdi:volume-plus", Category: esphome.CategoryConfig,
				DeviceID: component.DevicePlayback},
			Min: 0, Max: config.SpeakerGainMax, Step: 1, Unit: "dB", Mode: esphome.NumberBox,
		}
		p.gainApply = speaker.Get().SetSpeakerGain
		p.gain.OnCommand = p.commandSpeakerGain
	}
	if speaker.LouderTopPossible() {
		p.top = &esphome.Switch{
			Base: esphome.Base{ObjectID: "louder_top_volume", Name: "Louder top volume",
				Icon: "mdi:volume-high", Category: esphome.CategoryConfig,
				DeviceID: component.DevicePlayback},
		}
		p.top.OnCommand = p.SetLouderTop
	}
	if speaker.JackSleepPossible() {
		p.jackSleep = &esphome.Switch{
			Base: esphome.Base{ObjectID: "headphone_jack_sleep", Name: "Headphone jack sleeps when idle",
				Icon: "mdi:power-sleep", Category: esphome.CategoryConfig,
				DeviceID: component.DevicePlayback},
		}
		p.jackSleep.OnCommand = p.SetJackSleep
	}

	// The player itself stays on the device: it is what people reach for. These are how it behaves.
	bases := []*esphome.Base{&p.resampling.Base, &p.onTurn.Base, &p.duck.Base, &p.jack.Base, &p.asp.Base,
		&p.bass.Base, &p.treble.Base, &p.quiet.Base, &p.quietStart.Base, &p.quietEnd.Base, &p.night.Base, &p.voiceVol.Base, &p.callVol.Base, &p.nearMiss.Base, &p.haSounds.Base, &p.louder.Base, &p.clearer.Base}
	if speaker.HasJack {
		bases = append(bases, &p.output.Base)
	}
	for _, sel := range p.layers {
		bases = append(bases, &sel.Base)
	}
	for _, b := range bases {
		b.DeviceID = component.DevicePlayback
	}

	p.mp.OnCommand = p.command
	p.vol.OnCommand = func(v float32) { p.Set(int(math.Round(float64(v)))) }
	p.output.OnCommand = func(v string) {
		var mode config.OutputMode

		switch v {
		case outputAutomatic:
			mode = config.OutputModeAuto
		case outputSpeaker:
			mode = config.OutputModeSpeaker
		case outputHeadphone:
			mode = config.OutputModeHeadphone
		case outputBoth:
			if !speaker.HasBoth {
				return
			}
			mode = config.OutputModeBoth
		case outputLineIn:
			if !speaker.HasLineIn {
				return
			}
			mode = config.OutputModeLineIn
		default:
			return
		}

		if err := config.Set().Speaker().OutputMode(mode); err != nil {
			slog.Error("saving the audio output setting failed", "err", err)
			p.output.Set(p.output.Get())
			return
		}
		// Switching waits out the codec (over a second), and Home Assistant's commands are carried
		// out one at a time: done here, it would hold up every other one. What is applied is what is
		// saved by then, so quick changes in a row end on the last.
		safe.Go("audio output", func() {
			// Already on the speaker, the choice changes nothing, so it writes the path again (#142);
			// coming from the jack, the switch has just written it.
			again := mode == config.OutputModeSpeaker && speaker.HasJack && speaker.Get().Output() == speaker.OutputSpeaker
			p.applyOutputMode(config.Get().Speaker.OutputMode)
			if again {
				speaker.Get().Reopen()
			}
		})
	}
	p.output.Set(automatic())
	component.Bind(p.resampling, speaker.Resamplings(), speaker.Get().SetResampling,
		config.Set().Speaker().Resampling)

	// The speaker settles this: a device whose tuning would not load stays off however it is set. What
	// is saved is what was asked, not what it managed — a device that cannot tune today may be able to
	// tomorrow, when its coefficients arrive or a release learns its tuning, and writing the settled
	// false back would leave it untuned forever with nobody having chosen that.
	p.asp.OnCommand = p.SetSpeakerEQ

	p.stereo.OnCommand = p.SetStereo

	// Nothing to apply: the stream reads the setting when a turn begins, so changing it takes effect on
	// the next one rather than in the middle of this one.
	component.Bind(p.onTurn, onTurns(), func(v config.OnTurn) config.OnTurn { return v },
		config.Set().Media().OnTurn)

	// Not saved and not restored: it is a sound somebody asked for, and a device that came back from an
	// update hissing in a dark room would be a fault as far as anyone in it is concerned.
	for _, sel := range p.layers {
		sel.OnCommand = func(chosen string) {
			if chosen != noiseOff && !noise.Has(chosen) {
				slog.Warn("unknown option", "setting", sel.ObjectID, "value", chosen)
				return
			}

			sel.Set(chosen)
			p.sound()
		}
	}

	p.haSounds.OnCommand = p.SetHASounds
	p.louder.OnCommand = p.SetLouderSpeech
	p.clearer.OnCommand = p.SetClearerSpeech
	p.night.OnCommand = func(v float32) { p.SetNightVolume(int(v)) }
	p.voiceVol.OnCommand = func(v float32) { p.SetVoiceOffset(int(v)) }
	p.callVol.OnCommand = func(v float32) { p.SetCallOffset(int(v)) }

	p.nearMiss.OnCommand = func(v bool) {
		p.nearMiss.Set(v)
		if err := config.Set().Media().DuckOnNearMiss(v); err != nil {
			slog.Error("saving a setting failed", "setting", p.nearMiss.ObjectID, "err", err)
		}
		slog.Info("setting changed", "setting", p.nearMiss.ObjectID, "using", v)
	}

	p.duck.OnCommand = func(v float32) {
		p.duck.Set(v)
		if err := config.Set().Media().DuckDB(int(v)); err != nil {
			slog.Error("saving the ducking level failed", "err", err)
		}
	}
	// The tone control is mostly the tuning's own stage, so what it is set to is kept whether or not the
	// tuning is on: a device that cannot tune today still remembers what somebody asked for.
	p.bass.OnCommand = func(v float32) { p.SetBass(float64(v)) }
	p.treble.OnCommand = func(v float32) { p.SetTreble(float64(v)) }
	p.stream = NewStream(speaker.Sound(), speaker.Get(), p.refresh, p.OnEnd.Emit)
	p.stream.sung = p.OnSong.Emit
	p.stream.senderPlays = p.senderPlaysAgain
	p.stream.namedEnd = func(t *Title, how End) { p.OnNamedEnd.Emit(NamedEnd{Title: t, How: how}) }
	p.stream.handOff = p.handOff

	// Volume acts on every tap and on every repeat, so a held button ramps.
	buttons.Get().Events.Listen(func(e buttons.Event) {
		if e.Kind == buttons.Hold {
			return
		}
		switch e.Name {
		case buttons.VolumeUp, buttons.VolumeDown:
			// A ring takes the press. Somebody reaching for a volume button over a ringing alarm
			// wants it to stop, not to be one step quieter — and on a Show or a Spot there is no
			// other button to reach for, so this is the only stop that works with no screen and no
			// microphone. The level is left where it was, so the press costs nothing but the ring.
			if ring.Offered() {
				ring.Accept()
				return
			}
			if ring.Silence() {
				return
			}
		}
		if e.Kind == buttons.Repeat {
			// Both volume keys held together (to end an add-on's screen hold, or on a reset) would otherwise
			// fight each other five times a second.
			up, _ := buttons.Get().Pressed(buttons.VolumeUp)
			down, _ := buttons.Get().Pressed(buttons.VolumeDown)
			if up && down {
				return
			}
		}
		if endRepeat(e, p.Volume()) {
			return
		}
		switch e.Name {
		case buttons.VolumeUp:
			p.Adjust(1)
		case buttons.VolumeDown:
			p.Adjust(-1)
		}
	})

	spk := speaker.Get()
	spk.OnJack.Listen(func(out speaker.Output) { p.jack.Set(out == speaker.OutputHeadphone) })
	p.jack.Set(speaker.DetectOutput() == speaker.OutputHeadphone)

	p.mp.SetState(esphome.MediaPlayerIdle)
	for _, sel := range p.layers {
		sel.Set(noiseOff)
	}
	// What the player asks Home Assistant to convert to changes only while nothing is connected
	// (component.Between): the setup page reconnects when a reply player is chosen or cleared.
	component.Between.Listen(func(struct{}) { p.describeFormats(config.Get()) })
	p.buildSkipButtons()
	return p
}

// describeFormats puts on the player the formats for where replies play now (FormatsFor). A device
// that cannot hear has no replies to send anywhere, and keeps its own. Only where no connection can
// be reading them: Restore, before anything serves, and component.Between.
func (p *Player) describeFormats(c config.Config) {
	p.mp.SupportedFormats = FormatsFor(layout.HasMicrophone() && c.Brain.RepliesElsewhere())
}

func (p *Player) Name() string { return "media player" }

// SetHASounds chooses the Home Assistant satellites' sounds for muting and timers, or TECHO5's own.
func (p *Player) SetHASounds(on bool) {
	if err := config.Set().Speaker().ClassicSounds(!on); err != nil {
		slog.Error("saving a setting failed", "setting", p.haSounds.ObjectID, "err", err)
		return
	}
	p.haSounds.Set(on)
	slog.Info("setting changed", "setting", p.haSounds.ObjectID, "using", on)
}

// SetClearerSpeech turns Clearer speech on or off, from Home Assistant.
func (p *Player) SetClearerSpeech(on bool) {
	if err := config.Set().Speaker().ClearerSpeech(on); err != nil {
		slog.Error("saving a setting failed", "setting", p.clearer.ObjectID, "err", err)
		return
	}
	speaker.Get().SetClearerSpeech(on)
	p.clearer.Set(on)
	slog.Info("setting changed", "setting", p.clearer.ObjectID, "using", on)
}

// SetLouderTop turns Louder top volume on or off, from Home Assistant or the setup page.
func (p *Player) SetLouderTop(on bool) {
	if p.top == nil {
		return
	}
	if err := config.Set().Speaker().LouderTop(on); err != nil {
		slog.Error("saving a setting failed", "setting", p.top.ObjectID, "err", err)
		return
	}
	speaker.Get().SetLouderTop(on)
	p.top.Set(on)
	slog.Info("setting changed", "setting", p.top.ObjectID, "using", on)
}

// SetJackSleep turns the headphone jack's idle sleep on or off, from Home Assistant or the setup page.
func (p *Player) SetJackSleep(on bool) {
	if p.jackSleep == nil {
		return
	}
	if err := config.Set().Speaker().JackSleep(on); err != nil {
		slog.Error("saving a setting failed", "setting", p.jackSleep.ObjectID, "err", err)
		return
	}
	speaker.Get().SetJackSleep(on)
	p.jackSleep.Set(on)
	slog.Info("setting changed", "setting", p.jackSleep.ObjectID, "using", on)
}

// JackSleepAvailable is whether the headphone jack sleep switch is put up on this build.
func (p *Player) JackSleepAvailable() bool { return p.jackSleep != nil }

// JackSleep is whether the headphone jack sleeps when idle.
func (p *Player) JackSleep() bool { return p.jackSleep != nil && p.jackSleep.Get() }

// LouderTopAvailable is whether the Louder top volume switch is put up on this build.
func (p *Player) LouderTopAvailable() bool { return p.top != nil }

// LouderTop is whether Louder top volume is on.
func (p *Player) LouderTop() bool { return p.top != nil && p.top.Get() }

// SetLouderSpeech turns Louder speech on or off, from Home Assistant, the setup page or the screen.
func (p *Player) SetLouderSpeech(on bool) {
	if err := config.Set().Speaker().LouderSpeech(on); err != nil {
		slog.Error("saving a setting failed", "setting", p.louder.ObjectID, "err", err)
		return
	}
	p.louder.Set(on)
	slog.Info("setting changed", "setting", p.louder.ObjectID, "using", on)
}

func (p *Player) Entities() []esphome.Entity {
	out := []esphome.Entity{p.mp, p.vol, p.jack, p.resampling, p.onTurn, p.duck, p.asp,
		p.quiet, p.quietStart, p.quietEnd, p.night, p.voiceVol, p.callVol, p.nearMiss, p.haSounds, p.louder, p.clearer, p.sleep.sel,
		p.nextTrack, p.previousTrack}
	// Not where a jack has no switch to read (the Echo Plus 2nd gen): it would say empty for good.
	if !speaker.HasJackDetect() {
		out = slices.DeleteFunc(out, func(e esphome.Entity) bool { return e == esphome.Entity(p.jack) })
	}
	if !p.EQAvailable() {
		out = slices.DeleteFunc(out, func(e esphome.Entity) bool {
			return e == esphome.Entity(p.asp) || e == esphome.Entity(p.clearer)
		})
	}
	if p.ToneAvailable() {
		out = append(out, p.bass, p.treble)
	}
	// Asked as the entities are listed (once, as the API starts): the mixer if it opens by then,
	// which leaves out a board that turned out not to have the amplifier, or still may have it.
	if p.gain != nil && (speaker.GainAvailable() || speaker.GainPossible()) {
		out = append(out, p.gain)
	}
	if p.jackSleep != nil {
		out = append(out, p.jackSleep)
	}
	if p.top != nil {
		out = append(out, p.top)
	}
	if speaker.HasJack {
		out = append(out, p.output)
	}
	if speaker.Get().CanStereo() {
		out = append(out, p.stereo)
	}
	for _, sel := range p.layers {
		out = append(out, sel)
	}
	return out
}

// OutputChoices are the Audio output choices, as Home Assistant lists them; Output is the one in force,
// and SetOutput chooses one, as Home Assistant does. Only on a device with a jack (speaker.HasJack).
func OutputChoices() []string {
	choices := []string{outputSpeaker, outputHeadphone}
	if speaker.HasJackDetect() {
		choices = slices.Insert(choices, 0, outputAutomatic)
	}
	if speaker.HasBoth {
		choices = append(choices, outputBoth)
	}
	if speaker.HasLineIn {
		choices = append(choices, outputLineIn)
	}
	return choices
}

// automatic is what the automatic mode is shown as: the speaker, which it is, where the jack cannot tell that
// something is in it.
func automatic() string {
	if speaker.HasJackDetect() {
		return outputAutomatic
	}
	return outputSpeaker
}

func (p *Player) Output() string          { return p.output.Get() }
func (p *Player) SetOutput(choice string) { p.output.OnCommand(choice) }

// QuietChoices are the Quiet hours choices, as Home Assistant lists them, Off first and Custom last, and
// SetQuiet chooses one, as Home Assistant does.
func (p *Player) QuietChoices() []string { return p.quiet.Options }
func (p *Player) SetQuiet(choice string) { p.quiet.OnCommand(choice) }

// applyOutputMode routes playback and publishes the selected option on devices with a jack.
func (p *Player) applyOutputMode(mode config.OutputMode) {
	if !speaker.HasJack {
		return
	}

	switch mode {
	case config.OutputModeSpeaker:
		speaker.Get().SetOutputMode(speaker.OutputModeSpeaker)
		p.output.Set(outputSpeaker)

	case config.OutputModeHeadphone:
		speaker.Get().SetOutputMode(speaker.OutputModeHeadphone)
		p.output.Set(outputHeadphone)

	case config.OutputModeBoth:
		if !speaker.HasBoth {
			speaker.Get().SetOutputMode(speaker.OutputModeAuto)
			p.output.Set(automatic())
			return
		}
		speaker.Get().SetOutputMode(speaker.OutputModeBoth)
		p.output.Set(outputBoth)

	case config.OutputModeLineIn:
		if !speaker.HasLineIn {
			speaker.Get().SetOutputMode(speaker.OutputModeAuto)
			p.output.Set(automatic())
			return
		}
		speaker.Get().SetOutputMode(speaker.OutputModeLineIn)
		p.output.Set(outputLineIn)

	default:
		speaker.Get().SetOutputMode(speaker.OutputModeAuto)
		p.output.Set(automatic())
	}
}

// Restore puts the volume back where it was, without flashing the arc: nothing happened, the device
// is starting where it left off.
func (p *Player) Restore(c config.Config) {
	p.describeFormats(c)
	p.applyOutputMode(c.Speaker.OutputMode)
	if speaker.HasJack {
		slog.Info("restored", "what", p.output.ObjectID, "using", p.output.Get())
	}

	p.apply(c.Speaker.Volume, false)
	slog.Info("restored", "what", "volume", "step", c.Speaker.Volume, "of", VolumeSteps)

	component.Restore(p.resampling, c.Speaker.Resampling, speaker.Get().SetResampling)

	component.Restore(p.onTurn, c.Media.OnTurn, func(v config.OnTurn) config.OnTurn { return v })

	p.nearMiss.Set(c.Media.DuckOnNearMiss)
	slog.Info("restored", "what", p.nearMiss.ObjectID, "using", c.Media.DuckOnNearMiss)
	p.haSounds.Set(!c.Speaker.ClassicSounds)
	slog.Info("restored", "what", p.haSounds.ObjectID, "using", !c.Speaker.ClassicSounds)
	p.louder.Set(c.Speaker.LouderSpeech)
	p.clearer.Set(c.Speaker.ClearerSpeech)
	speaker.Get().SetClearerSpeech(c.Speaker.ClearerSpeech)
	slog.Info("restored", "what", p.clearer.ObjectID, "using", c.Speaker.ClearerSpeech)
	if p.top != nil {
		p.top.Set(c.Speaker.LouderTop)
		speaker.Get().SetLouderTop(c.Speaker.LouderTop)
		slog.Info("restored", "what", p.top.ObjectID, "using", c.Speaker.LouderTop)
	}
	if p.jackSleep != nil {
		p.jackSleep.Set(c.Speaker.JackSleep)
		speaker.Get().SetJackSleep(c.Speaker.JackSleep)
		slog.Info("restored", "what", p.jackSleep.ObjectID, "using", c.Speaker.JackSleep)
	}

	p.duck.Set(float32(c.Media.DuckDB))
	slog.Info("restored", "what", p.duck.ObjectID, "using", c.Media.DuckDB)

	want := c.Speaker.ASPWanted()
	// Before or after the tuning makes no difference to the amplifier: SetASP only switches the
	// tuning in the write loop, and nothing else writes the amplifier's gain control.
	if p.gain != nil {
		db := max(0, min(c.Speaker.GainDB, config.SpeakerGainMax))
		if err := p.gainApply(db); err != nil {
			slog.Error("restoring speaker gain failed", "err", err)
		} else {
			p.gain.Set(float32(db))
			slog.Info("restored", "what", p.gain.ObjectID, "using", db)
		}
	}
	settled := speaker.Get().SetASP(want)
	p.asp.Set(settled)
	slog.Info("restored", "what", p.asp.ObjectID, "using", settled, "asked", want)
	p.stereo.Set(speaker.Get().SetStereo(c.Speaker.Stereo))

	p.showQuiet()
	slog.Info("restored", "what", p.quiet.ObjectID, "using", c.Speaker.QuietHours)
	p.night.Set(float32(c.Speaker.NightVolume))
	p.voiceVol.Set(float32(c.Speaker.VoiceOffset))
	p.callVol.Set(float32(c.Speaker.CallOffset))
	p.pushLanes()
	slog.Info("restored", "what", p.night.ObjectID, "using", c.Speaker.NightVolume, "daytime", c.Speaker.DayVolume)
	p.bass.Set(float32(c.Speaker.Bass))
	p.treble.Set(float32(c.Speaker.Treble))
	p.applyTone()
	slog.Info("restored", "what", "tone", "bass", c.Speaker.Bass, "treble", c.Speaker.Treble)
}

// EQAvailable is whether Speaker EQ and Clearer speech are offered: not on the Echo Plus 2nd gen, which has no
// tuning yet, nor on the Smart Clock Essential, whose own EQ is always on, so neither would do a thing.
func (p *Player) EQAvailable() bool {
	return speaker.DriverTuning || layout.Board != "lidar" && !layout.Iris()
}

// SpeakerEQ is whether Speaker EQ is asked for, in force or not (asp.OnCommand).
func (p *Player) SpeakerEQ() bool { return config.Get().Speaker.ASPWanted() }

// SetSpeakerEQ turns Speaker EQ on or off, from Home Assistant's switch or the setup page.
func (p *Player) SetSpeakerEQ(want bool) {
	settled := speaker.Get().SetASP(want)
	p.asp.Set(settled)
	if err := config.Set().Speaker().ASP(want); err != nil {
		slog.Error("saving a setting failed", "setting", p.asp.ObjectID, "err", err)
	}
	slog.Info("setting changed", "setting", p.asp.ObjectID, "using", settled, "asked", want)
}

// ToneAvailable is whether Bass and Treble are put up at all: they are left out on a board where they
// would do nothing (speaker.ToneAvailable).
func (p *Player) ToneAvailable() bool { return speaker.ToneAvailable() }

// ToneNeedsEQ is whether they work only with Speaker EQ on, being a stage of the driver tuning.
func (p *Player) ToneNeedsEQ() bool { return speaker.DriverTuning }

// SetBass sets the bass in dB, from Home Assistant's number or the screen's row, and both show it.
func (p *Player) SetBass(db float64) { p.setTone(p.bass, config.Set().Speaker().Bass, db) }

// SetTreble is SetBass for the treble.
func (p *Player) SetTreble(db float64) { p.setTone(p.treble, config.Set().Speaker().Treble, db) }

func (p *Player) setTone(n *esphome.Number, save func(float64) error, db float64) {
	db = min(max(db, -asp.ToneRange), asp.ToneRange)
	n.Set(float32(db))
	if err := save(db); err != nil {
		slog.Error("saving a setting failed", "setting", n.ObjectID, "err", err)
	}
	p.applyTone()
}

// applyTone hands the speaker what the two numbers say.
func (p *Player) applyTone() {
	c := config.Get().Speaker
	speaker.Get().SetTone(asp.Tone{Bass: c.Bass, Treble: c.Treble})
}

// onTurns is what music may do about a turn.
func onTurns() []config.OnTurn { return []config.OnTurn{config.OnTurnDuck, config.OnTurnPause} }

// noiseOff is the way out of the list, and what the entities read whenever the speaker is doing
// anything else.
const noiseOff = "None"

// noiseLayers are the slots a sound can be put in. They are peers: any sound in any slot, one on its
// own or both mixed.
func noiseLayers() []*esphome.Select {
	const slots = 2

	out := make([]*esphome.Select, 0, slots)
	for i := 1; i <= slots; i++ {
		out = append(out, &esphome.Select{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("noise_layer_%d", i),
				Name:     fmt.Sprintf("White noise layer %d", i),
				Icon:     "mdi:blur",
			},
			Options: append([]string{noiseOff}, noise.Names()...),
		})
	}
	return out
}

// sound starts whatever the slots add up to, and stops when they add up to nothing.
func (p *Player) sound() {
	var sounds []string
	for _, sel := range p.layers {
		if chosen := sel.Get(); chosen != noiseOff && chosen != "" {
			sounds = append(sounds, chosen)
		}
	}

	if len(sounds) == 0 {
		p.stream.Stop()
		return
	}
	p.stream.PlayNoise(sounds...)
}

// command handles what Home Assistant sends. Volume arrives as a fraction; the buttons and the
// vendor's curves work in steps, so it is rounded to one.
//
// It runs on the connection's read loop, so nothing here may wait for audio: starting a track hands
// it to a goroutine and returns.
func (p *Player) command(c esphome.MediaCommand) {
	if c.HasVolume {
		p.Set(int(math.Round(float64(c.Volume) * VolumeSteps)))
	}

	// An announcement is a url too, but a short one at the pipeline's rate, and it interrupts rather
	// than replacing what is playing. It goes through the same path as one from the voice assistant.
	if c.HasMediaURL && c.MediaURL != "" {
		switch {
		case c.Announcement:
			p.announce(c.MediaURL)
		case p.overURL(c.MediaURL):
			// A url the device asked for over the music rather than instead of it: a camera's own sound,
			// playing under a claim that ducks the room rather than replacing what it was listening to
			// (overlay.go). Not a track: it is not what the room chose, so it is not what the screen or the
			// last-station memory is told is playing.
		default:
			// Taken before ours, which drops a title nothing used: this is what it was for.
			title := p.nextTitle.Swap(nil).fresh()
			p.ours()
			// Home Assistant converts what it sends to what the device plays; one it did not is not
			// handed on to the music library, which would be given Home Assistant's own address.
			p.stream.PlayTitled(c.MediaURL, title)
			p.OnPlay.Emit(c.MediaURL)
		}
	}
	if !c.HasCommand {
		return
	}

	switch c.Command {
	case esphome.MediaPlayerVolumeUp:
		p.Adjust(1)
	case esphome.MediaPlayerVolumeDown:
		p.Adjust(-1)
	case esphome.MediaPlayerMute:
		p.Mute(true)
	case esphome.MediaPlayerUnmute:
		p.Mute(false)
	case esphome.MediaPlayerStop:
		// One sent as an announcement ends the announcement, if one is playing, and not the music under it,
		// as ESPHome's own player has it. Home Assistant's media_stop never says so; openHAB does after each
		// reply, which left the music it was given over silent (techo5-dot#120).
		if c.Announcement {
			speaker.Sound().End(p.announced.Load())
			break
		}
		// A remote's track (Music Assistant over Sendspin), or one already held for it, is paused rather
		// than dropped so the server keeps its queue and play picks it up again. Everything else - a
		// station, a stream Home Assistant sent with play_media, or a received track - ends back to idle,
		// just like Done on the screen (#847).
		//
		// Counted (StopCount) only when there was music to stop: a stop sent to a room with nothing
		// playing, as an automation stopping every speaker does, is not somebody stopping the music a page
		// is waiting for.
		if p.somethingToStop() {
			// Said, because nothing else tells it from the music ending on its own (techo5-dot#120).
			slog.Info("media player: stopped by the home automation it is connected to")
			p.stops.Add(1)
		}
		if _, _, _, held := p.Held(); p.remoteIsTheTrack() || held {
			p.fromHA(TransportPause)
			n := p.stoppedAt.Add(1)
			time.AfterFunc(stoppedFor, func() {
				if _, paused := p.stream.Playing(); paused && p.stoppedAt.Load() == n {
					p.stream.Stop()
				}
			})
			break
		}
		p.Stop()
	case esphome.MediaPlayerPause:
		p.fromHA(TransportPause)
	case esphome.MediaPlayerPlay:
		p.fromHA(TransportPlay)
	case esphome.MediaPlayerToggle:
		p.fromHA(TransportToggle)
	}
}

// announce plays a url over whatever is going on, which is what Home Assistant means by one: a
// doorbell or a spoken alert, not a track. It plays as it arrives (#559), at the level it arrives at:
// a chime is not speech, and nothing here has ever made one louder. What comes from Home Assistant's own
// speech address is speech, and plays as a reply does: another TECHO5 speaker's reply, sent here with
// Replies play on (#1481).
func (p *Player) announce(url string) {
	p.Sounding(true)
	claim := speaker.Sound().ClaimSpeech("announce", func(ctx context.Context, spk *speaker.Player) error {
		return PlaySpeech(ctx, url, asAnnounced(url), spk)
	})
	p.announced.Store(claim)

	// The claim ends once the audio has been heard, not once it has been queued, so this is where
	// the player stops saying it is playing.
	safe.Go("announce", func() {
		<-claim.Done()
		p.Sounding(false)

		if err := claim.Err(); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("playing the announcement failed", "url", safeURL(url), "err", safeErr(err, url)) // a stop is not a failure
		}
	})
}

// asAnnounced is how the announcement at url plays: brought to speech's level and through Louder speech
// when it is speech.
func asAnnounced(url string) *SpeechStream {
	speech := IsSpeechURL(url)
	return &SpeechStream{Buffer: AnnounceBuffer, Gain: speech, Louder: speech}
}

// IsSpeechURL is whether raw is Home Assistant's address for something it says (tts_proxy), in a format
// speech plays from here (decode): one in another has to come through Home Assistant's converter.
func IsSpeechURL(raw string) bool {
	u, err := neturl.Parse(raw)
	if err != nil || !strings.HasPrefix(u.Path, "/api/tts_proxy/") {
		return false
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".wav", ".mp3", ".ogg", ".oga", ".opus":
		return true
	}
	return false
}

// Sounding marks a reply or an announcement as playing, and puts back whatever the player was doing
// once it ends.
func (p *Player) Sounding(on bool) {
	p.speaking.Store(on)
	p.refresh()
}

// remoteTrack is a name for what is playing that this player did not choose.
type remoteTrack struct {
	Title, Artist, Album string
	Live                 bool
}

// Transport is a track's own controls, which belong to whoever is playing it. A stream this player is
// only carrying is somebody else's — Music Assistant plays it — so these go to the remote rather than
// to a stream that is not what is in the room.
type Transport int

const (
	TransportPlay Transport = iota
	TransportPause

	// TransportToggle is the screen's one button: play or pause, decided against what the remote says
	// it is doing rather than against this player's own stream.
	TransportToggle

	TransportNext
	TransportPrevious

	// TransportStop is the Stop row on the screen: somebody standing in front of the device, saying
	// they want the music off in this room. It is deliberately not what Home Assistant's `stop` does -
	// see command - because the rule is who is asking, not what the stream is.
	TransportStop
)

// Command is the word the controller role uses for each of these, which is also what a server lists in
// the commands it will take. Toggle has no word of its own: it is settled here, before it is sent.
func (t Transport) Command() string {
	switch t {
	case TransportPlay:
		return "play"
	case TransportPause:
		return "pause"
	case TransportNext:
		return "next"
	case TransportPrevious:
		return "previous"
	case TransportStop:
		return "stop"
	}
	return ""
}

// remoteIsTheTrack is whether a transport command belongs to a remote rather than to this player's own
// stream: what the room is hearing is theirs, or theirs was the last thing that played and this player
// has nothing of its own to resume.
//
// It is not "a claim is held". A claim outlives a pause by design, and reading it as ownership is how a
// paused Music Assistant took the radio's own play button: a tap on the station's page was resolved
// against the remote's state, which said paused, so it asked Music Assistant to play while the station
// underneath it went on playing and the two handed the speaker back and forth.
func (p *Player) remoteIsTheTrack() bool {
	if p.Carried() {
		return true
	}
	if !p.remoteLast.Load() {
		return false
	}
	// A remote that has stopped, with a queue still to resume and nothing of this player's on the screen
	// to resume instead.
	playing, paused := p.Playing()
	return !playing && !paused
}

// Transport asks for a track's own controls. When somebody else is playing, the command is theirs: this
// player must not pause or skip underneath audio it is not playing. A play or pause with no opinion of
// its own is settled against what the remote last said it was doing.
// haEcho is how soon after passing one of Home Assistant's play or pause on to a remote another is
// taken for an echo rather than a request.
const haEcho = 1500 * time.Millisecond

// fromHA is a play, pause or toggle from Home Assistant's media player.
//
// For this player's own stream it is Transport. For a remote's it is passed on only when it would change
// what the remote is doing, and not again within haEcho. Music Assistant knows a TECHO5 device twice -
// as the Sendspin player and as this Home Assistant media player - and it pauses one when the other
// pauses: a pause passed on to it came back through Home Assistant, was passed on again, and the two
// went round thousands of times a second, flickering the play button and flooding Music Assistant until
// its clients dropped. The screen and the buttons still go straight to Transport: a finger is not an echo.
func (p *Player) fromHA(t Transport) {
	if !p.remoteIsTheTrack() {
		p.Transport(t)
		return
	}
	playing, paused := p.RemotePlaying()
	if t == TransportToggle {
		t = TransportPause
		if paused {
			t = TransportPlay
		}
	}
	state, _ := p.remoteState.Load().(string)
	if (t == TransportPause && (paused || state == "stopped")) || (t == TransportPlay && playing) {
		slog.Debug("home assistant transport already so, not passed on", "transport", t, "remote", state)
		return
	}
	now := time.Now().UnixNano()
	if last := p.haFwdAt.Load(); last != 0 && time.Duration(now-last) < haEcho {
		slog.Info("home assistant transport too soon after the last, taken for an echo", "transport", t)
		return
	}
	p.haFwdAt.Store(now)
	p.Transport(t)
}

// SkipReaches reports whether a next or previous asked for now would be passed on: to a remote whose
// track it is (Music Assistant), or to a received track's sender that can be reached (ReceiverControl).
// Otherwise Transport has nothing to skip to, and whoever plays one track at a time on the device has to
// skip it themselves.
func (p *Player) SkipReaches() bool {
	if p.remoteIsTheTrack() {
		return true
	}
	if a := p.addon.Load(); a != nil {
		return true
	}
	from := p.Receiving()
	return from != "" && (receiverControl(from) != nil || receiverSkipReaches(from))
}

func (p *Player) Transport(t Transport) {
	if t == TransportStop {
		p.stops.Add(1)
	}
	if t == TransportPlay || t == TransportToggle {
		p.settleGen.Add(1)
	}
	// A remote's track paused from here and since let go: play asks for it back, stop forgets it.
	if _, _, _, ok := p.Held(); ok {
		switch t {
		case TransportPlay, TransportToggle:
			slog.Info("resuming a remote's paused track")
			p.OnResumeRemote.Emit(struct{}{})
			return
		case TransportStop:
			// A stop is the music, not only this player's hold on it: while there is still a remote to
			// ask — one that played recently, or one still holding the speaker — it is asked as well, so
			// its queue ends rather than waiting to be started again. The hold goes either way - the
			// track is over.
			//
			// Dropped before the ask rather than after it, because the ask can put it back: a server
			// that will only take a pause answers a stop by holding the track again for the screen, and
			// dropping this player's hold afterwards threw that away. Play on the page then had nowhere
			// to go, and the track somebody had just stopped could not be picked up from Home Assistant
			// either.
			p.held.Store(heldTrack{})
			if p.remoteLast.Load() || p.remote.playing() {
				p.OnTransport.Emit(TransportStop)
			}
			p.refresh()
			return
		}
	}
	if p.remoteIsTheTrack() {
		if t == TransportToggle {
			if _, paused := p.RemotePlaying(); paused {
				t = TransportPlay
			} else {
				t = TransportPause
			}
		}
		p.OnTransport.Emit(t)
		return
	}

	switch t {
	case TransportPlay:
		p.stoppedAt.Add(1)
		p.Resume()
	case TransportPause:
		p.Pause()
	case TransportToggle:
		// The screen's one button, and what it means is settled against what is playing, the way it was
		// before there was a remote to ask. Without this a second tap pauses what is already paused and
		// there is no way back to playing from the screen at all.
		if playing, _ := p.Playing(); playing {
			p.Pause()
		} else {
			p.stoppedAt.Add(1)
			p.Resume()
		}
	case TransportStop:
		p.Stop()
	case TransportNext, TransportPrevious:
		// A received track's sender has a queue of its own, and one that can be reached is asked to skip
		// (ReceiverControl). Otherwise there is nothing to skip to: the tracks this player has are its own
		// stations, and it plays one stream at a time. A receiver that takes the skip itself
		// (ReceiverSkip: DLNA's renderer, which tells its controllers) is asked while somebody hears it.
		if a := p.addon.Load(); a != nil {
			p.tellAddon(a, t)
		} else if from := p.Receiving(); from != "" {
			if sk, ok := receiverSkipFor(from); ok && sk.reaches() {
				sk.skip(t)
				return
			}
			p.tellSender(from, t)
		}
	}
}

// RemoteState takes what the server says the stream it is sending is doing: "playing", "paused" or
// "stopped".
//
// A pause left that way for stoppedFor becomes a stop, as this player's own paused track is ended then.
// The server reports a pause as a stop, and sends only what changes, so a queue stopped from the app
// after a pause says nothing at all here - and without this the screen and Home Assistant went on
// saying "paused", or worse "playing", for as long as the connection lasted.
func (p *Player) RemoteState(state string) {
	p.remoteState.Store(state)
	n := p.remoteGen.Add(1)
	sg := p.settleGen.Load()
	if state == "playing" {
		p.held.Store(heldTrack{})
	}
	if state == "stopped" {
		// Counted as a stop only once it has stayed stopped: a server ends one track and starts the
		// next in whichever order it likes, and that gap is not somebody stopping the music.
		time.AfterFunc(stopSettle, func() {
			if p.remoteGen.Load() == n && p.settleGen.Load() == sg {
				p.stops.Add(1)
			}
		})
	}
	if state == "paused" {
		time.AfterFunc(stoppedFor, func() {
			if p.remoteGen.Load() == n {
				slog.Info("a remote left paused this long is taken as stopped", "after", stoppedFor)
				p.RemoteState("stopped")
			}
		})
	}
	p.refresh()
}

// stopSettle is how long a server's "stopped" has to stand before it counts as a stop (StopCount): longer
// than the one to two seconds Music Assistant can take between one stream and the next (#521), well
// under the hold of a page waiting for music (display's musicPendingFor). A variable for the tests.
var stopSettle = 4 * time.Second

// SetStopSettle sets stopSettle and answers what it was, for the tests of what waits on a stop.
func SetStopSettle(d time.Duration) time.Duration {
	was := stopSettle
	stopSettle = d
	return was
}

// somethingToStop is whether the room's music is playing, paused or held for a play: what a stop ends.
func (p *Player) somethingToStop() bool {
	playing, paused := p.ScreenState()
	return playing || paused
}

// StopByUser is Stop for somebody stopping the music (the voice assistant, the action button), which
// counts as a stop (StopCount) as the Stop buttons do. Stop itself does not: DLNA and a replaced track
// use it too.
func (p *Player) StopByUser() {
	// The way the screen's Stop goes (Transport), so a remote carrying the music (Music Assistant over
	// Sendspin) is asked to stop too, not only this player's stream; it counts the stop itself.
	p.Transport(TransportStop)
}

// StopCount is a count of definite stops of the music here, for whatever holds a page up for music on
// its way and has to know it was stopped instead. It only goes up.
func (p *Player) StopCount() uint64 { return p.stops.Load() }

// CarriedState is what a carried stream is doing, for whatever has to show or report it: what the
// remote said, and playing until it has said anything. A remote that said it stopped is not playing,
// however long it goes on holding the speaker.
func (p *Player) CarriedState() (playing, paused bool) {
	state, _ := p.remoteState.Load().(string)
	switch state {
	case "playing":
		return true, false
	case "paused":
		return false, true
	case "stopped":
		return false, false
	}
	return true, false
}

// RemotePlaying reports what the remote last said, for the controls that have to choose between play
// and pause.
func (p *Player) RemotePlaying() (playing, paused bool) {
	state, _ := p.remoteState.Load().(string)
	return state == "playing", state == "paused"
}

// claim is the speaker lent to something this player did not start. Claims are handed out in order and
// only the newest one is honored, because the server decides the order: Music Assistant ends one stream
// and starts the next in whichever order it likes, and the session being torn down must not free what
// the session taking over is holding.
//
// A mutex rather than a pair of atomics, because the two move together: holding and the number are one
// fact, and a store that lands between another goroutine's two reads makes a claim that nobody honors.
// With `held` stored before `newest` was taken, an older `letGo` read the older number, matched it, and
// cleared a hold the newer taker had just set - the room then shows nothing playing until the next
// stream. The claim is once per stream rather than once per frame, so the lock costs nothing.
type claim struct {
	mu     sync.Mutex
	held   bool
	newest uint64
}

// take makes the speaker the caller's, and returns what it has to give back.
func (c *claim) take() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.newest++
	c.held = true
	return c.newest
}

// letGo gives the speaker back if the caller is still the one holding it, and reports whether it was. A
// claim already given back is holding nothing, so letting go of it twice is not a second pass, and a
// claim older than the one holding the speaker is not this caller's to give back.
func (c *claim) letGo(n uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.held || c.newest != n {
		return false
	}
	c.held = false
	return true
}

func (c *claim) playing() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.held
}

// External marks the speaker as busy with something this player did not start, and returns the claim on
// it. Music Assistant ends one stream and starts the next in either order, and a session on its way out
// used to clear the mark that the session taking over had just set - which is why the first track after
// a connection looked right and every later one was named as nothing.
//
// And this player's own track ends with it. Two pieces of music take turns rather than waiting behind one
// another: a station stood down by a remote carried on underneath and came back when the remote stopped,
// so whichever of the two was stopped the other resurfaced, and in the room that looked like a speaker
// that could not be turned off. The remote's track is what the room hears now; this device's is over.
func (p *Player) External() uint64 {
	p.remoteLast.Store(true)
	p.nextTitle.Store(nil)
	p.endAddon()
	n := p.remote.take()
	p.stream.stopLoaded()
	p.refresh()
	return n
}

// LetGo gives the speaker back, if the claim is still the one holding it. An older claim does nothing:
// something newer has it.
func (p *Player) LetGo(n uint64) {
	if p.remote.letGo(n) {
		p.refresh()
	}
}

// RemoteGone is a session ending: the remote that was playing is not there any more, so a transport goes
// back to this player's own stream rather than out to a hook with nobody listening on it.
//
// Deliberately not part of LetGo. Giving the speaker back is what a skip does in the middle of a
// connection, and the session that started the next track is still there to be asked — that hold is what
// changeGrace is for. Only the connection going means there is nothing left to ask, which is also why it
// is called after the listener has been removed rather than before.
func (p *Player) RemoteGone() {
	p.remoteLast.Store(false)
	// What the last session said about its stream is not what the next one's first stream is doing.
	p.remoteState.Store("")
	p.remoteGen.Add(1)
	// Not a refresh, but what the room is carrying is read from that state, so whoever names it looks again.
	p.OnNowPlaying.Emit(struct{}{})
}

// ExternalPlaying reports whether something this player did not start is using the speaker, which is
// what the screen asks before it says what the room is playing.
func (p *Player) ExternalPlaying() bool { return p.remote.playing() }

// ExternalShowing is whether a remote holding the speaker has something for a screen to show: it is
// playing, or has said nothing yet, or it is paused or stopped with its track still named. Music
// Assistant goes on holding the speaker after its queue is emptied, with no track named and nothing
// playing, and the page and the strip then have nothing left to offer (#150).
func (p *Player) ExternalShowing() bool {
	if !p.remote.playing() {
		return false
	}
	if playing, _ := p.CarriedState(); playing {
		return true
	}
	t, _ := p.extTrack.Load().(remoteTrack)
	return t.Title != ""
}

// Carried reports whether what the room is hearing is somebody else's: a remote holds the speaker and is
// the thing playing.
//
// Holding the speaker is not the same as being what the room hears. Music Assistant leaves a track it
// paused holding the speaker for as long as its queue waits there, so a station this device is playing
// underneath it is the sound in the room - and reading the held claim as "the room is Music Assistant's"
// hid the station's own now-playing page, left its Stop row stopping the wrong stream, and told Home
// Assistant the radio was paused while it played. A remote that is playing is still what the room hears,
// whatever this player is doing with its own stream.
//
// An add-on's track (SetAddonTrack) is the room's as long as it is up, playing or paused: its audio has the
// speaker, and a remote that starts anew ends it first (External). So its page's buttons are the add-on's,
// also while Music Assistant still holds a track it paused, or has not yet heard that it is to stop.
func (p *Player) Carried() bool { return p.addon.Load() == nil && p.remoteHeard() }

// StopRemote stops a remote that something of this device's took the room from, if it still plays here or
// waits with nothing else playing. It goes to the remote whatever has the room now, where Transport's stop
// would go to that.
func (p *Player) StopRemote() {
	p.ForgetHeld()
	if p.remoteHeard() {
		p.stops.Add(1)
		p.OnTransport.Emit(TransportStop)
	}
}

// remoteHeard is Carried without a look at whether an add-on's track is up.
func (p *Player) remoteHeard() bool {
	if !p.remote.playing() {
		return false
	}
	if playing, _ := p.RemotePlaying(); playing {
		return true
	}
	// A remote that is paused, or that has not said yet, is what the room hears only when this player
	// has nothing of its own playing.
	playing, _ := p.Playing()
	return !playing
}

// ExternalTrack takes what a remote says it is playing, so the room can name it. An empty title means
// the remote has stopped naming anything.
func (p *Player) ExternalTrack(title, artist, album string) {
	pos, ok := TrackPosition(title)
	t := remoteTrack{Title: title, Artist: artist, Album: album, Live: ok && pos.Dur == 0}
	p.extTrack.Store(t)
	if title != "" {
		p.lastExt.Store(lastTrack{remoteTrack: t})
	} else {
		if l, _ := p.lastExt.Load().(lastTrack); l.Title != "" && l.clearedAt.IsZero() {
			l.clearedAt = time.Now()
			p.lastExt.Store(l)
		}
		// Music Assistant keeps a stopped queue's track named, and clears it once the queue is emptied:
		// a track held from a pause is over then (#150). The clear that comes with a pause comes within
		// lastFor of its hold (after it, for a pause from the screen), so it leaves that alone.
		if h, _ := p.held.Load().(heldTrack); !h.at.IsZero() && time.Since(h.at) > lastFor {
			p.held.Store(heldTrack{})
		}
	}
	p.refresh()
}

// lastTrack is the last track a remote named, and when it stopped naming it.
type lastTrack struct {
	remoteTrack
	clearedAt time.Time
}

// lastFor is how long after a remote stops naming its track the name still stands for what it was
// playing: the stop that follows the clearing comes straight after it.
const lastFor = 10 * time.Second

// heldTrack is a remote's track paused from here, and when.
type heldTrack struct {
	remoteTrack
	at time.Time
}

// HoldRemote keeps the remote's track for the screen as it is paused from here. See held.
func (p *Player) HoldRemote() {
	t, _ := p.extTrack.Load().(remoteTrack)
	if l, _ := p.lastExt.Load().(lastTrack); t.Title == "" && time.Since(l.clearedAt) < lastFor {
		t = l.remoteTrack
	}
	if t.Title == "" {
		return
	}
	if !t.Live {
		if pos, ok := TrackPosition(t.Title); ok && pos.Dur == 0 {
			t.Live = true
		}
	}
	p.held.Store(heldTrack{remoteTrack: t, at: time.Now()})
}

func (p *Player) currentHeld() (heldTrack, bool) {
	h, _ := p.held.Load().(heldTrack)
	if h.at.IsZero() || time.Since(h.at) > stoppedFor {
		return heldTrack{}, false
	}
	if playing, paused := p.stream.Playing(); playing || paused {
		return heldTrack{}, false
	}
	return h, true
}

// Held is a remote's track paused from here and still worth offering to play: until something plays,
// it is stopped, or stoppedFor goes by, as this player's own paused track is ended then.
func (p *Player) Held() (title, artist, album string, ok bool) {
	h, ok := p.currentHeld()
	if !ok {
		return "", "", "", false
	}
	return h.Title, h.Artist, h.Album, true
}

// HeldLive reports whether the held track paused from here is a live stream.
func (p *Player) HeldLive() bool {
	h, ok := p.currentHeld()
	return ok && h.Live
}

// ForgetHeld lets a held track go: the music is over, whatever it was.
func (p *Player) ForgetHeld() {
	p.held.Store(heldTrack{})
	p.refresh()
}

// ScreenState is what the room's music is doing, as a screen shows it: this player's own stream, a
// remote's it is carrying, or a remote's paused from here and held.
func (p *Player) ScreenState() (playing, paused bool) {
	if p.Carried() {
		playing, paused = p.CarriedState()
		// Just after a pause the claim on the speaker is still let go of slowly, and the remote says
		// neither: the held track is what the screen should show, with play on it.
		if _, _, _, ok := p.Held(); ok && !playing && !paused {
			return false, true
		}
		return playing, paused
	}
	playing, paused = p.Playing()
	if _, _, _, ok := p.Held(); ok && !playing && !paused {
		return false, true
	}
	return playing, paused
}

// Track is what a remote last said it was playing, whether or not it still is.
func (p *Player) Track() (title, artist, album string) {
	t, _ := p.extTrack.Load().(remoteTrack)
	return t.Title, t.Artist, t.Album
}

// TrackLive reports whether the carried track is a live stream (a track with no duration).
// Once a zero-duration position is seen for the current track, Live is recorded on the stored
// track so a later ClearPosition does not drop it when metadata arrived before progress.
func (p *Player) TrackLive() bool {
	t, _ := p.extTrack.Load().(remoteTrack)
	if t.Title == "" {
		return false
	}
	if pos, ok := TrackPosition(t.Title); ok {
		if pos.Dur == 0 {
			if !t.Live {
				p.markExternalLive(t)
			}
			return true
		}
		return false
	}
	return t.Live
}

func (p *Player) markExternalLive(t remoteTrack) {
	live := t
	live.Live = true
	p.extTrack.CompareAndSwap(t, live)
	if l, _ := p.lastExt.Load().(lastTrack); l.remoteTrack == t {
		prev := l
		l.Live = true
		p.lastExt.CompareAndSwap(prev, l)
	}
}

// Playing reports what the track is doing, which is what decides whether a turn has anything to take
// the speaker from.
func (p *Player) Playing() (playing, paused bool) {
	if a := p.addon.Load(); a != nil {
		return a.playing, !a.playing
	}
	return p.stream.Playing()
}

// Pause leaves the track where it is, so it can be picked up again. A received track whose sender a
// pause reaches (ReceiverControl) is paused here and the sender told, so the phone pauses with it; one
// already paused is left as it is, and its sender is not asked again: it has paused, or been asked to,
// or has gone on to play somewhere else, which a pause from here would stop. One whose sender no pause
// reaches (StopOnPause) is stopped instead: held, it would hold the sender up mid-write while the
// phone shows it playing, and the speaker with it.
func (p *Player) Pause() {
	if a := p.addon.Load(); a != nil {
		if a.playing {
			p.tellAddon(a, TransportPause)
		}
		return
	}
	if from := p.Receiving(); from != "" {
		if receiverControl(from) != nil {
			if playing, _ := p.stream.Playing(); playing {
				p.stream.Pause()
				p.tellSender(from, TransportPause)
			}
			return
		}
		if _, ok := stopOnPause.Load(from); ok {
			slog.Info("pausing a receiver that cannot be told: stopping it here", "from", from)
			p.stream.Stop()
			return
		}
	}
	p.stream.Pause()
}

// Audible reports whether music is what the room is hearing: this player's own track playing, or a
// remote's track (Music Assistant over Sendspin) that this player carries and that says it is playing.
// The stop word and the action button ask this, and Playing alone missed a remote's track: its audio
// never goes through this player's stream, so "stop" over Music Assistant found nothing to stop.
func (p *Player) Audible() bool {
	if playing, _ := p.Playing(); playing {
		return true
	}
	playing, _ := p.RemotePlaying()
	return playing && p.Carried()
}

// PauseAudible pauses what Audible found. A remote's track is the remote's to pause, so it is asked, as
// the screen's own controls ask it (Transport); this player's own track is paused here (Pause).
func (p *Player) PauseAudible() {
	if p.remoteIsTheTrack() {
		p.Transport(TransportPause)
		return
	}
	p.Pause()
}

// stopOnPause holds the received sources that a pause here cannot reach (StopOnPause).
var stopOnPause sync.Map

// StopOnPause marks the received source name as one a pause on the device cannot reach: Spotify
// Connect hears nothing back from the speaker, where a phone over Bluetooth is told.
func StopOnPause(name string) { stopOnPause.Store(name, true) }

// receiverControls holds, for the received sources whose sender the device can reach, how to reach it
// (ReceiverControl).
var receiverControls sync.Map // name → func(Transport) func() bool

// ReceiverControl gives the received source name a way back to its sender, which a pause, a play and
// a skip on the device go to: AirPlay's, which asks the phone over DACP. ctl is called as a command is
// given, and binds it to the sender of the moment; what it gives back asks that sender and says whether
// it took the command, and is called off the screen's and Home Assistant's goroutines, since the sender
// is across the network. A track whose sender took a pause stays paused here, however long the sender
// then sends nothing, until the sender plays again, it is stopped, or its receiver says the sender has
// gone (ReceiverGone).
func ReceiverControl(name string, ctl func(Transport) func() bool) { receiverControls.Store(name, ctl) }

func receiverControl(name string) func(Transport) func() bool {
	if ctl, ok := receiverControls.Load(name); ok {
		return ctl.(func(Transport) func() bool)
	}
	return nil
}

// receiverSkips holds, for the received sources that take a next or a previous themselves rather than
// through a sender's ReceiverControl, how to ask them (ReceiverSkip).
var receiverSkips sync.Map // name → receiverSkip

type receiverSkip struct {
	reaches func() bool
	skip    func(Transport)
}

// ReceiverSkip gives the received source name a next and a previous of its own: DLNA's renderer, which
// has no queue to skip through but tells the controllers listening to it that one was pressed, so one of
// them can. reaches says whether anybody would hear it now (SkipReaches), and a skip is passed on only
// then: with nobody listening, a next does what it does for any other received track. skip is called on
// the screen's goroutine, and only starts what it sends.
func ReceiverSkip(name string, reaches func() bool, skip func(Transport)) {
	receiverSkips.Store(name, receiverSkip{reaches, skip})
}

func receiverSkipFor(name string) (receiverSkip, bool) {
	if sk, ok := receiverSkips.Load(name); ok {
		return sk.(receiverSkip), true
	}
	return receiverSkip{}, false
}

func receiverSkipReaches(name string) bool {
	sk, ok := receiverSkipFor(name)
	return ok && sk.reaches()
}

// tellSender passes t on to the sender of the received track named from, after whatever was passed on
// before it (senderQueue). A pause the sender takes is marked taken then (pauseTook). A pause the
// sender does not take ends the track here instead, as for a sender no pause reaches (StopOnPause), or
// leaves it paused here while the sender plays on (WaitUntaken), unless something has played it again
// meanwhile.
func (p *Player) tellSender(from string, t Transport) {
	ctl := receiverControl(from)
	if ctl == nil {
		return
	}
	ask := ctl(t)              // the sender there now, not whichever is by the time the ask's turn comes
	seq := p.stream.pauseSeq() // the pause this asks for, should the answer come after another
	p.toSender.put(t, func() {
		if ask() {
			if t == TransportPause {
				p.stream.pauseTook(from, seq, time.Now()) // what a phone playing on is measured from (sendingOn)
			}
			return
		}
		slog.Info("the sender of a received track was not reached", "from", from, "transport", t)
		if t == TransportPause {
			p.stream.pauseMissed(from, seq)
		}
	})
}

// senderQueue runs what is passed on to a received track's sender one at a time and in order, on a
// goroutine of its own while there is anything to run. A sender across the network can take seconds to
// answer, or never answer, so little is kept waiting behind the one under way: a play or a pause
// waiting gives way to the next play or pause, and a skip waiting to the next skip the same way, each
// going to the back, while a skip the other way takes the waiting one back. The track here is already
// where the last play or pause left it, and a skip asked of a phone that answers late is no use many
// times over. A skip never takes the place of a play or a pause, nor the other way round: a pause, then
// a play and a next while the pause is under way, leave the phone playing the next song. The zero
// value is ready.
type senderQueue struct {
	mu      sync.Mutex
	waiting []queued // oldest first: at most one play or pause, and one skip
	running bool
}

// queued is one command waiting for the sender: which, whether it is a skip, and what asks for it.
type queued struct {
	t    Transport
	skip bool
	do   func()
}

func (q *senderQueue) put(t Transport, do func()) {
	skip := t == TransportNext || t == TransportPrevious
	q.mu.Lock()
	defer q.mu.Unlock()
	if i := slices.IndexFunc(q.waiting, func(w queued) bool { return w.skip }); skip && i >= 0 && q.waiting[i].t != t {
		// A skip one way and one the other, pressed while the phone is slow to answer, cancel out: the
		// one waiting is taken back, rather than the phone sent a song back.
		q.waiting = slices.Delete(q.waiting, i, i+1)
		return
	}
	q.waiting = slices.DeleteFunc(q.waiting, func(w queued) bool { return w.skip == skip })
	q.waiting = append(q.waiting, queued{t: t, skip: skip, do: do})
	if !q.running {
		q.running = true
		safe.Go("to sender", q.run)
	}
}

// run does what is waiting until nothing is. running goes false in the same hold of mu that finds
// nothing waiting, so a put just after it starts another; one that panics is let go of here, so the rest
// still run.
func (q *senderQueue) run() {
	for {
		q.mu.Lock()
		if len(q.waiting) == 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		w := q.waiting[0]
		q.waiting = q.waiting[1:]
		q.mu.Unlock()
		func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("recovered from a panic", "in", "to sender", "panic", r)
				}
			}()
			w.do()
		}()
	}
}

// ReceiverGone is the sender of the received track named name gone for good, or its receiver stopped,
// while the track waits paused here for it (ReceiverControl): an iPhone that ended its session as it
// paused and has not come back, one that ended it without saying it paused, or AirPlay turned off.
// Nothing will play it again, so it ends, as a track stopped from Home Assistant does once stoppedFor
// has gone by. A track playing, by any other name, or none, is left as it is, and nothing is told to
// the sender.
func (p *Player) ReceiverGone(name string) {
	if p.stream.stopPaused(name) {
		slog.Info("a received track left paused by a sender that has gone is ended", "from", name)
	}
}

// ReceiverPaused is the sender of the received track named name pausing, or playing again, on its own
// (from the phone): the track here follows it, without telling the sender back. Playing again is a play
// as much as one from here, so a stop from Home Assistant before it no longer ends the track once
// stoppedFor has gone by. A track by any other name, or none, is left as it is.
func (p *Player) ReceiverPaused(name string, paused bool) {
	if p.Receiving() != name {
		return
	}
	if paused {
		p.stream.senderPause()
		return
	}
	// One paused only here has a sender that never stopped: going on after a skip is no play asked for here.
	// A sender that starts to play says so (ReceiverStarts).
	if p.stream.unpauseIf(func(*track, bool) bool { return !p.stream.untaken }) {
		p.stoppedAt.Add(1)
	}
}

// ReceiverStarts is the sender of the received track named name starting to play: a session beginning, or
// going on after a pause of its own. A track paused only here, its sender playing on (WaitUntaken), plays
// again with it.
func (p *Player) ReceiverStarts(name string) {
	if p.stream.unpauseIf(func(t *track, _ bool) bool { return t.received && t.item == name && p.stream.untaken }) {
		p.stoppedAt.Add(1)
	}
}

// SenderPaused is whether the received track loaded was paused by its sender, not from here.
func (p *Player) SenderPaused() bool { return p.stream.SenderPaused() }

// senderPlaysAgain is the sender of the received track named name heard playing again (sendingAgain
// of music, playingAgain), with no word that it plays (ReceiverPaused): a phone that paused on its
// own and played again without its Status saying so. The track plays again with it, rather than
// waiting paused for the phone's half hour, and OnReceiverPlays says so. A pause from here (the
// listener's) is left as it is: the phone was asked to pause, and only a play says it means to play
// here again. A track by any other name, or not paused, is left as it is.
func (p *Player) senderPlaysAgain(name string) {
	if p.stream.unpauseIf(func(t *track, bySender bool) bool { return t.received && t.item == name && bySender }) {
		p.stoppedAt.Add(1)
		slog.Info("a sender that paused on its own is playing again; its track plays", "from", name)
		p.OnReceiverPlays.Emit(name)
	}
}

// Resume picks a paused track up again, and a received track's sender with it (ReceiverControl).
// (Stream.Resume is something else: it gives the speaker back after a turn, and leaves a track the
// listener paused where it is.)
func (p *Player) Resume() {
	if a := p.addon.Load(); a != nil {
		if !a.playing {
			p.tellAddon(a, TransportPlay)
		}
		return
	}
	if from := p.Receiving(); from != "" {
		if _, paused := p.stream.Playing(); paused {
			p.tellSender(from, TransportPlay)
		}
	}
	p.stream.Unpause()
}

// Stop ends the track, as Home Assistant's stop does. A received track's sender that a pause reaches
// (ReceiverControl) is paused as well: stopped only here, the phone would go on playing to a speaker
// that drops what it sends.
func (p *Player) Stop() {
	if a := p.addon.Swap(nil); a != nil {
		a.unpause()
		p.tellAddon(a, TransportStop)
		p.refresh()
	}
	if from := p.Receiving(); from != "" {
		if playing, _ := p.stream.Playing(); playing {
			p.tellSender(from, TransportPause)
		}
	}
	p.stream.Stop()
	p.OnStop.Emit(struct{}{})
}

// Sleep is the sleep timer: what is playing stops after a while.
func (p *Player) Sleep() *sleeper { return p.sleep }

// PlayURL starts a stream the device already knows the address of — one of its own radio stations —
// without Home Assistant resolving anything first. It is the same track as any other: a turn ducks
// it, the buttons set its level, and the media player reports it.
func (p *Player) PlayURL(url string) {
	p.ours()
	p.stream.Play(url)
}

// PlayURLChecked is PlayURL, waiting up to within for the stream to make a sound: nil once it has, or
// why it did not (Stream.PlayChecked).
func (p *Player) PlayURLChecked(url string, within time.Duration) error {
	p.ours()
	err := p.stream.PlayChecked(url, within)
	if IsUnplayable(err) {
		// One the music library can still play: it converts it and plays it here.
		if lerr := viaLibrary(url, nil); !errors.Is(lerr, errNoLibrary) {
			return lerr
		}
	}
	return err
}

// PlayTitledChecked is PlayURLChecked for something that is not a station, like a news update: it plays
// once and ends, named title on the screen, and is never handed to the music library.
func (p *Player) PlayTitledChecked(url string, title Title, within time.Duration) error {
	p.ours()
	return p.stream.PlayTitledChecked(url, &title, within)
}

// ours marks what is about to play as this player's own, so a play or a pause goes to its own stream
// rather than to a remote that has let go. Every path that starts local audio has to say so: remoteLast
// is what decides where a transport command goes, and one left set sends the pause to a session that is
// gone, which is a dead pause button on a phone over Bluetooth.
//
// A remote still holding the speaker is the other half of it. Two tracks take turns here, and the remote
// one does not come back when this one ends - but it is still holding the room, and a room playing along
// with the house has to leave the group before anything of its own starts, or the house goes with it.
func (p *Player) ours() {
	p.settleGen.Add(1)
	p.remoteLast.Store(false)
	p.endAddon()
	// A title is for the next play_media; anything else starting first was not it (title.go).
	p.nextTitle.Store(nil)
	if p.remote.playing() {
		p.OnTakeOver.Emit(struct{}{})
	}
}

// PlayReceived plays audio a remote is sending (a phone using the device as a Bluetooth speaker) as a
// track: it replaces what was playing, and a turn ducks or pauses it like anything else.
func (p *Player) PlayReceived(name string, src PCMSource, rate, channels int) {
	p.ours()
	p.stream.PlayPCM(name, src, rate, channels)
}

// Speaking is whether a reply or an announcement is sounding now: how something that asked Home
// Assistant to say words here can tell they have been said.
func (p *Player) Speaking() bool { return p.speaking.Load() }

// PlayNamed starts url as a track named title, for a program on the device that may later act on its
// own track and no other (an add-on's audio, feature/addonhost): Loaded is title, the same pointer, for
// as long as that track is the one loaded. It plays once and ends, is never handed to the music
// library, and is fetched guarded (Stream.PlayGuarded): never from the device itself.
func (p *Player) PlayNamed(url string, title *Title) {
	p.ours()
	p.stream.PlayGuarded(url, title)
}

// Loaded is the title the loaded track was started with, nil when it was given none or nothing is
// loaded.
func (p *Player) Loaded() *Title { return p.stream.Title() }

// Named is what the track started with title is doing while it is the one loaded (Stream.Named).
func (p *Player) Named(title *Title) (paused, heard bool, at time.Duration, ok bool) {
	return p.stream.Named(title)
}

// Receiving names what is being played from a remote, empty when nothing is.
func (p *Player) Receiving() string {
	if a := p.addon.Load(); a != nil {
		return a.from
	}
	return p.stream.Receiving()
}

// ReceivedAudibleAt is when a received track last sent something audible (Stream.ReceivedAudibleAt).
func (p *Player) ReceivedAudibleAt() time.Time { return p.stream.ReceivedAudibleAt() }

// Heard is how far into the received track named name the room has heard, and whether that track is
// the one loaded now (Stream.Heard).
func (p *Player) Heard(name string) (time.Duration, bool) { return p.stream.Heard(name) }

// receivedTrack is a receiver's song, the display name for its source when it gave one (Source), and
// the received track it is about (From).
type receivedTrack struct{ From, Source, Title, Artist, Album string }

// SetReceivedTrack takes what a receiver says it is playing, for the received track named from. An
// empty title means it names nothing now.
func (p *Player) SetReceivedTrack(from, title, artist, album string) {
	p.SetReceivedTrackAs(from, "", title, artist, album)
}

// SetReceivedTrackAs is SetReceivedTrack with source naming what Now Playing and Home Assistant's
// now_playing_source sensor call the sender (for example techo5:source="Plex" over DLNA), while
// Receiving() keeps from as the receiver's identity.
func (p *Player) SetReceivedTrackAs(from, source, title, artist, album string) {
	p.recvTrack.Store(receivedTrack{From: from, Source: source, Title: title, Artist: artist, Album: album})
	p.refresh()
}

// received is the received track playing now and what was last said of one: an add-on's carries its own
// names (addon.go), so they come and go with it.
func (p *Player) received() (from string, t receivedTrack) {
	if a := p.addon.Load(); a != nil {
		return a.from, receivedTrack{From: a.from, Source: a.names.Source, Title: a.names.Title, Artist: a.names.Artist, Album: a.names.Album}
	}
	t, _ = p.recvTrack.Load().(receivedTrack)
	return p.stream.Receiving(), t
}

// ReceivedSource is the display name the receiver playing now gave for its source, or from when none
// was given; empty when nothing is being received.
func (p *Player) ReceivedSource() string {
	from, t := p.received()
	if from == "" {
		return ""
	}
	if t.From == from && t.Source != "" {
		return t.Source
	}
	return from
}

// ReceivedTrack is what the receiver playing now said it is playing, if anything: only while its own
// track is the one playing, so a name from an AirPlay session over does not stand for the next.
func (p *Player) ReceivedTrack() (from, title, artist, album string) {
	from, t := p.received()
	if from == "" || t.From != from {
		return from, "", "", ""
	}
	return from, t.Title, t.Artist, t.Album
}

// refresh tells Home Assistant what the player is doing. Anything that displaces the noise — a track,
// a stop, the action button — clears both entities, rather than leaving them naming a sound nobody can
// hear.
//
// What the room plays changes through here - the stream's tracks starting, pausing and ending, a
// receiver's or a remote's song, a remote taking or giving back the speaker - which is why OnNowPlaying
// fires from it rather than from each of them. Two things do not: a remote going (RemoteGone fires it
// itself), and a held track running out of time, which nothing marks.
func (p *Player) refresh() {
	p.mp.SetState(p.state())

	if len(p.stream.Noise()) == 0 {
		for _, sel := range p.layers {
			sel.Set(noiseOff)
		}
	}
	p.OnNowPlaying.Emit(struct{}{})
}

func (p *Player) state() esphome.MediaPlayerState {
	playing, paused := p.Playing()

	// A stream this player is carrying is somebody else's, and what the remote says it is doing is the
	// truth about the room: this player has nothing of its own to report about it. A remote holding the
	// speaker without playing is not that, or a station playing underneath a paused one would be
	// reported to Home Assistant as paused.
	if p.Carried() {
		playing, paused = p.CarriedState()
	}

	switch {
	case playing || p.speaking.Load():
		return esphome.MediaPlayerPlaying
	case paused:
		return esphome.MediaPlayerPaused
	default:
		return esphome.MediaPlayerIdle
	}
}

// Set applies a level and remembers it.
func (p *Player) Set(step int) {
	applied := p.apply(step, true)
	if err := config.Set().Speaker().Volume(applied); err != nil {
		slog.Error("saving volume failed", "err", err)
	}
}

// SetUnsaved applies a level as Set does, without saving it, for a caller whose levels come in bursts:
// each save rewrites the settings file on the flash. SaveVolume stores it once it has settled.
func (p *Player) SetUnsaved(step int) { p.apply(step, true) }

// SaveVolume remembers the level the player is at.
func (p *Player) SaveVolume() {
	if err := config.Set().Speaker().Volume(p.Volume()); err != nil {
		slog.Error("saving volume failed", "err", err)
	}
}

// apply drives the speaker and reports the step it settled on. tell is false when nothing happened that
// anyone needs to see or read about, which is a restore: the arc is a response to being turned up, not a
// readout of the current level.
func (p *Player) apply(step int, tell bool) int {
	step = max(0, min(step, VolumeSteps))
	p.step.Store(int32(step))

	p.mp.SetVolume(float32(step) / VolumeSteps)
	if p.vol != nil {
		p.vol.Set(float32(step))
	}
	// Muted, the level moves but the speaker stays silent: Home Assistant still says muted, and only
	// an unmute makes it audible again, at whatever level it has reached by then.
	p.toSpeaker()
	p.OnLevel.Emit(step)
	if !tell {
		return step
	}

	p.show(step)
	p.OnVolume.Emit(step)
	slog.Info("volume", "step", step, "of", VolumeSteps)
	return step
}

// toSpeaker puts the level on the speaker: the one held for an alarm's music, or nothing while muted,
// or the volume.
func (p *Player) toSpeaker() {
	switch h := p.alarmStep.Load(); {
	case h > 0:
		speakerVolume(int(h - 1))
	case p.muted.Load():
		speakerVolume(0)
	default:
		speakerVolume(p.Volume())
	}
}

// speakerVolume sets the speaker's level; a variable for the tests.
var speakerVolume = func(step int) { speaker.Get().SetVolume(step) }

// HoldVolume plays what plays here at step, whatever the volume and the mute say, until release: an
// alarm's music, which rings at the ring volume (#651). The volume is not changed, saved or shown, so
// Home Assistant goes on reading the one it set; a change to it while held is kept, and heard once
// release puts the speaker back to it. release may be called more than once.
func (p *Player) HoldVolume(step int) (release func()) {
	step = max(0, min(step, VolumeSteps))
	p.alarmStep.Store(int32(step) + 1)
	p.toSpeaker()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.alarmStep.Store(0)
			p.toSpeaker()
		})
	}
}

// Mute drops the output without losing the level it was at.
func (p *Player) Mute(muted bool) {
	p.muted.Store(muted)
	p.mp.SetMuted(muted)
	p.toSpeaker()
	p.OnMute.Emit(muted)
}

// Muted reports whether the speaker is muted (Mute): the level is kept, and nothing is heard.
func (p *Player) Muted() bool { return p.muted.Load() }

// NoisePlaying reports whether what this player plays is noise it generates (Noise), a bed to sleep or
// work to rather than music somebody would turn down.
func (p *Player) NoisePlaying() bool { return len(p.stream.Noise()) > 0 }

// Adjust moves the level by a step and says so, which is what the buttons and Home Assistant's own
// up and down both do.
func (p *Player) Adjust(delta int) {
	// Somebody reaching for the volume wants to hear it: a speaker muted from Home Assistant and
	// forgotten comes back with the press, as on any speaker.
	if p.muted.Load() {
		p.Mute(false)
	}
	p.Set(p.Volume() + delta)
	speaker.Sound().Chime(speaker.VolumeSound())
}

// show lights the level as a clockwise arc, the leading segment dimmed by the fraction of a segment
// the level does not fill. It takes its own claim each time and lets it expire, which is what puts
// back whatever was underneath — including a conversation that is still running.
func (p *Player) show(step int) {
	frame := led.Volume(float64(step) / VolumeSteps)
	led.Get().Claim(led.PriorityNotice).PaintFor(frame, volumeFlash)
}

// endRepeat is whether e is a held volume button repeating past the end of the range, where a step
// changes nothing: it is let go by, so the hold goes quiet at the top or the bottom rather than chiming,
// telling Home Assistant and flashing the ring five times a second until it lifts. The press itself
// still chimes there once, as a tap does, so the end is heard. The settings screen's held + and − stop
// the same way.
func endRepeat(e buttons.Event, step int) bool {
	if e.Kind != buttons.Repeat {
		return false
	}
	return (e.Name == buttons.VolumeUp && step >= VolumeSteps) || (e.Name == buttons.VolumeDown && step <= 0)
}

// Volume is the current level in steps, 0..VolumeSteps.
func (p *Player) Volume() int { return int(p.step.Load()) }
