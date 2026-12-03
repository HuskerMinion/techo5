package media

import (
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// Home Assistant's stop with nothing of the player's own playing or paused is a stop like one here:
// what would start something again in a moment (a dropped station's put-back) is told (OnStop).
func TestHomeAssistantsStopWithNothingPlayingIsAStop(t *testing.T) {
	d := speaker.NewDriver(speaker.New())
	p := &Player{stream: NewStream(d, speaker.New(), func() {}, func(string) {}), mp: &esphome.MediaPlayer{}}
	stopped := 0
	p.OnStop.Listen(func(struct{}) { stopped++ })
	p.command(esphome.MediaCommand{HasCommand: true, Command: esphome.MediaPlayerStop})
	if stopped != 1 {
		t.Errorf("a stop from Home Assistant with nothing playing was told %d times, want once", stopped)
	}
}

// Home Assistant's stop ends a local stream or radio station back to idle rather than leaving it paused
// on the clock (#847), while a remote or held track (Music Assistant over Sendspin) is paused so its
// queue stays resumable.
func TestHomeAssistantsStopEndsOwnStreamAndPausesRemote(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	radio := station(t, nil)
	d := speaker.NewDriver(speaker.New())
	p := &Player{stream: NewStream(d, speaker.New(), func() {}, func(string) {}), mp: &esphome.MediaPlayer{}}
	defer p.stream.Stop()

	stopped := 0
	p.OnStop.Listen(func(struct{}) { stopped++ })

	for _, pauseFirst := range []bool{false, true} {
		p.stream.Play(radio)
		if pauseFirst {
			p.stream.Pause()
		}
		before := stopped
		p.command(esphome.MediaCommand{HasCommand: true, Command: esphome.MediaPlayerStop})
		if playing, paused := p.Playing(); playing || paused {
			t.Fatalf("pauseFirst=%v: local stream still playing=%v paused=%v after media_stop", pauseFirst, playing, paused)
		}
		if sPlaying, sPaused := p.ScreenState(); sPlaying || sPaused {
			t.Fatalf("pauseFirst=%v: ScreenState=(%v,%v), want (false,false)", pauseFirst, sPlaying, sPaused)
		}
		if st := p.state(); st != esphome.MediaPlayerIdle {
			t.Fatalf("pauseFirst=%v: state=%v, want MediaPlayerIdle", pauseFirst, st)
		}
		if stopped != before+1 {
			t.Fatalf("pauseFirst=%v: OnStop emitted %d times, want %d", pauseFirst, stopped, before+1)
		}
	}

	// Remote track (Music Assistant over Sendspin): media_stop forwards TransportPause and does not emit OnStop.
	var gotTransport []Transport
	p.OnTransport.Listen(func(tr Transport) { gotTransport = append(gotTransport, tr) })
	rel := p.remote.take()
	p.ExternalTrack("Africa", "Toto", "Toto IV")
	p.RemoteState("playing")
	before := stopped
	p.command(esphome.MediaCommand{HasCommand: true, Command: esphome.MediaPlayerStop})
	if len(gotTransport) != 1 || gotTransport[0] != TransportPause {
		t.Fatalf("remote track media_stop sent %v, want [TransportPause]", gotTransport)
	}
	if stopped != before {
		t.Fatalf("remote track media_stop emitted OnStop (%d -> %d)", before, stopped)
	}

	// Held remote track: media_stop keeps the hold without emitting OnStop.
	p.remote.letGo(rel)
	p.RemoteState("idle")
	p.held.Store(heldTrack{remoteTrack: remoteTrack{Title: "Song"}, at: time.Now()})
	p.command(esphome.MediaCommand{HasCommand: true, Command: esphome.MediaPlayerStop})
	if _, _, _, ok := p.Held(); !ok {
		t.Fatal("held remote track was dropped by Home Assistant media_stop")
	}
	if stopped != before {
		t.Fatalf("held track media_stop emitted OnStop (%d -> %d)", before, stopped)
	}
}
