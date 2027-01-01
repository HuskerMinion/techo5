package addonhost

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// trackPlayer is the media player's side: the add-on track it was last told, and its own track, a station
// on the arbiter, which an add-on's track ends and which ends an add-on's.
type trackPlayer struct {
	arb     *speaker.Arbiter
	station *otherMusic

	mu      sync.Mutex
	from    string
	playing bool
	title   string
	source  string
	ended   func()
	own     bool
}

func (p *trackPlayer) SetAddonTrack(from string, names media.AddonNames, playing bool, _ func(media.Transport) func(), ended func()) {
	p.mu.Lock()
	own := p.own && p.from != from
	if own {
		p.own = false
	}
	p.from, p.title, p.source, p.playing, p.ended = from, names.Title, names.Source, playing, ended
	p.mu.Unlock()
	if own {
		p.arb.Gave(p.station)
	}
}

func (p *trackPlayer) UpdateAddonTrack(from string, names media.AddonNames, playing bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.from != from {
		return false
	}
	p.title, p.source, p.playing = names.Title, names.Source, playing
	return true
}

func (p *trackPlayer) ClearAddonTrack(from string) {
	p.mu.Lock()
	if p.from == from {
		p.from = ""
	}
	p.mu.Unlock()
}

// playOwn starts the device's own station, as media.Player.ours and its stream do.
func (p *trackPlayer) playOwn() {
	p.mu.Lock()
	ended := p.ended
	if p.from == "" {
		ended = nil
	}
	p.from, p.own = "", true
	p.mu.Unlock()
	if ended != nil {
		ended()
	}
	p.arb.Took(p.station)
}

func (p *trackPlayer) shown() (title string, playing bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.from == "" {
		return "", false
	}
	return p.title, p.playing
}

type otherMusic struct{}

func (*otherMusic) Suspend() {}
func (*otherMusic) Resume()  {}
func (*otherMusic) Duck(int) {}
func (*otherMusic) Requeue() {}

// trackRig is an add-on's audio on an arbiter, with its track and a media player to show it: an arbiter
// and a player of its own, or the device's.
type trackRig struct {
	t     *testing.T
	arb   *speaker.Arbiter
	c     *track
	p     *trackPlayer
	first *rigConn
	on    chan bool // first's
	shown func() (title string, playing bool)

	mu sync.Mutex
	ok bool
	as func() // called while a command is asked, before the add-on's answer
}

// rigIdle is the idle time of the rig's audio, and rigWait how long a test waits for what it expects:
// room for a slow machine under the race detector.
const (
	rigIdle = 500 * time.Millisecond
	rigWait = 5 * time.Second
)

// rigConn is one audio.sock connection: a loud tone while on, until it is closed.
type rigConn struct {
	pa   *panelAudio
	on   chan bool
	once sync.Once
	end  func()
}

func (k *rigConn) close() { k.once.Do(k.end) }

func newTrackRig(t *testing.T, ok bool) *trackRig {
	arb := &speaker.Arbiter{}
	p := &trackPlayer{arb: arb, station: &otherMusic{}}
	op := devicePlayer
	devicePlayer = func() nowPlayingPlayer { return p }
	t.Cleanup(func() { devicePlayer = op })
	g := newRig(t, ok, arb)
	g.p, g.shown = p, p.shown
	return g
}

// realPlayer is the device's own media player, and knows when the last play, pause or stop it asked of the
// add-on is answered: the last is never dropped for a later one, and is run after those before it.
type realPlayer struct {
	*media.Player
	asked atomic.Pointer[chan struct{}]
}

func (p *realPlayer) SetAddonTrack(from string, names media.AddonNames, playing bool, ctl func(media.Transport) func(), ended func()) {
	p.Player.SetAddonTrack(from, names, playing, func(t media.Transport) func() {
		do := ctl(t)
		if t == media.TransportNext || t == media.TransportPrevious {
			return do
		}
		done := make(chan struct{})
		p.asked.Store(&done)
		return func() {
			defer close(done)
			do()
		}
	}, ended)
}

// newRealTrackRig is the rig on the device's own media player and arbiter.
func newRealTrackRig(t *testing.T, ok bool) *trackRig {
	p := &realPlayer{Player: media.Get()}
	op := devicePlayer
	devicePlayer = func() nowPlayingPlayer { return p }
	t.Cleanup(func() { devicePlayer = op })
	g := newRig(t, ok, speaker.Sound().Backgrounds())
	g.shown = func() (string, bool) {
		from, title, _, _ := media.Get().ReceivedTrack()
		if from != media.AddonPrefix+"player" {
			return "", false
		}
		playing, _ := media.Get().Playing()
		return title, playing
	}
	t.Cleanup(func() {
		p.Stop() // asks the add-on to stop, on a goroutine of the player's
		if done := p.asked.Load(); done != nil {
			<-*done
		}
	})
	return g
}

