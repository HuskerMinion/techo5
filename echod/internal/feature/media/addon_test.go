package media

import (
	"sync/atomic"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
)

// An add-on's track replaces what the player had, stands as the received track with the host's word for
// its state, hears the transport at once and has the add-on asked after, and ends on a stop or when other
// music takes over, which the host is told.
func TestAnAddonTrack(t *testing.T) {
	const from = AddonPrefix + "player"
	p, s := receivedPlayer("AirPlay (before an add-on)")
	p.mp = &esphome.MediaPlayer{}

	asked := make(chan Transport, 8)
	var pressed []Transport // heard as the command is given, before the add-on is asked
	ended := 0
	set := func(playing bool) {
		if p.UpdateAddonTrack(from, AddonNames{Title: "song"}, playing) {
			return
		}
		p.SetAddonTrack(from, AddonNames{Title: "song"}, playing, func(t Transport) func() {
			pressed = append(pressed, t)
			return func() { asked <- t }
		}, func() { ended++ })
	}
	want := func(w Transport) {
		t.Helper()
		if got := (&sender{asked: asked}).next(t); got != w {
			t.Fatalf("asked %v, want %v", got, w)
		}
	}
	state := func(playing, paused bool) {
		t.Helper()
		if a, b := p.ScreenState(); a != playing || b != paused {
			t.Fatalf("state %v %v, want %v %v", a, b, playing, paused)
		}
	}

	set(true)
	if s.Receiving() != "" || p.Receiving() != from || !p.SkipReaches() {
		t.Fatal("the add-on's track did not take over")
	}
	state(true, false)

	p.Transport(TransportToggle)
	if len(pressed) != 1 || pressed[0] != TransportPause {
		t.Fatalf("the pause was not heard at once: %v", pressed)
	}
	want(TransportPause)
	state(true, false) // until the host says it is paused
	set(false)
	state(false, true)

	p.Transport(TransportToggle)
	want(TransportPlay)
	state(false, true) // paused until the host says it plays
	set(true)
	state(true, false)

	p.Transport(TransportNext)
	want(TransportNext)

	p.Transport(TransportStop)
	want(TransportStop)
	if p.Receiving() != "" {
		t.Fatal("the stop left the track")
	}

	if ended != 0 {
		t.Fatal("a stop was told as other music")
	}

	set(true)
	p.ours()
	if p.Receiving() != "" || ended != 1 {
		t.Fatalf("other music did not end the track and say so: %q, %d", p.Receiving(), ended)
	}
	(&sender{asked: asked}).none(t)
}

// The add-on's track is named before it stands: nothing told of it is without its title, and its coming
// up ends the track loaded as anything else taking the speaker does, replaced rather than stopped.
func TestAnAddonTrackIsNamedFirstAndReplaces(t *testing.T) {
	const from = AddonPrefix + "player"
	p, s := receivedPlayer("AirPlay (before a named add-on)")
	p.mp = &esphome.MediaPlayer{}
	s.changed = p.refresh
	var how []End
	s.namedEnd = func(_ *Title, h End) { how = append(how, h) }
	s.start(&track{item: "a message", title: &Title{}})

	var told []string
	p.OnNowPlaying.Listen(func(struct{}) {
		if f, title, _, _ := p.ReceivedTrack(); f == from {
			told = append(told, title)
		}
	})
	p.SetAddonTrack(from, AddonNames{Source: "Player", Title: "song"}, true, nil, nil)
	if len(told) == 0 || told[0] != "song" {
		t.Errorf("first told of the add-on's track as %q, want its title at once", told)
	}
	if len(how) != 1 || how[0] != EndReplaced {
		t.Errorf("the track loaded ended as %v, want replaced", how)
	}
	if p.ReceivedSource() != "Player" {
		t.Errorf("source %q", p.ReceivedSource())
	}
}

