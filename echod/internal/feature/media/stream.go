package media

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	neturl "net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/noise"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

const (
	// ahead is how much audio may sit in the speaker's queue, in frames. It is what covers a pause in
	// the download, and it is also what has to be handed back when something else takes the speaker,
	// so it buys smoothness rather than being free.
	ahead = speaker.Rate

	// pace is how often the stream looks to see whether the queue has room.
	pace = 100 * time.Millisecond

	// chunk is how much is taken off the wire at once, about a sixth of a second.
	chunk = 32 * 1024

	// stall is how long one read may produce nothing before the track is given up on.
	stall = 30 * time.Second
)

// frame is one sample on every channel.
const frame = speaker.Channels * 2

// Stream plays a url through the speaker. Home Assistant converts the source with ffmpeg first, so
// what arrives is a WAV header followed by samples already at the playback rate: no decoder here,
// and nothing to resample.
//
// It streams rather than downloading. A track runs for minutes and the device has no room for one,
// so it keeps a second or so ahead of the speaker and reads no faster than it plays.
//
// It is the speaker driver's background: a reply or an announcement takes the speaker and this
// yields, carrying on from where it was rather than starting again.
type Stream struct {
	out     *speaker.Bed // the track's own queue, so a reply can sound over it
	changed func()

	// ended says a track stopped of its own accord, for whoever put it on to decide what that means.
	ended func(item string)

	// namedEnd is told, once, how a track started with a title stopped being the one loaded (End): a
	// program that started its own track (an add-on, feature/addonhost) is told what became of it, and
	// an end is the one thing it cannot work out afterwards from what is loaded. nil tells nobody. Called
	// without mu held, before changed, so whoever is told reads the stream after it as settled.
	namedEnd func(title *Title, how End)

	// handOff is given a url that Play started and the device turned out not to decode, for the music
	// library to play instead (library.go), and whether that is still wanted: it is not once anything
	// else was played or the stream stopped. nil leaves it failed.
	handOff func(url string, wanted func() bool)

	// sung is told the StreamTitle of the track playing whenever its station sends a different one
	// (icy.go). nil tells nobody.
	sung func(song string)

	// asks counts what was asked of the stream (a play, a stop), so that a hand-off still on its way
	// can tell it has been overtaken. Under mu.
	asks uint64

	// bg is the queue of things that play for minutes. A track joins it while it has something to
	// play and leaves when it stops, so whatever it interrupted carries on afterwards.
	bg *speaker.Arbiter

	mu    sync.Mutex
	track *track

	// holds counts what has taken the speaker: a turn, a reply, an announcement. Playing resumes
	// when the last of them gives it back, which is why it counts rather than being a flag.
	holds  int
	paused bool

	// pauseTaken is when the sender of the received track took the listener's pause (pauseTook), zero
	// until it has: a pause waits for its turn to reach the sender, and can take seconds to.
	pauseTaken time.Time

	// pauses counts the pauses that took effect, so a sender's late answer to one pause is not taken
	// as its answer to a later one (pauseTook). bySender is the pause in effect being the sender's own
	// (ReceiverPaused), not the listener's here (senderPlaysAgain).
	pauses   uint64
	bySender bool

	// untaken is the listener's pause in effect being one the sender could not be asked for, of a track
	// that waits for the listener all the same (WaitUntaken): the sender plays on, unheard here.
	untaken bool

	// senderPlays is told a received track's sender that paused on its own is heard playing again
	// (playingAgain); nil leaves it paused. Set once, before anything plays.
	senderPlays func(name string)

	// duckHeld is whether the duck was the thing that suspended, which only happens when the setting
	// says pause. Ending the duck must not release a hold that a reply put there.
	duckHeld bool

	// gate is closed to let the stream carry on, and non-nil for as long as it may not. gates counts
	// the gates made, so a hold that came and went between two looks is seen (heldSince).
	gate  chan struct{}
	gates uint64

	// rewind is what was queued but not heard when the speaker was taken away, put back at the
	// front when playing resumes so the track carries on rather than jumping forward.
	rewind []int16

	// write is held while samples go into the queue, so taking the queue away cannot be followed by
	// the stream refilling it behind the sound that displaced it.
	write sync.Mutex

	// gain is what queue is multiplying by and target is what it is heading for, both under write
	// alongside the samples they scale. Moving rather than jumping: a step change of 15 dB is a click,
	// and a ramp over a few tens of milliseconds is what makes it sound deliberate.
	gain, target float32
	// duckDB and lowerDB are what target is made of, under write: a turn's duck and the level an
	// alarm's music is held at as it comes up (Lower), in dB under full.
	duckDB, lowerDB int
}