func newRig(t *testing.T, ok bool, arb *speaker.Arbiter) *trackRig {
	g := &trackRig{t: t, arb: arb, ok: ok}
	oa, od, or := attachPanelAudio, detachPanelAudio, resumePanelAudio
	attachPanelAudio = func(pa *panelAudio) { g.arb.Took(pa) }
	detachPanelAudio = func(pa *panelAudio) { g.arb.Gave(pa) }
	resumePanelAudio = func(*panelAudio) {}
	t.Cleanup(func() { attachPanelAudio, detachPanelAudio, resumePanelAudio = oa, od, or })
	g.c = &track{id: "player", idle: rigIdle, top: func() any { return g.arb.Playing() }, ask: func(string) bool {
		g.mu.Lock()
		ok, as := g.ok, g.as
		g.mu.Unlock()
		if as != nil {
			as()
		}
		return ok
	}}
	t.Cleanup(func() { // after its connections: nothing of the track's tells the player past the test
		g.c.drop()
		for busy := true; busy; time.Sleep(time.Millisecond) {
			g.c.mu.Lock()
			busy = g.c.showing
			g.c.mu.Unlock()
		}
	})
	g.first = g.connect()
	g.on = g.first.on
	return g
}

// connect opens an audio.sock connection for the add-on.
func (g *trackRig) connect() *rigConn {
	pa := newPanelAudio(nil)
	pa.tell, pa.track = func(bool) {}, g.c
	r, w := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		pa.run(context.Background(), r, rigIdle)
	}()
	stop := make(chan struct{})
	k := &rigConn{pa: pa, on: make(chan bool)}
	k.end = func() {
		w.Close()
		<-done
		close(stop)
	}
	go func() { // the source: 20 ms of a loud tone every 20 ms while on
		on := false
		buf := make([]byte, 960*4)
		for i := 0; i < len(buf); i += 2 {
			binary.LittleEndian.PutUint16(buf[i:], 8000)
		}
		tk := time.NewTicker(20 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case on = <-k.on:
			case <-tk.C:
				if on {
					if _, err := w.Write(buf); err != nil {
						return
					}
				}
			}
		}
	}()
	g.t.Cleanup(k.close)
	return k
}

func (g *trackRig) answers(ok bool, as func()) {
	g.mu.Lock()
	g.ok, g.as = ok, as
	g.mu.Unlock()
}

func (g *trackRig) set(title string, playing bool) {
	g.c.put(addonapi.NowPlaying{Title: title, Playing: playing})
}

// press is a button on the device, the add-on asked there and then.
func (g *trackRig) press(t media.Transport) { g.c.press(t)() }

// until waits for what is, called with the track's mu held, to be so.
func (g *trackRig) until(step string, is func() bool) {
	g.t.Helper()
	for end := time.Now().Add(rigWait); ; time.Sleep(5 * time.Millisecond) {
		g.c.mu.Lock()
		ok := is()
		g.c.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(end) {
			g.t.Fatal(step)
		}
	}
}

// settled waits for a set's time to be heard to be over.
func (g *trackRig) settled() {
	g.t.Helper()
	g.until("the set's time to be heard did not end", func() bool { return g.c.unheard == nil })
}

// heard renders as the speaker would and says whether anything sounds within 100 ms.
func (g *trackRig) heard() bool {
	out := make([]int16, 960*2)
	loud := false
	for range 5 {
		if pa, _ := g.arb.Playing().(*panelAudio); pa != nil {
			pa.Render(0, out)
			for _, s := range out {
				loud = loud || s != 0
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return loud
}

// want waits for the track to be shown and the speaker to sound as said.
func (g *trackRig) want(step, title string, playing, sound bool) {
	g.t.Helper()
	g.heard() // let it settle
	for end := time.Now().Add(rigWait); ; {
		got, p := g.shown()
		h := g.heard()
		if got == title && p == playing && h == sound {
			return
		}
		if time.Now().After(end) {
			g.t.Errorf("%s: shown %q playing %v heard %v; want %q %v %v", step, got, p, h, title, playing, sound)
			return
		}
	}
}

// idled waits for the add-on's audio to have been quiet for its idle time after a pause or a stop, which
// lifts the silence.
func (g *trackRig) idled() {
	g.t.Helper()
	for end := time.Now().Add(rigWait); g.c.silenced.Load(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			g.t.Fatal("the audio was not taken as quiet")
		}
	}
}

// released waits for the add-on's quiet connection to have given the speaker back.
func (g *trackRig) released() {
	g.t.Helper()
	for end := time.Now().Add(rigWait); g.arb.Playing() != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			g.t.Fatal("the quiet connection did not give the speaker back")
		}
	}
}

