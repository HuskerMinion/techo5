package media

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// A stop sent as an announcement (openHAB, after each reply) leaves the music alone, whatever plays it,
// and is not counted as somebody stopping it; the same stop without the flag still ends it
// (techo5-dot#120).
func TestAnAnnouncementsStopLeavesTheMusic(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	stop := func(p *Player, announcement bool) {
		p.command(esphome.MediaCommand{HasCommand: true, Command: esphome.MediaPlayerStop,
			HasAnnouncement: announcement, Announcement: announcement})
	}
	newPlayer := func() *Player {
		return &Player{stream: NewStream(speaker.NewDriver(speaker.New()), speaker.New(), func() {}, func(string) {}),
			mp: &esphome.MediaPlayer{}}
	}
	for name, c := range map[string]struct {
		start func(t *testing.T, p *Player)
		// pauses is whether a plain stop pauses it for its server rather than ending it.
		pauses bool
	}{
		"a received track": {start: func(t *testing.T, p *Player) {
			p.stream.start(&track{item: "Spotify", received: true})
		}},
		"a station": {start: func(t *testing.T, p *Player) { p.stream.Play(station(t, nil)) }},
		"a station paused": {start: func(t *testing.T, p *Player) {
			p.stream.Play(station(t, nil))
			p.stream.Pause()
		}},
		"a remote's track": {pauses: true, start: func(t *testing.T, p *Player) {
			rel := p.remote.take()
			t.Cleanup(func() { p.remote.letGo(rel) })
			p.ExternalTrack("Africa", "Toto", "Toto IV")
			p.RemoteState("playing")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlayer()
			defer p.stream.Stop()
			stopped := 0
			p.OnStop.Listen(func(struct{}) { stopped++ })
			var asked []Transport
			p.OnTransport.Listen(func(tr Transport) { asked = append(asked, tr) })
			c.start(t, p)
			wasPlaying, wasPaused := p.ScreenState()
			if !wasPlaying && !wasPaused {
				t.Fatal("nothing is playing to begin with")
			}

			stop(p, true)
			if playing, paused := p.ScreenState(); playing != wasPlaying || paused != wasPaused {
				t.Errorf("an announcement's stop left it playing=%v paused=%v, was %v %v", playing, paused, wasPlaying, wasPaused)
			}
			if stopped != 0 || len(asked) != 0 || p.StopCount() != 0 || p.stoppedAt.Load() != 0 {
				t.Errorf("an announcement's stop was taken for one of the music: told %d, asked %v, counted %d, timed %d",
					stopped, asked, p.StopCount(), p.stoppedAt.Load())
			}

			stop(p, false)
			if p.StopCount() != 1 {
				t.Errorf("a plain stop counted %d, want 1", p.StopCount())
			}
			if c.pauses {
				if len(asked) != 1 || asked[0] != TransportPause {
					t.Errorf("a plain stop asked its server %v, want a pause", asked)
				}
			} else if playing, paused := p.ScreenState(); playing || paused {
				t.Errorf("a plain stop left it playing=%v paused=%v", playing, paused)
			}
		})
	}
}

// It ends the announcement playing, and nothing that has taken the speaker since.
func TestAnAnnouncementsStopEndsTheAnnouncement(t *testing.T) {
	p, s := receivedPlayer("Spotify (under an announcement)")
	defer s.Stop()
	say := func(name string) *speaker.Claim {
		return speaker.Sound().ClaimSpeech(name, func(ctx context.Context, _ *speaker.Player) error {
			<-ctx.Done()
			return ctx.Err()
		})
	}
	stop := esphome.MediaCommand{HasCommand: true, Command: esphome.MediaPlayerStop, HasAnnouncement: true, Announcement: true}

	said := say("announce")
	p.announced.Store(said)
	p.command(stop)
	select {
	case <-said.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the announcement plays on")
	}
	if playing, _ := s.Playing(); !playing {
		t.Error("the music under it stopped too")
	}

	reply := say("reply")
	defer speaker.Sound().End(reply)
	p.command(stop)
	time.Sleep(50 * time.Millisecond)
	if reply.Finished() || reply.Stopped() {
		t.Error("a late stop for an announcement that is over cut the reply off")
	}
}