// track is one thing being played. Identity is the point: a track that has been replaced knows not
// to report itself finished.
type track struct {
	// item names it in the log, and sounds is what is being generated when it is not a url.
	item   string
	sounds []string
	cancel context.CancelFunc
	// received is audio a remote is sending (PlayPCM), not a url or a generator.
	received bool
	// live is a url the radio feature said is a live station when it started (SetLive), or as it
	// started (MarkLive): fetched again when it drops, and given up on sooner when it goes quiet
	// (resume.go).
	live atomic.Bool
	// heardAt is when a received track last sent something audible (receive), in Unix nanoseconds: a
	// sender holding its session open on silence is not audio arriving (ReceivedAudibleAt). The
	// track's own, so a Bluetooth track's audio does not count for a network track after it.
	heardAt atomic.Int64

	// heard closes when the track's first samples go to the speaker, and done when it has stopped for
	// good, with failed saying why if it failed: how a caller that has to answer whether it is playing
	// (the voice assistant) finds out, rather than taking the start for the sound.
	heard, done chan struct{}
	failed      error
	// heardOnce closes heard: a resumed live stream (resume.go) fetches again, and arrives again.
	heardOnce sync.Once

	// guarded is a track a program on the device chose (PlayGuarded): fetched by guardedClient.
	guarded bool

	// handOff is a track Play started, whose url goes to the stream's handOff if it cannot be decoded.
	// PlayChecked's caller is waiting for the answer, and hands it on itself.
	handOff bool

	// title is what Home Assistant named it before it was played (media_title), nil for none. It is the
	// track's, so it goes when the track does.
	title *Title

	// ask is the stream's asks when this track was started.
	ask uint64

	// song is the last StreamTitle the station sent in its stream (icy.go), under the stream's mu.
	song string

	// queued counts the samples of this track that went into the speaker's queue, under the stream's
	// write lock: with what is still waiting, how far into the track the room has heard (Heard).
	queued uint64
}

// NewStream builds the stream and joins the speaker's backgrounds. changed is called whenever what it
// is doing changes, which is what tells Home Assistant.
//
// It joins rather than registers: a track is one of several things that play for minutes, and it only
// takes the speaker while it has something to play.
func NewStream(sound *speaker.Driver, out *speaker.Player, changed func(), ended func(string)) *Stream {
	return &Stream{out: out.Bed(), changed: changed, ended: ended, gain: 1, target: 1, bg: sound.Backgrounds()}
}

// rampSamples is how many interleaved samples a full move between silence and full level takes, so
// 60 ms at the rate the codec runs. Long enough not to click, short enough that the reply is not
// already talking over the track at full volume.
const rampSamples = speaker.Rate * speaker.Channels * 60 / 1000

// Duck implements speaker.Background: a turn has started or ended.
//
// What it does about it is this end's decision, because only this end knows the difference between a
// song and a doorbell. A track lowers itself and keeps playing; anyone who would rather have silence
// under a reply sets it to pause, and then this is the same suspend a claim would have done.
func (m *Stream) Duck(db int) {
	if m == nil {
		return
	}

	if db < 0 {
		if config.Get().Media.OnTurn == config.OnTurnPause {
			// Once per turn: a second wake or a follow-up would suspend again, and the single
			// release at the end would leave a hold behind — a stream that never plays again.
			m.mu.Lock()
			already := m.duckHeld
			m.duckHeld = true
			m.mu.Unlock()
			if !already {
				m.Suspend()
			}
			return
		}

		m.write.Lock()
		m.duckDB = db
		m.target = dbGain(m.duckDB + m.lowerDB)
		m.write.Unlock()

		return
	}

	// Both are undone whatever the setting was when the turn began, since it can be changed in the
	// middle of one. Resuming is conditional on this having been what suspended: holds is shared with
	// the claims, and releasing one of theirs would put music back underneath a reply.
	m.write.Lock()
	m.duckDB = 0
	m.target = dbGain(m.lowerDB)
	m.write.Unlock()

	m.mu.Lock()
	held := m.duckHeld
	m.duckHeld = false
	m.mu.Unlock()

	if held {
		m.Resume()
	}
}

// Lower implements speaker.Lowerer: the track is held db under full, apart from any duck and never
// paused for it (#651).
func (m *Stream) Lower(db int) {
	if m == nil {
		return
	}
	m.write.Lock()
	m.lowerDB = min(db, 0)
	m.target = dbGain(m.duckDB + m.lowerDB)
	m.write.Unlock()
}

var _ speaker.Lowerer = (*Stream)(nil)

// dbGain is db under full as a gain, 1 for none.
func dbGain(db int) float32 {
	if db >= 0 {
		return 1
	}
	return float32(math.Pow(10, float64(db)/20))
}

// Play starts a url, replacing whatever was playing.
//
// It does not take the speaker from a reply or an announcement that is sounding. Those are seconds
// long and end on their own, and the track waits behind them rather than talking over them.
func (m *Stream) Play(url string) { m.play(url, true, nil, false) }

// PlayOnly is Play for a url the device must play itself or not at all: never handed to the music
// library when it cannot be decoded.
func (m *Stream) PlayOnly(url string) { m.play(url, false, nil, false) }

// PlayTitled is PlayOnly for a url Home Assistant named first (media_title): title goes with the track,
// for the screen and the sensors, for as long as it is loaded. A nil title is PlayOnly.
func (m *Stream) PlayTitled(url string, title *Title) { m.play(url, false, title, false) }