// patient gives a track said to be playing a minute to be heard, and a silence a minute to outlast a
// connection, so that a test sees them last; unheardNow lets that time run out.
func (g *trackRig) patient() {
	g.c.mu.Lock()
	g.c.idle = time.Minute
	g.c.mu.Unlock()
}

func (g *trackRig) unheardNow() {
	g.c.mu.Lock()
	g.c.unheard.Reset(0)
	g.c.mu.Unlock()
}

// The last set is kept and is up from when the audio is heard; a call leaves it, other music takes it off
// until the add-on has the speaker back; a pause the add-on takes silences it at once and leaves it up,
// paused, until a play; a stop ends it; and it goes when the audio ends while it still says playing.
func TestNowPlayingAccepted(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.want("set before the audio", "", false, false)
	g.on <- true
	g.want("audio", "one", true, true)
	g.arb.Suspend()
	g.want("a call", "one", true, false)
	g.arb.Resume()
	g.want("after the call", "one", true, true)

	g.press(media.TransportPause)
	if g.heard() {
		t.Error("heard after a pause, before the add-on stopped")
	}
	g.on <- false
	g.idled()
	g.want("paused, quiet past its idle time", "one", false, false)
	g.press(media.TransportPlay)
	g.set("one", true)
	g.on <- true
	g.want("play", "one", true, true)

	g.press(media.TransportPause) // and play at once, before any quiet, the add-on only answering
	g.press(media.TransportPlay)
	g.set("one", true)
	g.want("pause then play at once", "one", true, true)

	o := &otherMusic{}
	g.arb.Took(o)
	g.want("other music", "", false, false)
	g.set("two", true)
	g.want("a set under other music", "", false, false)
	g.arb.Gave(o)
	g.want("back after other music", "two", true, true)

	g.press(media.TransportNext)
	g.want("a next", "two", true, true)

	g.press(media.TransportStop)
	g.want("stop", "", false, false)
	g.set("three", true)
	g.want("played again in the app", "three", true, true)
	g.c.put(addonapi.NowPlaying{})
	g.want("an empty set", "", false, true)
	g.set("three", true)
	g.want("named again", "three", true, true)
	g.on <- false
	g.want("the audio ended, still said to play", "", false, false)
}

// A pause the add-on refuses ends the track and leaves the audio silent, whatever it names next, until it
// has been quiet for its idle time.
func TestNowPlayingRefused(t *testing.T) {
	g := newTrackRig(t, false)
	g.set("live", true)
	g.on <- true
	g.want("audio", "live", true, true)
	g.press(media.TransportNext)
	g.want("a refused next", "live", true, true)
	g.press(media.TransportPause)
	g.want("refused pause", "", false, false)
	g.set("next song", true)
	g.want("the station goes on and names its next song", "", false, false)
	g.on <- false
	g.idled()
	g.on <- true
	g.want("started again after a quiet moment", "next song", true, true)
}

// A set that says playing and crosses the pause on its way is no new start: the track is shown paused
// while the add-on is asked and after its ok, until the next set that says playing.
func TestNowPlayingCrossing(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.mu.Lock()
	g.as = func() { // the next song was named just before the pause reached the add-on
		g.set("two", true)
		if _, playing := g.p.shown(); playing {
			t.Error("shown playing while the pause is asked")
		}
	}
	g.mu.Unlock()
	g.press(media.TransportPause)
	g.want("a set crossing the pause", "two", false, false)
	g.mu.Lock()
	g.as = nil
	g.mu.Unlock()
	g.set("two", true)
	g.want("played in the app", "two", true, true)
}