// An add-on's track left paused for stoppedFor ends, and the host is told; the time counts from the
// pause, not from the last set, and a track played again meanwhile is left alone, also by a pause's time
// that ran out as it was played.
func TestAnAddonTrackLeftPausedEnds(t *testing.T) {
	const from = AddonPrefix + "player"
	p, _ := receivedPlayer("AirPlay (before a paused add-on)")
	p.mp = &esphome.MediaPlayer{}
	was := addonStoppedFor
	addonStoppedFor = time.Hour
	t.Cleanup(func() { addonStoppedFor = was })
	var ended atomic.Int32
	set := func(playing bool) {
		if p.UpdateAddonTrack(from, AddonNames{Title: "song"}, playing) {
			return
		}
		p.SetAddonTrack(from, AddonNames{Title: "song"}, playing, nil, func() { ended.Add(1) })
	}
	set(false)
	since := p.addon.Load().paused
	if since.IsZero() {
		t.Fatal("a paused track does not know since when")
	}
	time.Sleep(2 * time.Millisecond)
	set(false) // the same pause, named again
	if got := p.addon.Load().paused; !got.Equal(since) {
		t.Error("a set while paused started the time anew")
	}
	set(true)
	p.addonPausedOut(from, since)
	if p.Receiving() != from || ended.Load() != 0 {
		t.Fatal("a pause long over ended a track that plays again")
	}
	addonStoppedFor = 50 * time.Millisecond
	set(false)
	for end := time.Now().Add(10 * time.Second); ended.Load() == 0 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if p.Receiving() != "" || ended.Load() != 1 {
		t.Fatalf("left paused: still %q, the host told %d times", p.Receiving(), ended.Load())
	}
}

// The time a paused add-on's track has left is one timer, stopped when the track plays again, is replaced
// or cleared, or ends.
func TestAnAddonTracksPauseTimerIsStopped(t *testing.T) {
	const from = AddonPrefix + "player"
	p, _ := receivedPlayer("AirPlay (before an add-on's pause timer)")
	p.mp = &esphome.MediaPlayer{}
	set := func(from string, playing bool) {
		if p.UpdateAddonTrack(from, AddonNames{Title: "song"}, playing) {
			return
		}
		p.SetAddonTrack(from, AddonNames{Title: "song"}, playing, func(Transport) func() { return func() {} }, nil)
	}
	for name, end := range map[string]func(){
		"played again":         func() { set(from, true) },
		"another add-on's":     func() { set(AddonPrefix+"other", true) },
		"cleared":              func() { p.ClearAddonTrack(from) },
		"ended by other music": p.ours,
		"stopped":              p.Stop,
	} {
		set(from, false)
		out := p.addon.Load().out
		set(from, false)
		if again := p.addon.Load().out; out == nil || again != out {
			t.Fatalf("%s: a set while paused did not keep the one timer", name)
		}
		end()
		if out.Stop() {
			t.Errorf("%s: the pause's timer was left running", name)
		}
		p.ClearAddonTrack(AddonPrefix + "other")
	}
}

// A set and other music at the same moment: whichever comes first, an add-on's track that was ended is not
// put back by an update.
func TestAnAddonTrackEndedIsNotUpdatedBack(t *testing.T) {
	const from = AddonPrefix + "player"
	p, _ := receivedPlayer("AirPlay (over an add-on)")
	p.mp = &esphome.MediaPlayer{}
	for i := range 2000 {
		var ended atomic.Int32
		p.SetAddonTrack(from, AddonNames{Title: "song"}, i%2 == 0, nil, func() { ended.Add(1) })
		var stop atomic.Bool
		running, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for j := 0; !stop.Load(); j++ {
				p.UpdateAddonTrack(from, AddonNames{Title: "next"}, j%2 == 0)
				if j == 0 {
					close(running)
				}
			}
		}()
		<-running
		p.LetGo(p.External())
		stop.Store(true)
		<-done
		if a := p.addon.Load(); a != nil || ended.Load() != 1 {
			t.Fatalf("round %d: up %v, the host told %d times", i, a != nil, ended.Load())
		}
	}
}

// The time a paused track has left runs out while the add-on names it again and again: it ends.
func TestAnAddonTracksPauseEndsUnderSets(t *testing.T) {
	const from = AddonPrefix + "player"
	p, _ := receivedPlayer("AirPlay (before an add-on named again)")
	p.mp = &esphome.MediaPlayer{}
	for i := range 2000 {
		p.SetAddonTrack(from, AddonNames{Title: "song"}, false, nil, nil)
		at := p.addon.Load().paused
		running, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for j := range 50 {
				if !p.UpdateAddonTrack(from, AddonNames{Title: "song"}, false) {
					break
				}
				if j == 0 {
					close(running)
				}
			}
		}()
		<-running
		p.addonPausedOut(from, at)
		<-done
		if p.addon.Load() != nil {
			t.Fatalf("round %d: the paused track is still up", i)
		}
	}
}