// PlayGuarded is PlayTitled for an address a program on the device chose (an add-on's media.play,
// feature/addonhost): fetched with a dialer that refuses the device itself, loopback and link-local
// whatever the name resolves to and wherever a redirect leads (guardedClient), and not logged by its
// address, as the program may play as often as its limit lets it.
func (m *Stream) PlayGuarded(url string, title *Title) { m.play(url, false, title, true) }

// Title is what the loaded track was named, playing or paused; nil when it was not named or nothing is
// loaded.
func (m *Stream) Title() *Title {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.track == nil {
		return nil
	}
	return m.track.title
}

// PlayChecked starts a url as Play does and waits, up to within, for audio the device can play to arrive
// from it: nil once it has, or why it did not. A station that does not play says so, rather than the
// player being taken at its word that it started. Arrived is enough: a voice turn that holds the speaker
// (the assistant asking for the station is one) would otherwise hold the answer until after it is given.
// One that does not arrive in time is stopped, so it cannot start later with nobody expecting it.
func (m *Stream) PlayChecked(url string, within time.Duration) error {
	return m.PlayTitledChecked(url, nil, within)
}

// PlayTitledChecked is PlayChecked for a url named by the device itself, like a news update: title goes
// with the track, as PlayTitled's does.
func (m *Stream) PlayTitledChecked(url string, title *Title, within time.Duration) error {
	t := m.play(url, false, title, false)
	if t == nil {
		return errors.New("this device has no speaker")
	}
	timer := time.NewTimer(within)
	defer timer.Stop()
	select {
	case <-t.heard:
		return nil
	case <-t.done:
		if t.failed != nil {
			return t.failed
		}
		return errors.New("the stream ended before it made a sound")
	case <-timer.C:
		m.drop(t)
		return fmt.Errorf("nothing arrived from the stream in %s", within)
	}
}

// drop stops t: the whole stream while it is still the track playing, else only its own fetch.
func (m *Stream) drop(t *track) {
	m.mu.Lock()
	current := m.track == t
	m.mu.Unlock()
	if current {
		m.Stop()
		return
	}
	t.stop()
}

func (m *Stream) play(url string, handOff bool, title *Title, guarded bool) *track {
	if m == nil {
		if !guarded {
			slog.Warn("asked to play media with no speaker", "url", safeURL(url))
		}
		return nil
	}

	// A track explicitly titled (media_title, news update) or played for an add-on on the device is
	// never live radio, so it neither takes a pending station claim nor gets fetched again when it ends.
	live := title == nil && !guarded && liveURL(url)
	t := &track{item: url, heard: make(chan struct{}), done: make(chan struct{}), handOff: handOff, title: title, guarded: guarded}
	t.live.Store(live)
	t, ctx := m.start(t)
	if guarded {
		slog.Debug("playing media for a program on the device", "live", live)
	} else {
		slog.Info("playing media", "url", safeURL(url), "live", live)
	}

	safe.Go("media", func() {
		itself := false
		// Whatever becomes of it, the track ends: a decoder that panics on a station's bytes must not
		// leave it the current track, holding the speaker and reported as playing, with nothing coming.
		defer func() {
			if r := recover(); r != nil {
				t.failed = fmt.Errorf("the stream could not be decoded: %v", r)
				slog.Error("playing media panicked", "err", r, "stack", string(debug.Stack()))
				itself = false // not "ended by itself": nothing should ask for it again
			}
			close(t.done)
			// Canceled means stopped or replaced, which is somebody's doing and nobody's to undo.
			m.finished(t, itself)
		}()
		// Live radio that drops is fetched again as the same track (resume.go).
		var err error
		again := resumes{url: url}
		for {
			began := time.Now()
			err = m.run(ctx, t, url)
			if !resume(ctx, t.live.Load(), err, time.Since(began), &again) {
				break
			}
		}
		if err != nil && ctx.Err() == nil {
			// Go's errors carry the address, query and all; an add-on's is not said at all but at Debug.
			if t.guarded {
				slog.Debug("media of a program on the device failed")
			} else {
				slog.Error("playing media failed", "err", safeErr(err, url))
			}
			t.failed = err
			if t.handOff && m.handOff != nil && IsUnplayable(err) {
				wanted := func() bool {
					m.mu.Lock()
					defer m.mu.Unlock()
					return m.asks == t.ask
				}
				safe.Go("media hand-off", func() { m.handOff(url, wanted) })
			}
		}
		// A stream the device cannot decode did not drop: played again, it fails the same way, and the
		// radio putting it back on would start a second hand-off over the first (#649).
		itself = ctx.Err() == nil && !IsUnplayable(err)
	})
	return t
}