// The add-on's track coming up ends the device's own station, so a pause leaves the speaker silent; a
// station started while the track is paused ends the track, which does not come back after it.
func TestNowPlayingOwnStation(t *testing.T) {
	g := newTrackRig(t, true)
	g.p.playOwn()
	g.set("one", true)
	g.on <- true
	g.want("over a station", "one", true, true)
	g.press(media.TransportPause)
	g.on <- false
	g.idled()
	g.want("paused", "one", false, false)
	if p := g.arb.Playing(); p != nil {
		t.Errorf("after the pause %T has the speaker", p)
	}
	g.p.playOwn()
	g.want("a station started while paused", "", false, false)
	g.arb.Gave(g.p.station)
	g.want("the paused track does not come back", "", false, false)
	g.set("one", true)
	g.on <- true
	g.want("played again", "one", true, true)
}

// Another add-on's audio taking the speaker ends a paused track, as other music does.
func TestNowPlayingOtherAddon(t *testing.T) {
	g := newTrackRig(t, true)
	h := &Host{tracks: map[string]*track{"player": g.c}}
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	g.on <- false
	g.idled()
	g.want("paused", "one", false, false)
	h.audioRose("other")
	g.want("another add-on plays", "", false, false)
}

// An add-on that closes its audio before it answers a pause with ok keeps its track, paused.
func TestNowPlayingQuietBeforeTheAnswer(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.answers(true, g.first.close)
	g.press(media.TransportPause)
	g.want("closed its audio, then took the pause", "one", false, false)
}

// The silence a pause asks for is the track's, not the connection's: a new connection after a pause the
// add-on took is not heard while its track shows paused, and a play answered ok is heard and shows
// playing at once, so the next pause reaches it.
func TestNowPlayingSilenceOutlivesTheConnection(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	g.first.close()
	k := g.connect()
	k.on <- true
	g.want("a new connection after the pause", "one", false, false)
	g.press(media.TransportPlay)
	g.want("play, the add-on only answering", "one", true, true)
	g.press(media.TransportPause)
	g.want("paused again", "one", false, false)
}

// A refused pause leaves the audio silent over a new connection too, until the add-on has been away for
// its idle time.
func TestNowPlayingSilenceAfterARefusal(t *testing.T) {
	g := newTrackRig(t, false)
	g.patient()
	g.set("live", true)
	g.on <- true
	g.want("audio", "live", true, true)
	g.press(media.TransportPause)
	g.want("refused pause", "", false, false)
	g.first.close()
	k := g.connect()
	k.on <- true
	g.want("connected again at once", "", false, false)
	k.close()
	g.c.mu.Lock()
	g.c.gone = time.Now().Add(-g.c.idle)
	g.c.mu.Unlock()
	k = g.connect()
	k.on <- true
	g.want("back after its idle time away", "live", true, true)
}

// A connection the add-on has replaced does not take the track down as it ends.
func TestNowPlayingOldConnectionEnding(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	k := g.connect()
	k.on <- true
	g.want("a second connection", "one", true, true)
	g.first.close()
	g.want("the first one ended", "one", true, true)
}

// A pause holds over every connection the add-on has: one left open under a newer one is not heard when
// it has the speaker back, and is heard again after a play.
func TestNowPlayingSilenceOverEveryConnection(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	k := g.connect()
	k.on <- true
	g.want("a second connection", "one", true, true)
	g.press(media.TransportPause)
	k.close()
	g.want("the first one has the speaker back under the pause", "one", false, false)
	g.press(media.TransportPlay)
	g.want("play", "one", true, true)
}

// The track is up while any of the add-on's connections is heard: the newer one ending leaves it to the
// older one.
func TestNowPlayingNewerConnectionEnding(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	k := g.connect()
	k.on <- true
	g.want("a second connection", "one", true, true)
	k.close()
	g.want("the second one ended, the first is heard", "one", true, true)
}

// A silence is lifted for every connection: one silenced before a newer one came is heard after a play.
func TestNowPlayingPlayOverEveryConnection(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	k := g.connect()
	k.on <- true
	g.want("a second connection under the pause", "one", false, false)
	k.on <- false
	for end := time.Now().Add(rigWait); g.arb.Playing() != any(g.first.pa); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the second connection did not give the speaker back")
		}
	}
	g.want("the second one quiet, the first still sending", "one", false, false)
	g.press(media.TransportPlay)
	g.want("play", "one", true, true)
}

// A track said to be playing with nothing heard for the idle time goes: after a play the add-on took and
// sent no audio for, and after a set that says playing.
func TestNowPlayingSaidToPlayUnheard(t *testing.T) {
	g := newTrackRig(t, true)
	g.patient()
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	g.on <- false
	g.idled()
	g.want("paused", "one", false, false)
	g.press(media.TransportPlay)
	g.want("a play the add-on took", "one", true, false)
	g.unheardNow()
	g.want("no audio after the play", "", false, false)

	g.on <- true
	g.want("audio again", "one", true, true)
	g.press(media.TransportPause)
	g.on <- false
	g.idled()
	g.set("one", true)
	g.want("a set that says playing", "one", true, false)
	g.unheardNow()
	g.want("no audio after the set", "", false, false)
}