// Another sender's play does not drop an add-on's pause that waits to be asked.
func TestAnAddonsPauseIsAskedWhateverComesNext(t *testing.T) {
	p, _ := receivedPlayer("AirPlay (after an add-on's pause)")
	p.mp = &esphome.MediaPlayer{}
	first, asked := make(chan struct{}), make(chan Transport, 4)
	p.SetAddonTrack(AddonPrefix+"player", AddonNames{Title: "song"}, true, func(t Transport) func() {
		return func() {
			if t == TransportNext {
				<-first
			}
			asked <- t
		}
	}, nil)
	p.Transport(TransportNext) // slow to answer
	p.Pause()                  // waits for it
	p.External()
	p.toSender.put(TransportPlay, func() {})
	close(first)
	for _, want := range []Transport{TransportNext, TransportPause} {
		select {
		case got := <-asked:
			if got != want {
				t.Fatalf("asked %v, want %v", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%v was never asked", want)
		}
	}
}

// An add-on's track over Music Assistant's (a remote's): its page's buttons, Home Assistant's and a spoken
// stop are the add-on's for as long as it is up, paused too, whether the remote was paused, or still says
// it plays because it could not be stopped. The remote itself is stopped by StopRemote only, and one that
// starts anew has the room again.
func TestAnAddonTrackOverARemote(t *testing.T) {
	const from = AddonPrefix + "player"
	for _, remote := range []string{"paused", "playing"} {
		t.Run(remote, func(t *testing.T) {
			p := &Player{stream: quietStream(), mp: &esphome.MediaPlayer{}}
			var toRemote []Transport
			p.OnTransport.Listen(func(c Transport) { toRemote = append(toRemote, c) })
			p.External()
			p.RemoteState(remote)
			if !p.Carried() {
				t.Fatal("the remote does not have the room to begin with")
			}

			var pressed []Transport
			p.SetAddonTrack(from, AddonNames{Title: "song"}, true, func(c Transport) func() {
				pressed = append(pressed, c)
				return func() {}
			}, nil)
			press := func(name string, do func(), want Transport) {
				t.Helper()
				pressed = nil
				do()
				if len(pressed) != 1 || pressed[0] != want {
					t.Errorf("%s: the add-on heard %v, want %v", name, pressed, want)
				}
			}
			is := func(playing, paused bool) {
				t.Helper()
				if a, b := p.ScreenState(); a != playing || b != paused || p.Carried() {
					t.Errorf("state %v %v, carried %v; want %v %v of the add-on's", a, b, p.Carried(), playing, paused)
				}
			}
			is(true, false)
			press("a spoken stop", p.PauseAudible, TransportPause)
			p.UpdateAddonTrack(from, AddonNames{Title: "song"}, false)
			is(false, true)
			press("play", func() { p.Transport(TransportToggle) }, TransportPlay)
			press("Home Assistant's play", func() { p.fromHA(TransportPlay) }, TransportPlay)
			press("next", func() { p.Transport(TransportNext) }, TransportNext)
			p.UpdateAddonTrack(from, AddonNames{Title: "song"}, true)
			if len(toRemote) != 0 {
				t.Fatalf("the remote was asked %v for the add-on's track", toRemote)
			}

			// The room leaving the remote: one that plays is stopped, and the add-on is not.
			pressed = nil
			p.StopRemote()
			if want := remote == "playing"; (len(toRemote) == 1 && toRemote[0] == TransportStop) != want || len(toRemote) > 1 {
				t.Errorf("the remote was asked %v; a stop wanted: %v", toRemote, want)
			}
			if len(pressed) != 0 || p.Receiving() != from {
				t.Errorf("stopping the remote reached the add-on: %v, up %q", pressed, p.Receiving())
			}

			p.External()
			p.RemoteState("playing")
			if p.Receiving() != "" || !p.Carried() {
				t.Error("a remote that starts anew does not have the room")
			}
		})
	}
}

// StopRemote with no remote here asks for nothing, and leaves this player's own track alone.
func TestStopRemoteWithNoRemote(t *testing.T) {
	p := &Player{stream: localStream(false), mp: &esphome.MediaPlayer{}}
	p.OnTransport.Listen(func(c Transport) { t.Errorf("asked %v", c) })
	p.StopRemote()
	if playing, _ := p.Playing(); !playing {
		t.Error("the station was stopped")
	}
}