// PlayNoise runs generated sound instead of a url, and does not stop until it is stopped: that is the
// point of it. Everything else about it is a track, so a turn ducks it, the buttons set its level and
// the media player reports it.
func (m *Stream) PlayNoise(sounds ...string) {
	if m == nil {
		slog.Warn("asked to play noise with no speaker", "sounds", sounds)
		return
	}

	fill := noise.Mix(speaker.Rate, sounds...)
	if fill == nil {
		slog.Warn("no such sound", "sounds", sounds)
		return
	}

	t, ctx := m.start(&track{item: strings.Join(sounds, " and "), sounds: sounds})
	slog.Info("playing noise", "sounds", sounds)

	safe.Go("noise", func() {
		// generate runs until something stops it; an error that is not the stop is a failure.
		err := m.generate(ctx, t, fill)
		if ctx.Err() == nil {
			slog.Error("playing noise failed", "err", err)
		}
		m.finished(t, false)
	})
}

// Noise is what is being generated, empty when what is playing came from somewhere else. It is what
// keeps the entities honest when a track or a stop displaces the noise.
func (m *Stream) Noise() []string {
	if m == nil {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.track == nil {
		return nil
	}
	return m.track.sounds
}

// markLive makes the track playing now live radio (track.live), if it is url and still playing: the
// radio feature found out it is a station only as it started (MarkLive). It says whether it was.
func (m *Stream) markLive(url string) bool {
	if m == nil || url == "" {
		return false
	}
	m.mu.Lock()
	t := m.track
	m.mu.Unlock()
	if t == nil || t.received || len(t.sounds) > 0 || t.title != nil || t.guarded || t.item != url {
		return false
	}
	select {
	case <-t.done:
		return false
	default:
	}
	t.live.Store(true)
	return true
}

// Live reports whether the track loaded now (playing or paused) is live radio: marked by SetLive
// when it started or by MarkLive as it started. Generated noise, received audio and plain media
// tracks are not live.
func (m *Stream) Live() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.track != nil && m.track.live.Load()
}

// start makes a track the one being played, dropping whatever was.
func (m *Stream) start(t *track) (*track, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel

	m.mu.Lock()
	m.asks++
	t.ask = m.asks
	previous := m.track
	m.track, m.paused, m.bySender, m.untaken, m.rewind = t, false, false, false, nil
	if m.holds == 0 {
		m.unblock()
	} else {
		m.block()
	}
	m.mu.Unlock()

	previous.stop()
	m.flush()

	// After the previous track is stopped, so taking over from ourselves is not mistaken for a second
	// background wanting the speaker.
	m.bg.Took(m)

	m.tellEnd(previous, EndReplaced)
	m.changed()
	return t, ctx
}

// tellEnd tells namedEnd how t, a track that was the one loaded, ended, when it had a title. Each
// track is told once: whichever of start, stopIf and finished took it off the stream is the one that
// tells, and the others find it gone already.
func (m *Stream) tellEnd(t *track, how End) {
	if t != nil && t.title != nil && m.namedEnd != nil {
		m.namedEnd(t.title, how)
	}
}

// Pause stops the track where it is. What was queued but not heard is kept, so resuming does not
// skip it. A received track whose sender has the pause too (pausedAtSender) is the exception: the
// sender stops where it is and plays on from there, so what was queued here is a tail it sends again
// after a gap, the time the sender takes to start sending once more. It is dropped instead.
func (m *Stream) Pause() { m.pause(false) }

// pausedAtSender is whether a pause of t, by its sender (bySender) or from here, is one its sender has
// too: a received track whose sender paused on its own (ReceiverPaused), or is told of a pause here
// (ReceiverControl). Such a sender stops where it is and plays on from there: a phone over Bluetooth,
// and an AirPlay sender, classic or AirPlay 2, which has the receiver flush what it holds and sends
// again from the paused frame. What was on its way here as it paused is a tail it sends again, so it is
// dropped rather than kept for the resume, and what the receiver hands over while paused is read and
// dropped (receive). Kept, an AirPlay track came back with the quarter second its queue held (about
// airplayLead) played at once, then the queue ran dry while the sender started up again, and the song
// went on from the paused frame: the tail twice over a gap, heard as a hiccup and logged as received
// audio running short. A video's sound (KeepWhileHeld) is its picture's clock, and is kept.
func pausedAtSender(t *track, bySender bool) bool {
	return t != nil && t.received && !keepsWhileHeld(t.item) && (bySender || receiverControl(t.item) != nil)
}

// pausedWithSender is whether t is the track loaded and paused, by a pause its sender has too
// (pausedAtSender).
func (m *Stream) pausedWithSender(t *track) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.track == t && m.paused && pausedAtSender(t, m.bySender)
}

// senderPause is Pause for the received track's sender pausing on its own (ReceiverPaused). A track
// the listener already paused stays the listener's pause.
func (m *Stream) senderPause() { m.pause(true) }

func (m *Stream) pause(bySender bool) {
	if m == nil {
		return
	}

	m.mu.Lock()
	if m.track == nil || m.paused {
		m.mu.Unlock()
		return
	}
	m.paused, m.bySender, m.untaken = true, bySender, false
	m.pauses++
	m.pauseTaken = time.Time{}
	live := pausedAtSender(m.track, bySender)
	if live {
		m.rewind = nil
		// A reader already held up (a reply has the speaker) is let go, to find the track paused and
		// read on (receive); the hold goes on under a gate of its own.
		m.unblock()
	}
	m.block()
	ours := m.holds == 0
	m.mu.Unlock()

	switch {
	case ours && live:
		m.flush()
	case ours:
		m.keep()
	}
	m.changed()
}