// A track said to be playing has its whole time to be heard: neither the quiet of the pause before, which
// runs out meanwhile, nor the add-on closing its old connection takes it down sooner.
func TestNowPlayingTimeToBeHeardIsWhole(t *testing.T) {
	g := newTrackRig(t, true)
	g.patient()
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	g.on <- false
	g.press(media.TransportPlay)
	g.released()
	g.want("the quiet of the pause ran out after the play", "one", true, false)
	g.first.close()
	g.want("the old connection closed after the play", "one", true, false)
	k := g.connect()
	k.on <- true
	g.want("the audio came", "one", true, true)
}

// Audio that takes the speaker just as a track's time to be heard runs out keeps the track up.
func TestNowPlayingHeardAsTheTimeRunsOut(t *testing.T) {
	g := newTrackRig(t, true)
	g.patient()
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	g.on <- false
	g.idled()
	g.press(media.TransportPlay)
	g.want("a play the add-on took", "one", true, false)
	// The audio takes the speaker between the look at who has it and what is done on that: it is seen
	// after, or, where the two are one step, waits for it.
	var came atomic.Bool
	g.c.mu.Lock()
	top := g.c.top
	g.c.top = func() any {
		was := top()
		if came.CompareAndSwap(false, true) {
			done := make(chan struct{})
			go func() {
				defer close(done)
				g.arb.Took(g.first.pa)
				g.c.look()
			}()
			select {
			case <-done:
			case <-time.After(200 * time.Millisecond):
			}
		}
		return was
	}
	g.c.mu.Unlock()
	g.unheardNow()
	g.want("audio as the time ran out", "one", true, false)
}

// Audio that comes without a set after a pause or a stop the add-on took and a quiet moment is heard, so
// the track shows playing, and a pause reaches it.
func TestNowPlayingAudioWithoutASet(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	g.on <- false
	g.idled()
	g.want("paused", "one", false, false)
	g.on <- true
	g.want("audio after the pause, no set", "one", true, true)
	g.press(media.TransportStop)
	g.on <- false
	g.idled()
	g.want("stopped", "", false, false)
	g.on <- true
	g.want("audio after the stop, no set", "one", true, true)
}

// A pause the add-on set itself stands when audio comes without a set: only its own set ends it.
func TestNowPlayingOwnPauseStands(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.set("one", false)
	g.on <- false
	g.released()
	g.want("paused by itself", "one", false, false)
	g.on <- true
	g.want("audio after its own pause, no set", "one", false, true)
}

// After a pause on the device a set that names another track, not playing, is the add-on's own pause; one
// that only says the same track is paused is not.
func TestNowPlayingPauseBecomesItsOwn(t *testing.T) {
	for title, playing := range map[string]bool{"one": true, "two": false} {
		t.Run(title, func(t *testing.T) {
			g := newTrackRig(t, true)
			g.set("one", true)
			g.on <- true
			g.want("audio", "one", true, true)
			g.press(media.TransportPause)
			g.set(title, false)
			g.on <- false
			g.released()
			g.want("paused", title, false, false)
			g.on <- true
			g.want("audio after the pause", title, playing, true)
		})
	}
}

// A set that says playing does not lift a pause or a stop the add-on has not answered yet, here one pressed
// while a play waits for its answer.
func TestNowPlayingSetOverAStopNotAnswered(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	g.want("paused, still sending", "one", false, false)
	var stop func()
	g.answers(true, func() {
		g.answers(false, nil)
		stop = g.c.press(media.TransportStop)
		g.set("one", true)
	})
	g.press(media.TransportPlay)
	g.want("a set before the stop's answer", "", false, false)
	stop()
	g.want("the stop refused", "", false, false)
}

// A pause that gave way to a play before the add-on was asked (senderQueue): the play's ok shows the track
// running again, and its refusal leaves it paused.
func TestNowPlayingPauseNeverAsked(t *testing.T) {
	for _, ok := range []bool{true, false} {
		t.Run(fmt.Sprint("answered ", ok), func(t *testing.T) {
			g := newTrackRig(t, ok)
			g.c.put(addonapi.NowPlaying{Title: "one", Playing: true, Duration: 100})
			g.on <- true
			g.want("audio", "one", true, true)
			g.c.press(media.TransportPause) // never asked
			g.want("paused", "one", false, false)
			g.press(media.TransportPlay)
			g.want("the play answered", "one", ok, ok)
			if p, _ := media.TrackPosition("one"); (p.Rate == 1) != ok {
				t.Errorf("answer %v: the position runs at %v", ok, p.Rate)
			}
			g.first.close()
		})
	}
}

// A play pressed twice: the first answer counts, also when the add-on refuses the second.
func TestNowPlayingPlayPressedTwice(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	g.want("paused, still sending", "one", false, false)
	var again func()
	g.answers(true, func() {
		g.answers(false, nil)
		again = g.c.press(media.TransportPlay)
	})
	g.press(media.TransportPlay)
	again()
	g.want("a play taken and a second refused", "one", true, true)
}

// A stop pressed while a play waits for its answer stands: the play's ok does not let the audio be heard
// again, also when the add-on then refuses the stop.
func TestNowPlayingStopOverAPlayInFlight(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	g.want("paused, still sending", "one", false, false)
	var stop func()
	g.answers(true, func() {
		g.answers(false, nil)
		stop = g.c.press(media.TransportStop)
	})
	g.press(media.TransportPlay)
	stop()
	g.want("a stop over a play in flight", "", false, false)
}

// The source shown when a set names none, or only spaces, is the add-on's name, cleaned as it is wherever
// else it is shown; the add-on's id when it has no name.
func TestNowPlayingSource(t *testing.T) {
	g := newTrackRig(t, true)
	name := " Lyrion\u200b\n"
	g.c.source = func() string { return name }
	source := func() string {
		g.p.mu.Lock()
		defer g.p.mu.Unlock()
		return g.p.source
	}
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	if got := source(); got != "Lyrion" {
		t.Errorf("no source: shown %q, want the add-on's name cleaned", got)
	}
	g.c.put(addonapi.NowPlaying{Title: "two", Playing: true, Source: "   "})
	g.want("a source of spaces", "two", true, true)
	if got := source(); got != "Lyrion" {
		t.Errorf("a source of spaces: shown %q, want the add-on's name", got)
	}
	name = " "
	g.set("three", true)
	g.want("an add-on without a name", "three", true, true)
	if got := source(); got != "player" {
		t.Errorf("no name: shown %q, want the add-on's id", got)
	}
}

// An add-on removed from the device takes its track with it.
func TestNowPlayingAddonRemoved(t *testing.T) {
	g := newTrackRig(t, true)
	h := &Host{tracks: map[string]*track{"player": g.c}}
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.press(media.TransportPause)
	g.want("paused", "one", false, false)
	h.dropTrack("player")
	g.want("removed", "", false, false)
	if len(h.tracks) != 0 {
		t.Error("the removed add-on's track is still kept")
	}
}

// The progress bar stands still while the device shows the track paused, and runs on from there after a
// play, without a new set.
func TestNowPlayingPositionHolds(t *testing.T) {
	g := newTrackRig(t, true)
	t.Cleanup(media.ClearPosition)
	g.c.put(addonapi.NowPlaying{Title: "one", Playing: true, Position: 10, Duration: 100})
	g.on <- true
	g.want("audio", "one", true, true)
	at := func(step string, rate float64) {
		t.Helper()
		p, ok := media.TrackPosition("one")
		if !ok || p.Rate != rate || p.Now(time.Now()) < 10*time.Second {
			t.Errorf("%s: position %+v (%v), want rate %v from 10 s on", step, p, ok, rate)
		}
	}
	at("playing", 1)
	g.press(media.TransportPause)
	g.heard()
	at("paused on the device", 0)
	held, _ := media.TrackPosition("one")
	g.press(media.TransportPlay)
	g.heard()
	at("played on the device", 1)
	if p, _ := media.TrackPosition("one"); p.Pos < held.Pos {
		t.Errorf("after the play the position went back: %v, held at %v", p.Pos, held.Pos)
	}
}