// Unpause carries on from where Pause stopped.
func (m *Stream) Unpause() { m.unpauseIf(nil) }

// unpauseIf is Unpause if ok, given the track loaded and whether its pause is the sender's own, says
// so, looked at in the same hold of mu; it says whether it unpaused.
func (m *Stream) unpauseIf(ok func(t *track, bySender bool) bool) bool {
	if m == nil {
		return false
	}

	m.mu.Lock()
	if m.track == nil || !m.paused || (ok != nil && !ok(m.track, m.bySender)) {
		m.mu.Unlock()
		return false
	}
	m.paused, m.bySender, m.untaken = false, false, false
	if m.holds == 0 {
		m.unblock()
	}
	m.mu.Unlock()

	m.changed()
	return true
}

// Stop ends the track. There is nothing to come back to afterwards.
func (m *Stream) Stop() { m.stopIf(nil, EndStopped) }

// stopLoaded is Stop for something else taking the speaker: it ends a track that is loaded and does
// nothing with none. Unlike Stop it is not an ask of its own, so a hand-off on its way is still wanted
// when the music library's stream for it is what arrives (#649); a track loaded since has overtaken it
// already.
func (m *Stream) stopLoaded() {
	m.stopIf(func(t *track, _ bool) bool { return t != nil }, EndReplaced)
}

// stopPaused ends the received track named name if it is the one loaded and the listener has it
// paused, and says whether it did. It is looked at and ended in one hold of mu, so a play or another
// track that comes just before is not undone.
func (m *Stream) stopPaused(name string) bool {
	return m.stopIf(func(t *track, paused bool) bool {
		return t != nil && t.received && t.item == name && paused
	}, EndStopped)
}

// stopIf ends the track if ok, given it (nil with none loaded) and whether it is paused, says so, and
// says whether it did; a nil ok ends it whatever it is. how is what its end is told as (namedEnd).
func (m *Stream) stopIf(ok func(t *track, paused bool) bool, how End) bool {
	if m == nil {
		return false
	}

	m.mu.Lock()
	t := m.track
	if ok != nil && !ok(t, m.paused) {
		m.mu.Unlock()
		return false
	}
	m.asks++
	m.track, m.paused, m.bySender, m.untaken, m.rewind = nil, false, false, false, nil
	m.forget()
	m.unblock()
	m.mu.Unlock()

	m.bg.Gave(m)

	if t == nil {
		return false
	}
	t.stop()
	m.flush()
	m.tellEnd(t, how)
	m.changed()
	return true
}

// Suspend implements speaker.Background: something else wants the speaker.
func (m *Stream) Suspend() {
	if m == nil {
		return
	}

	m.mu.Lock()
	m.holds++
	if m.track == nil || m.holds > 1 {
		m.mu.Unlock()
		return
	}
	m.block()
	m.mu.Unlock()

	m.keep()
}