// The cover an add-on names is asked for as a track starts, not at every set of it, and again when the next
// track names the same one, when the same track starts over and when it is back after it was gone.
func TestNowPlayingArtAskedForPerPlay(t *testing.T) {
	var asked atomic.Int32
	real := namedArt
	namedArt = func(_, u string) {
		if u != "" {
			asked.Add(1)
		}
	}
	t.Cleanup(func() { namedArt = real }) // after the rig's own, which waits for what still runs
	g := newTrackRig(t, true)
	g.patient()
	set := func(title string, pos float64) {
		g.c.put(addonapi.NowPlaying{Title: title, Playing: true, Art: "https://covers.example/a", Position: pos, Duration: 200})
	}
	want := func(step string, n int32) {
		t.Helper()
		g.until(step+": not asked for as often as it should be", func() bool { return asked.Load() >= n && !g.c.showing })
		g.heard() // time for one too many
		if got := asked.Load(); got != n {
			t.Errorf("%s: asked for %d times, want %d", step, got, n)
		}
	}
	set("one", 0)
	g.on <- true
	g.want("audio", "one", true, true)
	want("the track starts", 1)
	set("one", 10)
	set("one", 20)
	want("the same track goes on", 1)
	g.press(media.TransportPause)
	g.c.put(addonapi.NowPlaying{Title: "one", Art: "https://covers.example/a", Position: 20, Duration: 200})
	want("a pause, the add-on's position behind the device's", 1)
	g.press(media.TransportPlay)
	set("one", 21)
	want("and a play", 1)
	set("two", 25) // further in than the last one was, so only its name tells
	want("the next track, the same cover", 2)
	set("two", 30)
	set("two", 0)
	want("the same track from the start", 3)
	g.c.put(addonapi.NowPlaying{})
	set("two", 0)
	want("back after it was gone", 4)
}

// The cover an add-on names by address is not fetched from the device itself.
func TestNowPlayingArtNotFromTheDevice(t *testing.T) {
	if !home.HasScreen() {
		t.Skip("no screen")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var reached atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			reached.Add(1)
			_ = c.Close()
		}
	}()
	g := newTrackRig(t, true)
	t.Cleanup(func() { home.ReceivedArt("", "") })
	g.c.put(addonapi.NowPlaying{Title: "one", Playing: true, Art: "https://" + ln.Addr().String() + "/cover"})
	g.on <- true
	g.want("audio", "one", true, true)
	time.Sleep(300 * time.Millisecond)
	if n := reached.Load(); n != 0 {
		t.Errorf("the device connected to itself %d times for an add-on's cover", n)
	}
}

// The add-on's track on the device's own media player and arbiter: it comes up over the device's own
// station and ends it, a pause the add-on takes leaves it paused with nothing else coming back, a play
// brings it back, a pause it refuses ends it, and other music ends a paused track for good.
func TestNowPlayingOnTheRealPlayer(t *testing.T) {
	const from = media.AddonPrefix + "player"
	g := newRealTrackRig(t, true)
	p := media.Get()
	hold := make(chan struct{})
	station := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-hold:
		}
	}))
	t.Cleanup(func() {
		close(hold)
		station.CloseClientConnections()
		station.Close()
	})
	loaded := func() bool { playing, paused := p.Playing(); return playing || paused }

	p.PlayURL(station.URL)
	if !loaded() || p.Receiving() != "" {
		t.Fatal("the station did not start")
	}
	g.set("one", true)
	g.want("a set under the station", "", false, false)
	g.on <- true
	g.want("over the device's own station", "one", true, true)
	if p.Receiving() != from {
		t.Fatalf("receiving %q", p.Receiving())
	}

	p.Pause()
	g.on <- false
	g.idled()
	g.want("a pause the add-on took", "one", false, false)
	if top := g.arb.Playing(); top != nil {
		t.Errorf("after the pause %T has the speaker: the station came back", top)
	}
	p.Resume()
	g.on <- true
	g.want("play", "one", true, true)

	g.answers(false, nil)
	p.Pause()
	g.want("a pause the add-on refused", "", false, false)
	if p.Receiving() != "" || loaded() {
		t.Error("a refused pause left something loaded")
	}
	g.on <- false
	g.idled()
	g.on <- true
	g.want("started anew after a quiet moment", "one", true, true)

	g.answers(true, nil)
	p.Pause()
	g.on <- false
	g.idled()
	g.want("paused again", "one", false, false)
	p.PlayURL(station.URL)
	g.want("a station started while paused", "", false, false)
	if !loaded() || p.Receiving() != "" {
		t.Error("the station is not what plays")
	}
	p.Stop()
	g.want("the paused track does not come back", "", false, false)
	if p.Receiving() != "" || loaded() {
		t.Error("something is loaded after the station's stop")
	}
}

// Other music that starts just as a set is being shown stands: the add-on's track, paused or playing, does
// not come back over it.
func TestNowPlayingOtherMusicAsASetIsShown(t *testing.T) {
	for _, playing := range []bool{false, true} {
		t.Run(fmt.Sprint("playing ", playing), func(t *testing.T) {
			g := newRealTrackRig(t, true)
			p := media.Get()
			g.on <- true
			g.set("one", true)
			g.want("before", "one", true, true)
			if !playing {
				g.set("one", false)
				g.want("paused", "one", false, true)
			}

			var phone uint64
			var once sync.Once
			g.c.mu.Lock()
			g.c.source = func() string { // asked for once a set's showing is under way
				once.Do(func() { phone = p.External() })
				return ""
			}
			g.c.mu.Unlock()
			g.set("two", playing)
			if from := p.Receiving(); from != "" {
				t.Errorf("%q is back over the other music", from)
			}
			if !p.ExternalPlaying() {
				t.Error("the other music was ended")
			}
			p.LetGo(phone)
		})
	}
}

// An add-on that opens a new connection for each song keeps its track between them.
func TestNowPlayingNewConnectionForEachSong(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.settled()
	g.first.close()
	g.until("the connection did not end", func() bool { return !g.c.gone.IsZero() })
	time.Sleep(20 * time.Millisecond) // for its showing, less than its time to be heard
	if title, playing := g.shown(); title != "one" || !playing {
		t.Errorf("as the connection ended: %q playing %v, want the track still up", title, playing)
	}
	k := g.connect()
	k.on <- true
	g.set("two", true)
	g.want("the next connection", "two", true, true)
	k.close()
	g.want("none follows", "", false, false)
}

// A track the add-on paused itself while it keeps sending does not come back, once ended, as a turn or a
// call gives the speaker back; it does when the add-on plays again.
func TestNowPlayingEndedWhilePausedStaysOver(t *testing.T) {
	g := newRealTrackRig(t, true)
	g.on <- true
	g.set("one", true)
	g.want("audio", "one", true, true)
	g.set("one", false)
	g.want("its own pause", "one", false, true)
	g.c.mu.Lock()
	showed := g.c.showed
	g.c.mu.Unlock()
	media.Get().ClearAddonTrack(media.AddonPrefix + "player") // as addonPausedOut
	g.c.ended(showed)
	g.arb.Suspend()
	g.arb.Resume()
	g.want("after a turn", "", false, true)
	g.set("one", true)
	g.want("playing again", "one", true, true)
}

// Another add-on that starts under a call takes the track down too, though nobody told the first one's
// audio that it is not heard any more.
func TestNowPlayingOtherAddonUnderAClaim(t *testing.T) {
	g := newTrackRig(t, true)
	h := &Host{tracks: map[string]*track{"player": g.c}}
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.arb.Suspend()
	other := &otherMusic{}
	g.arb.Took(other)
	h.audioRose("other")
	if title, _ := g.shown(); title != "" {
		t.Errorf("%q is shown over the other add-on's audio", title)
	}
	g.arb.Resume()
	g.arb.Gave(other)
	g.want("the speaker back", "one", true, true)
}

// A pause answered after a stop was pressed does not answer the stop: a set that says playing does not
// lift it.
func TestNowPlayingPauseAnsweredUnderAStop(t *testing.T) {
	g := newTrackRig(t, true)
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	pause := g.c.press(media.TransportPause)
	stop := g.c.press(media.TransportStop)
	pause()
	g.set("one", true)
	g.want("the pause answered", "", false, false)
	stop()
	g.want("the stop answered", "", false, false)
	g.set("one", true)
	g.want("a new start", "one", true, true)

	pause = g.c.press(media.TransportPause)
	stop = g.c.press(media.TransportStop)
	pause()
	g.answers(false, nil)
	stop()
	g.set("one", true)
	g.want("a new start after a stop refused", "one", true, true)
}

// Another add-on that played before this one's track was ever up does not keep it from being shown paused.
func TestNowPlayingOtherAddonBeforeAPausedTrack(t *testing.T) {
	g := newTrackRig(t, true)
	h := &Host{tracks: map[string]*track{"player": g.c}}
	h.audioRose("other")
	g.set("one", false)
	g.on <- true
	g.want("paused from the start", "one", false, true)
}

// A connection that ends over other music that then goes on takes the track with it at once.
func TestNowPlayingEndingOverOtherMusic(t *testing.T) {
	g := newTrackRig(t, true)
	g.arb.Took(&otherMusic{})
	g.set("one", true)
	g.on <- true
	g.want("audio", "one", true, true)
	g.settled()
	g.c.mu.Lock()
	g.c.idle = time.Hour
	g.c.mu.Unlock()
	g.first.close()
	g.want("the room underneath goes on", "", false, false)
}