// Resume implements speaker.Background: the speaker is free again.
func (m *Stream) Resume() {
	if m == nil {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.holds > 0 {
		m.holds--
	}
	if m.holds == 0 && !m.paused {
		m.unblock()
	}
}

// Playing reports whether a track is loaded and not paused, which is what Home Assistant is told.
// A track that is only waiting for a reply to finish is still playing: it is going to carry on
// without anyone asking it to.
func (m *Stream) Playing() (playing, paused bool) {
	if m == nil {
		return false, false
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	return m.track != nil && !m.paused, m.track != nil && m.paused
}

// forget drops the holds on a player that is leaving the speaker's backgrounds. Nothing will release
// them once it has gone: a turn's end and a reply's end are passed to the backgrounds there are, and
// a stopped player is not one. Kept, they held every station started afterwards, silent while Home
// Assistant was told it was playing. What still holds the speaker when it starts again stands it down
// afresh as it rejoins. Wants mu.
func (m *Stream) forget() {
	m.holds = 0
	m.duckHeld = false
}

// block and unblock hold and release the stream. Both want mu.
func (m *Stream) block() {
	if m.gate == nil {
		m.gate = make(chan struct{})
		m.gates++
	}
}

func (m *Stream) unblock() {
	if m.gate != nil {
		close(m.gate)
		m.gate = nil
	}
}

// flush throws away audio that is ours to throw away. While something else holds the speaker the
// queue belongs to it, and emptying it would cut off a reply.
func (m *Stream) flush() {
	m.mu.Lock()
	held := m.holds > 0
	m.mu.Unlock()
	if held {
		return
	}

	m.write.Lock()
	defer m.write.Unlock()
	m.out.Drain()
}

// keep empties the queue and remembers what was in it. Taken rather than dropped: this is the
// middle of a song, and what has not been heard is where playing has to start again from.
func (m *Stream) keep() {
	m.write.Lock()
	defer m.write.Unlock()

	kept := m.out.Take()
	if len(kept) == 0 {
		// Anything already stashed is still what has not been heard.
		return
	}

	m.mu.Lock()
	m.rewind = kept
	m.mu.Unlock()
}

// replay puts back what Suspend took, once the speaker is ours again.
func (m *Stream) replay() {
	m.write.Lock()
	defer m.write.Unlock()

	m.mu.Lock()
	back := m.rewind
	if m.gate != nil || len(back) == 0 {
		m.mu.Unlock()
		return
	}
	m.rewind = nil
	m.mu.Unlock()

	m.out.Play(back)
}

// finished clears the track once it has played out, unless it has already been replaced.
func (m *Stream) finished(t *track, itself bool) {
	m.mu.Lock()
	if m.track != t {
		m.mu.Unlock()
		return
	}
	m.track, m.paused, m.bySender, m.untaken, m.rewind = nil, false, false, false, nil
	m.forget()
	m.unblock()
	m.mu.Unlock()

	m.bg.Gave(m)

	if t.guarded {
		slog.Debug("media of a program on the device finished", "by itself", itself)
	} else {
		slog.Info("media finished", "item", safeURL(t.item), "by itself", itself)
	}
	if itself && t.item != "" && len(t.sounds) == 0 && m.ended != nil {
		m.ended(t.item)
	}
	how := EndItself
	if t.failed != nil {
		how = EndFailed
	}
	m.tellEnd(t, how)
	m.changed()
}

func (t *track) stop() {
	if t != nil {
		t.cancel()
	}
}

// run fetches the url and feeds it to the speaker as it arrives.
func (m *Stream) run(ctx context.Context, t *track, url string) error {
	return m.runFrom(ctx, t, url, 0)
}

// runFrom is run for url, reached through hops playlists (playlist.go).
func (m *Stream) runFrom(ctx context.Context, t *track, url string, hops int) error {
	if hops == 0 && !t.guarded {
		if u, err := neturl.Parse(url); err == nil {
			ctx = withStation(ctx, u.Hostname())
		}
	}
	// No timeout on the client: a track takes as long as it takes. What is bounded is a single read,
	// because a wedged connection otherwise holds the track open for as long as the kernel keeps
	// retrying — minutes of a player reporting that it is playing while nothing comes out.
	fetch, giveUp := context.WithCancel(ctx)
	defer giveUp()
	// Live radio is fetched again when it drops (resume.go), so a station gone quiet is given up on
	// sooner than a track would be: the sooner it is fetched again, the shorter the gap. Asked at every
	// read, since a track can be found to be a station after it has started (MarkLive).
	limit := func() time.Duration {
		if t.live.Load() {
			return liveStall
		}
		return stall
	}

	req, err := http.NewRequestWithContext(fetch, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// The songs a station names in its stream (icy.go); a server that has none ignores the header.
	req.Header.Set("Icy-MetaData", "1")

	client := streamClient
	if t.guarded {
		client = guardedClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}

	body := bufio.NewReaderSize(withICY(resp.Body, resp.Header.Get("icy-metaint"), func(s string) {
		m.sang(t, s)
	}), chunk)
	waited := limit()
	watchdog := time.AfterFunc(waited, giveUp) // an MP3's first frame is read here, before the loop's own
	// A playlist's entries are taken from where it was fetched, after its redirects.
	if entry, ok := playlistEntry(body, resp.Header.Get("Content-Type"), resp.Request.URL.String()); ok && hops < playlistHops {
		watchdog.Stop()
		if err := hopAllowed(ctx, t, entry); err != nil {
			return err
		}
		if !t.guarded {
			slog.Info("media is a playlist, its first stream played", "playlist", safeURL(url), "stream", safeURL(entry))
		}
		resp.Body.Close()
		return m.runFrom(ctx, t, entry, hops+1)
	}
	src, err := pcmSource(body, resp.Header.Get("Content-Type"))
	watchdog.Stop()
	if err != nil {
		if fetch.Err() != nil && ctx.Err() == nil {
			return fmt.Errorf("nothing arrived for %s", waited)
		}
		return err
	}

	buf := make([]byte, chunk)
	arrived := false
	for {
		// Armed only around the read: a track waiting for a turn to finish is not stalled, and
		// counting that time would end it for being interrupted.
		waited = limit()
		watchdog := time.AfterFunc(waited, giveUp)
		n, err := io.ReadFull(src, buf)
		watchdog.Stop()

		if n >= frame {
			// Audio the device can play has arrived: a checked play has its answer, whether or not
			// the speaker is free to take it yet.
			if !arrived && t.heard != nil {
				arrived = true
				t.heardOnce.Do(func() { close(t.heard) })
			}
			// Read ahead of the wait by one chunk, so the answer does not wait on the speaker; the
			// queue still takes no more than it has room for.
			if err := m.wait(ctx); err != nil {
				return err
			}
			m.feed(t, buf[:n-n%frame])
		}
		switch {
		case err == nil:
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			return m.settle(ctx)
		case fetch.Err() != nil && ctx.Err() == nil:
			return fmt.Errorf("nothing arrived for %s", waited)
		default:
			return err
		}
	}
}

// held is whether the track may not go on now: paused, or the speaker taken by a reply (wait).
func (m *Stream) held() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gate != nil
}

// holdState is held, and the count of holds so far for heldSince.
func (m *Stream) holdState() (held bool, holds uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gate != nil, m.gates
}

// heldSince is whether the track is held up now, or was at any time since holdState counted holds: a
// hold that began and ended in between counts too.
func (m *Stream) heldSince(holds uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gate != nil || m.gates != holds
}

// wait holds the stream until it may play and the queue has room for more.
func (m *Stream) wait(ctx context.Context) error { return m.waitUnless(ctx, nil) }

// waitUnless is wait, except that while the track is held up it returns as soon as readOn, if not nil,
// says the track is read on through the hold (receive). A pause that comes while it waits on a hold
// makes a gate of its own, which wakes it to ask again (pause).
func (m *Stream) waitUnless(ctx context.Context, readOn func() bool) error {
	for {
		m.mu.Lock()
		gate := m.gate
		m.mu.Unlock()

		if gate != nil {
			if readOn != nil && readOn() {
				return nil
			}
			select {
			case <-gate:
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}

		m.replay()
		if m.out.Queued() < ahead {
			return nil
		}

		select {
		case <-time.After(pace):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// settle waits for what has been queued to play out, so the track is not reported finished while
// the last of it is still sounding.
func (m *Stream) settle(ctx context.Context) error {
	for {
		if err := m.wait(ctx); err != nil {
			return err
		}
		if m.out.Queued() == 0 {
			return nil
		}

		select {
		case <-time.After(pace):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// generate feeds the speaker from a generator instead of a socket, for as long as the track lasts.
// Both channels get the same samples: one enclosure, one driver.
//
// The buffer is filled again each time round, so queue is free to scale it in place on its way out.
func (m *Stream) generate(ctx context.Context, t *track, fill noise.Fill) error {
	mono := make([]float32, chunk/frame)
	samples := make([]int16, len(mono)*speaker.Channels)

	for {
		if err := m.wait(ctx); err != nil {
			return err
		}

		fill(mono)
		for i, v := range mono {
			s := int16(v * math.MaxInt16)
			samples[i*speaker.Channels] = s
			samples[i*speaker.Channels+1] = s
		}
		m.queue(t, samples)
	}
}

func (m *Stream) feed(t *track, pcm []byte) {
	samples := make([]int16, len(pcm)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(pcm[i*2:]))
	}
	m.queue(t, samples)
}

// queue hands samples over, unless the speaker was taken away in the meantime or this is no longer
// the track being played.
//
// The track has to be checked as well as the gate. Stopping opens the gate to release the goroutine
// waiting on it, and what that goroutine does next is read whatever the socket already holds — so
// without this it can put a chunk of a track that has been stopped into a queue that was just
// flushed, and the speaker plays it.
func (m *Stream) queue(t *track, samples []int16) { m.offer(t, samples) }

// offer is queue, saying whether the samples are dealt with: queued, or dropped for a track that is
// over. False is a track held up (paused, or the speaker taken from it) as the samples arrived: they
// are still its to play once it may.
func (m *Stream) offer(t *track, samples []int16) bool {
	m.write.Lock()
	defer m.write.Unlock()

	m.mu.Lock()
	gated, gone := m.gate != nil, m.track != t
	m.mu.Unlock()
	if gone {
		return true
	}
	if gated {
		return false
	}

	m.attenuate(samples)
	m.out.Play(samples)
	t.queued += uint64(len(samples))
	return true
}

// Heard is how far into the received track named name the room has heard, and whether that is the
// track loaded now: what it queued, less what is still waiting in the queue, kept aside for a pause,
// or on its way through the card. A video's sound is its clock (feature/video).
func (m *Stream) Heard(name string) (time.Duration, bool) {
	if m == nil {
		return 0, false
	}
	m.write.Lock()
	defer m.write.Unlock()
	m.mu.Lock()
	t := m.track
	kept := len(m.rewind)
	m.mu.Unlock()
	if t == nil || !t.received || t.item != name {
		return 0, false
	}
	return m.heardOf(t, kept), true
}

// heardOf is how far into t, the track loaded, the room has heard, kept samples being set aside for a
// pause. Wants write.
func (m *Stream) heardOf(t *track, kept int) time.Duration {
	frames := int64(t.queued/speaker.Channels) - int64(m.out.Queued()) - int64(kept/speaker.Channels)
	at := time.Duration(frames)*time.Second/speaker.Rate - speaker.OutputLatency
	return max(at, 0)
}

// Named is what the track started with title is doing, while it is the one loaded (ok): paused or not,
// whether any of it has reached the speaker yet (heard; until then it is still arriving), and how far
// into it the room has heard. It is how a program that started its own track (PlayNamed) follows it,
// and it says nothing about any other track.
func (m *Stream) Named(title *Title) (paused, heard bool, at time.Duration, ok bool) {
	if m == nil || title == nil {
		return false, false, 0, false
	}
	m.write.Lock()
	defer m.write.Unlock()
	m.mu.Lock()
	t := m.track
	paused, kept := m.paused, len(m.rewind)
	m.mu.Unlock()
	if t == nil || t.title != title {
		return false, false, 0, false
	}
	select {
	case <-t.heard:
		heard = true
	default:
	}
	return paused, heard, m.heardOf(t, kept), true
}

// Requeue ducks what is already queued, which is up to a second of music the room would otherwise hear
// at full volume before anything scaled on its way in. Only the track is in there: a chime is mixed in
// after ducking, and so keeps its own level rather than fading with what is underneath it.
func (m *Stream) Requeue() {
	m.write.Lock()
	defer m.write.Unlock()

	m.out.Adjust(m.attenuate)
}

// attenuate applies the duck, moving toward the target rather than jumping to it. Wants write, which
// queue already holds.
//
// It rewrites the caller's slice, which is only ever a buffer feed just decoded. What replay puts back
// has been through here already and must not be scaled twice.
func (m *Stream) attenuate(samples []int16) {
	if m.gain == 1 && m.target == 1 {
		return
	}

	const step = 1.0 / rampSamples
	for i, s := range samples {
		switch {
		case m.gain < m.target:
			m.gain = min(m.gain+step, m.target)
		case m.gain > m.target:
			m.gain = max(m.gain-step, m.target)
		}
		samples[i] = int16(float32(s) * m.gain)
	}
}

// header reads past the WAV header and leaves the reader on the first sample.
//
// Home Assistant streams the file as ffmpeg produces it, which means the sizes in the header were
// written before the length was known: the data chunk runs until the connection ends, whatever it
// claims. The format is worth checking, though — the wrong rate or channel count is a track played
// at the wrong speed rather than an error anyone would see.
func header(r *bufio.Reader) error {
	var riff [12]byte
	if _, err := io.ReadFull(r, riff[:]); err != nil {
		return fmt.Errorf("reading the WAVE header: %w", err)
	}
	if string(riff[0:4]) != "RIFF" || string(riff[8:12]) != "WAVE" {
		return fmt.Errorf("not a WAVE stream: %q", riff[0:4])
	}

	for {
		var head [8]byte
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return fmt.Errorf("reading a WAVE chunk: %w", err)
		}
		id := string(head[0:4])
		size := int64(binary.LittleEndian.Uint32(head[4:8]))

		if id == "data" {
			return nil
		}

		// Everything before the samples is a handful of bytes. A size larger than that is a stream
		// that is not what it says it is, and allocating from it is how that becomes our problem.
		if size > chunk {
			return fmt.Errorf("%q chunk is %d bytes", id, size)
		}

		body := make([]byte, size+size%2)
		if _, err := io.ReadFull(r, body); err != nil {
			return fmt.Errorf("reading the %q chunk: %w", id, err)
		}
		if id == "fmt " {
			if err := supported(body[:size]); err != nil {
				return err
			}
		}
	}
}

// supported checks a fmt chunk against what the codec takes.
func supported(fmtChunk []byte) error {
	if len(fmtChunk) < 16 {
		return fmt.Errorf("short fmt chunk: %d bytes", len(fmtChunk))
	}

	channels := binary.LittleEndian.Uint16(fmtChunk[2:])
	rate := binary.LittleEndian.Uint32(fmtChunk[4:])
	bits := binary.LittleEndian.Uint16(fmtChunk[14:])

	if channels != speaker.Channels || rate != speaker.Rate || bits != 16 {
		return fmt.Errorf("cannot play %d Hz %d channel %d bit audio", rate, channels, bits)
	}
	return nil
}

// safeURL is a media address as the log says it: without a login, a query or a fragment, where a
// token or a password is carried. Anything that is not an address (a sound's name) is as it is.
func safeURL(raw string) string {
	u, err := neturl.Parse(raw)
	if err != nil && strings.Contains(raw, "://") {
		return Shown(raw) // an address all the same, and its query may still hold a token
	}
	if err != nil || u.Host == "" {
		return raw
	}
	u.User = nil
	if u.RawQuery != "" {
		u.RawQuery = "…"
	}
	u.Fragment = ""
	return u.String()
}

// safeErr is err's words with the address in them said as safeURL says it. The address a Go error names is
// not always raw: after a redirect it is where that led, and a password in it is ***. Shown says that one.
// A nil err (a stream that ended cleanly) reads as it does in the log.
func safeErr(err error, raw string) string {
	if err == nil {
		return "<nil>"
	}
	s := err.Error()
	if at := (*neturl.Error)(nil); errors.As(err, &at) {
		if at.Op == "parse" { // its reason quotes a piece of the address, and that can be of the password
			s = strings.ReplaceAll(s, at.Error(), Shown(at.URL))
		}
		s = strings.ReplaceAll(s, strconv.Quote(at.URL), strconv.Quote(Shown(at.URL)))
	}
	if raw == "" {
		return s
	}
	return strings.ReplaceAll(s, raw, safeURL(raw))
}
