package media

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// PCMSource is raw interleaved S16_LE arriving from somewhere else: a phone playing to the device over
// Bluetooth, through bluez-alsa. Close ends a read that is waiting.
type PCMSource interface {
	io.ReadCloser
	SetReadDeadline(time.Time) error
}

// BluetoothPrefix starts the name a phone's audio over Bluetooth is played under, before the phone's own
// name (feature/btaudio), so whoever names what plays can tell it from the other received tracks.
const BluetoothPrefix = "Bluetooth: "

// LineInName is the name the jack's line in is played under (feature/linein).
const LineInName = "Line in"

// logged is what the log says of the received track named item: the receivers' and the video's names
// as they are, and only "Bluetooth" for a phone's, whose name (often its owner's: "Sam's iPhone") is
// not for the log or a diagnostics download.
func logged(item string) string {
	if strings.HasPrefix(item, BluetoothPrefix) {
		return strings.TrimSuffix(BluetoothPrefix, ": ")
	}
	return item
}

// keepWhileHeld names the received tracks whose audio is kept, not dropped, when it arrives while
// the track is held up (KeepWhileHeld).
var keepWhileHeld sync.Map

// KeepWhileHeld marks the received track named name as one whose audio is never dropped for arriving
// while it is paused or a reply has the speaker: the video's (feature/video), whose sound is its
// picture's clock. Bluetooth, AirPlay, Spotify Connect and DLNA music keep the old way.
func KeepWhileHeld(name string) { keepWhileHeld.Store(name, true) }

func keepsWhileHeld(name string) bool {
	_, ok := keepWhileHeld.Load(name)
	return ok
}

// pendingTo names the received tracks whose sender is told how much of what it sent is still to be heard
// (TellPending).
var pendingTo sync.Map

// TellPending has tell called, each time audio of the received track named name is queued, with how long
// until the newest of it is heard: what waits in the speaker's queue, then the speaker's ring. A sender
// that times its own audio (AirPlay) keeps in step with that, as it would with a sound card it can ask.
func TellPending(name string, tell func(pending time.Duration)) { pendingTo.Store(name, tell) }

// offeredHook, when set, hears how each offer of received audio went; tests wait on it.
var offeredHook atomic.Pointer[func(item string, ok bool)]

// offered is offer, for received audio, told to offeredHook.
func (m *Stream) offered(t *track, samples []int16) bool {
	ok := m.offer(t, samples)
	if h := offeredHook.Load(); h != nil {
		(*h)(t.item, ok)
	}
	return ok
}

// receiveQuiet is how long a remote may send nothing before its track ends. A phone that is paused
// stops sending; ending the track lets Home Assistant's media, or the next thing asked for, play, and
// the phone takes the speaker again the moment it starts once more.
const receiveQuiet = 5 * time.Second

// PlayPCM plays audio a remote is sending, replacing whatever was playing: the last thing started
// wins, as on any speaker. Everything else about it is a track, so a turn ducks or pauses it, a reply
// waits it out, and Home Assistant sees the speaker playing.
func (m *Stream) PlayPCM(name string, src PCMSource, rate, channels int) {
	if m == nil {
		_ = src.Close()
		return
	}
	if rate <= 0 || channels < 1 || channels > 2 {
		slog.Warn("cannot play received audio", "from", logged(name), "rate", rate, "channels", channels)
		_ = src.Close()
		return
	}

	t, ctx := m.start(&track{item: name, received: true})
	slog.Info("playing received audio", "from", logged(name), "rate", rate, "channels", channels)

	safe.Go("received audio", func() {
		// A phone that stopped sending is not a stream to put back on: it is somebody walking away.
		// Deferred, so a source that panics (a decoder fed a lying stream) still lets the speaker go.
		defer m.finished(t, false)
		stop := context.AfterFunc(ctx, func() { _ = src.Close() })
		defer stop()
		defer src.Close()

		err := m.receive(ctx, t, src, newToSpeaker(rate, channels))
		if err != nil && ctx.Err() == nil {
			slog.Warn("received audio ended", "from", logged(name), "err", err)
		}
	})
}

// Receiving is the name of what is being played from a remote, empty when the track is not one.
func (m *Stream) Receiving() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.track == nil || !m.track.received {
		return ""
	}
	return m.track.item
}

// ReceivedAudibleAt is when the received track loaded now last sent audio louder than silence, zero if
// it has not, or none is loaded: what a track before it sent does not count.
func (m *Stream) ReceivedAudibleAt() time.Time {
	if m == nil {
		return time.Time{}
	}
	m.mu.Lock()
	t := m.track
	m.mu.Unlock()
	if t == nil || !t.received {
		return time.Time{}
	}
	if at := t.heardAt.Load(); at != 0 {
		return time.Unix(0, at)
	}
	return time.Time{}
}

// pausedOn is whether t is the track loaded and the listener has it paused, and when its sender took
// that pause: zero until it has (pauseTook).
func (m *Stream) pausedOn(t *track) (paused bool, taken time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.track != t || !m.paused {
		return false, time.Time{}
	}
	return true, m.pauseTaken
}

// senderPausedOn is whether t is the track loaded and its sender paused it on its own (ReceiverPaused).
func (m *Stream) senderPausedOn(t *track) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.track == t && m.paused && m.bySender
}

// SenderPaused is whether the track loaded is a received one its sender paused on its own
// (ReceiverPaused), rather than one paused from here.
func (m *Stream) SenderPaused() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.track != nil && m.track.received && m.paused && m.bySender
}

// pauseSeq is which pause is in effect, or was last (pauses), for pauseTook to tell its answer by.
func (m *Stream) pauseSeq() uint64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pauses
}

// pauseTook is the sender of the received track named name taking the listener's pause seq (pauseSeq
// as it was asked), now. Only the first word of it counts, and only while that track is loaded and
// paused by that same pause: an answer to an earlier pause, late behind a play and another pause, is
// not this one's.
func (m *Stream) pauseTook(name string, seq uint64, now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.track != nil && m.track.received && m.track.item == name && m.paused && m.pauses == seq &&
		m.pauseTaken.IsZero() {
		m.pauseTaken = now
	}
}

// waitUntaken holds the received tracks that stay paused here when their sender cannot be asked to pause
// (WaitUntaken).
var waitUntaken sync.Map

// WaitUntaken has the received track named name stay, paused, when the sender does not take a pause from
// here, rather than end. The sender plays on, and what it sends goes by unheard, so a play here comes back
// in where the sender has got to. An AirPlay 2 sender is the one: it gives the device no way back to it, and
// a speaker in a group of several that ended its track sat silent in the group, with nothing here to play,
// until it was taken out and added again (techo5-dot#250).
func WaitUntaken(name string) { waitUntaken.Store(name, true) }

// pauseMissed is the sender of the received track named name not taking the listener's pause seq. The
// track ends, or with WaitUntaken stays paused here; either way only while it is paused, and for
// WaitUntaken by that same pause.
func (m *Stream) pauseMissed(name string, seq uint64) {
	if _, ok := waitUntaken.Load(name); !ok {
		m.stopPaused(name)
		return
	}
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.track != nil && m.track.received && m.track.item == name && m.paused && !m.bySender && m.pauses == seq {
		m.untaken = true
	}
}

// untakenOn is whether t is the track loaded, paused here with its sender playing on (WaitUntaken).
func (m *Stream) untakenOn(t *track) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.track == t && m.untaken
}

// untakenQuiet is how long the sender of such a track may send nothing before the track ends. It has
// stopped, and what it sends next is a track of its own, which plays: pausing and playing on the phone
// brings a speaker back. Short, since the phone may play again within moments.
const untakenQuiet = 2 * time.Second

// receive reads what the remote sends and queues it, until the remote goes quiet or the track is
// replaced.
func (m *Stream) receive(ctx context.Context, t *track, src PCMSource, conv *toSpeaker) error {
	buf := make([]byte, chunk-chunk%(conv.channels*2))
	var carry []byte
	phone := strings.HasPrefix(t.item, BluetoothPrefix)
	var on sendingOn
	var again playingAgain
	short := &ranShort{item: t.item}
	defer short.done()
	// A phone is read on while the track is held up, and what it sends goes (offered): left unread,
	// what a phone that plays again sends piles up in bluez-alsa until it overflows, and the track
	// plays again with a piece of it missing, half a second in. The same goes for a hold that is not
	// a pause (a reply, a timer, an announcement): the phone plays on through it, so what it sends
	// meanwhile is dropped and the music comes back where the phone has got to, as live audio does.
	// Left unread instead (as before), it came back late by however much bluez-alsa held, after a
	// gap where the rest overflowed, and stayed that far behind the phone for the rest of the track.
	//
	// Any other received track is read on only while paused with its sender (pausedAtSender): what an
	// AirPlay receiver writes between the pause here and the sender's own is a tail the sender sends
	// again as it plays. Left in the pipe, it played first on the resume, and the receiver, counting it
	// as audio still to be heard, laid less of its own silent lead in front of the sender's first frame.
	// Held up any other way (a reply over music) the track waits unread, as before.
	//
	// Line in is as live as a phone: nothing can ask what is on the cable to wait.
	readOn := func() bool { return phone || t.item == LineInName || m.pausedWithSender(t) }
	for {
		heldFirst, holdsFirst := m.holdState()
		if err := m.waitUnless(ctx, readOn); err != nil {
			return err
		}
		if heldFirst || m.heldSince(holdsFirst) {
			short.read = time.Time{} // held up in the wait above: not this side being late
		}

		// Armed only around the read, as for a url: waiting for a reply to finish is not the remote
		// going quiet.
		quiet := receiveQuiet
		if m.untakenOn(t) {
			quiet = untakenQuiet
		}
		_ = src.SetReadDeadline(time.Now().Add(quiet))
		// What emptied the queue while the track was held up (a pause, a reply) was meant to.
		short.from(m.out.Splices())
		// Held before the read, after it, or at any time between: a hold that ended while the read
		// waited, or began and ended within it, emptied the queue on purpose too.
		heldBefore, holds := m.holdState()
		asked := time.Now()
		short.asks(asked)
		n, err := src.Read(buf)
		short.waited(n, time.Since(asked))
		short.read = time.Now()
		var samples []int16
		in, whole := carry, 0
		if n > 0 {
			in = append(carry, buf[:n]...)
			whole = len(in) - len(in)%(conv.channels*2)
			samples = conv.run(in[:whole])
		}
		if paused, taken := m.pausedOn(t); phone && receiverControl(t.item) != nil &&
			on.heard(paused, taken, time.Now(), audible(samples)) {
			// It took the pause and went on playing: the wrong player was asked, or an app that does not
			// listen. Paused here it would play to nobody for good; it ends, as for a pause not taken.
			if m.stopPaused(t.item) {
				slog.Info("a phone went on playing after it took a pause; its track here ends", "item", logged(t.item))
				return nil
			}
		}
		if phone && m.senderPlays != nil && again.heard(m.senderPausedOn(t), time.Now(), audible(samples)) {
			m.senderPlays(t.item)
		}
		if n > 0 {
			if audible(samples) {
				t.heardAt.Store(time.Now().UnixNano())
			}
			if keepsWhileHeld(t.item) {
				// Held up between the read and the queue (a pause, or a reply taking the speaker), what was
				// read waits for the track to go on rather than being dropped: a video's picture follows
				// its sound (Stream.Heard), and dropped, the sound would run ahead of it.
				for !m.offered(t, samples) {
					if err := m.wait(ctx); err != nil {
						return err
					}
				}
			} else {
				// Every other received track as it always was: what arrives while it is held up goes.
				m.offered(t, samples)
			}
			carry = append(carry[:0], in[whole:]...)
			short.queued(time.Duration(m.out.Queued()) * time.Second / speaker.Rate)
			short.look(m.out.Splices(), heldBefore || m.heldSince(holds), time.Now())
			if tell, ok := pendingTo.Load(t.item); ok {
				tell.(func(time.Duration))(time.Duration(m.out.Queued())*time.Second/speaker.Rate + speaker.OutputLatency)
			}
		}
		switch {
		case err == nil:
		case errors.Is(err, os.ErrDeadlineExceeded):
			// A sender paused along with the track sends nothing until it plays again (ReceiverControl):
			// the track waits for it, paused, rather than ending, until its receiver says the sender has
			// gone (ReceiverGone). One that was never asked has stopped by itself (untakenQuiet).
			if paused, _ := m.pausedOn(t); receiverControl(t.item) != nil && paused && !m.untakenOn(t) {
				continue
			}
			slog.Info("received audio went quiet", "item", logged(t.item))
			return nil
		case errors.Is(err, io.EOF), errors.Is(err, os.ErrClosed):
			return nil
		default:
			return err
		}
	}
}

// ranShortEvery is how often a received track running short is logged again while it goes on doing so.
const ranShortEvery = 30 * time.Second

// ranShort follows the gaps heard in a received track: its queue running dry part way through a buffer
// (speaker.Bed.Splices) while it plays, which is audio arriving later than it plays out. Without it a
// stutter left nothing in the log (techo5-dot#96). The first is logged at once, so it can be lined up
// with what the sender's receiver said around it, then at most once in ranShortEvery, and the count
// for the whole track as it ends. Each line has the longest the track waited for audio since the line
// before: a sender or a network that stopped shows as one long wait, a receiver that hands audio over
// too slowly as gaps with only short ones. It also has the longest the track took between two reads,
// which is this side being late, and the most sound that was queued: well under what the receiver keeps
// ahead (airplayLead), the queue was never filled again after an earlier gap or a skip.
type ranShort struct {
	item   string
	seams  uint64        // the speaker's count when last looked at
	times  int           // gaps in this track so far
	logged time.Time     // when one was last logged
	told   int           // times as last logged
	wait   time.Duration // the longest wait for audio since then
	read   time.Time     // when the last read came back, zero after a hold
	busy   time.Duration // the longest from one read to the next since the last line
	most   time.Duration // the most sound queued since the last line
}

// from starts counting from the speaker's count seams: whatever came before is not this read's.
func (r *ranShort) from(seams uint64) { r.seams = seams }

// waited takes how long one read waited, and the n bytes it brought. One that brought none is a sender that
// stopped or paused, not audio that came late: the last read of every track waits out receiveQuiet.
func (r *ranShort) waited(n int, d time.Duration) {
	if n > 0 {
		r.wait = max(r.wait, d)
	}
}

// asks takes when a read begins: the time since the last one came back was spent on this side.
func (r *ranShort) asks(now time.Time) {
	if !r.read.IsZero() {
		r.busy = max(r.busy, now.Sub(r.read))
	}
}

// queued takes how much sound is queued after a read was added to it.
func (r *ranShort) queued(d time.Duration) { r.most = max(r.most, d) }

// log writes the line, and starts the longest and the most of each again.
func (r *ranShort) log(more ...any) {
	slog.Warn("received audio ran short", append([]any{"item", logged(r.item), "times", r.times,
		"longest_wait_ms", r.wait.Milliseconds(), "longest_busy_ms", r.busy.Milliseconds(),
		"most_queued_ms", r.most.Milliseconds()}, more...)...)
	r.wait, r.busy, r.most = 0, 0, 0
}

// look takes the speaker's count of seams after a read was queued, and whether the track is held up,
// which empties its queue on purpose and is not counted.
func (r *ranShort) look(seams uint64, held bool, now time.Time) {
	n := seams - r.seams
	r.seams = seams
	if held {
		r.wait, r.busy, r.most, r.read = 0, 0, 0, time.Time{}
	}
	if held || n == 0 {
		return
	}
	r.times += int(n)
	if r.logged.IsZero() || now.Sub(r.logged) >= ranShortEvery {
		r.log()
		r.logged, r.told = now, r.times
	}
}

// done logs the count for the track as it ends, if there were gaps since the last line said so.
func (r *ranShort) done() {
	if r.times > r.told {
		r.log("track", "ended")
	}
}

// sendingBreak is the shortest break in what a phone sends that says it stopped: it sends a packet
// every few tens of milliseconds while it plays. sendingIgnored is how long after the phone took a
// pause one that sends on without such a break is taken not to have paused; a variable for the tests.
const sendingBreak = 500 * time.Millisecond

var sendingIgnored = 2 * time.Second

// audibleFloor is the level a sample has to reach to be the phone playing, about -42 dBFS: a phone
// that paused holds its stream open for a few seconds sending silence before it lets it go.
const audibleFloor = 256

// audible is whether samples carry anything over audibleFloor.
func audible(samples []int16) bool {
	for _, v := range samples {
		if v > audibleFloor || v < -audibleFloor {
			return true
		}
	}
	return false
}

// sendingOn watches a phone's track paused here for the phone going on playing as if it had not
// paused. One that paused stops within moments, or sends silence until it lets its stream go (a Pixel
// does for three seconds or so), and anything audible after a break is it playing again, which its
// Status follows. It is measured from when the phone took the pause, not from the pause here: the
// pause waits its turn behind whatever the phone was asked before (senderQueue) and can take seconds
// to reach it, and a phone plays on until it does. A pause the phone never takes ends the track
// anyway (tellSender), and one from the phone itself (ReceiverPaused) is not doubted.
type sendingOn struct {
	paused time.Time // the pause, as first seen here
	since  time.Time // the phone taking it, zero until it has
	last   time.Time // the last audio since the pause
	broke  bool      // a break since the phone took it: the phone did stop
}

// heard takes one read, at now, audible or not, while the track is paused here or not, with when the
// phone took the pause (zero until it has), and says whether the phone has played on without a break
// for sendingIgnored since it took it.
func (s *sendingOn) heard(paused bool, taken, now time.Time, audio bool) bool {
	if !paused {
		*s = sendingOn{}
		return false
	}
	if s.paused.IsZero() {
		s.paused, s.last = now, now
	}
	if taken.IsZero() {
		if audio {
			s.last = now
		}
		return false
	}
	if !s.since.Equal(taken) {
		s.since, s.broke = taken, false
	}
	if !audio || now.Sub(s.last) >= sendingBreak {
		s.broke = true
	}
	if audio {
		s.last = now
	}
	return !s.broke && now.Sub(s.since) >= sendingIgnored
}

// sendingAgain is how long a phone that paused on its own has to send audible audio, without a break
// of sendingBreak, to be taken as playing again: longer than the sounds a phone sends between songs
// with its music paused (an iPhone's keyboard clicks and notification sounds go over A2DP too, and
// start its stream), shorter than anyone waits for music they started. A variable for the tests.
var sendingAgain = 1500 * time.Millisecond

// playingAgain watches a phone's track the phone paused on its own for the phone playing again
// without its Status saying so: sendingAgain of audible audio with no break of sendingBreak in it. A
// pause from here is not watched: only a play from the phone says it means to play here again.
type playingAgain struct {
	since time.Time // the start of the audible run, zero with none
	last  time.Time // the last audible read in it
}

// heard takes one read, at now, audible or not, while the track is paused by the phone or not, and
// says whether the phone has now played for sendingAgain without a break.
func (a *playingAgain) heard(senderPaused bool, now time.Time, audio bool) bool {
	if !senderPaused {
		*a = playingAgain{}
		return false
	}
	if !audio {
		if !a.last.IsZero() && now.Sub(a.last) >= sendingBreak {
			*a = playingAgain{}
		}
		return false
	}
	if a.since.IsZero() || now.Sub(a.last) >= sendingBreak {
		a.since = now
	}
	a.last = now
	return now.Sub(a.since) >= sendingAgain
}

// PhonePlays follows what a phone sends for whether it is playing music. Its stream says nothing of
// that: a phone starts it for any app that opens its audio, playing or not (a browser coming back
// to the screen sends nothing but silence, for seconds or for half a minute), and holds it open for
// seconds after a pause, or for as long as it likes. It starts playing with sendingAgain of audible
// audio with no break of sendingBreak, as a phone that paused on its own plays again
// (playingAgain), and stops with receiveQuiet of nothing audible, as its track here would end.
type PhonePlays struct {
	again   playingAgain
	last    time.Time // the last audible read while it plays
	on      bool
	asked   bool      // asked to pause from here (Asked)
	askedAt time.Time // the first read after the ask, zero until then
}

// Asked says whether the phone has been asked to pause from here. For receiveQuiet after that, a
// break of sendingBreak with nothing audible ends its play, as a phone that takes the pause stops
// within moments, so its music after that is heard starting again: played again moments later, a
// phone whose play had not yet ended went on playing to nobody. One that plays on through those
// seconds ignored the pause, and the gaps between its songs are not taken for it stopping.
func (p *PhonePlays) Asked(pause bool) { p.asked, p.askedAt = pause, time.Time{} }

// Hear takes one read of what the phone sends, raw S16_LE, none for a read that waited for nothing,
// at now, and says whether the phone started or stopped playing with it.
func (p *PhonePlays) Hear(pcm []byte, now time.Time) (changed bool) {
	audio := audibleS16(pcm)
	if p.asked && p.askedAt.IsZero() {
		p.askedAt = now // measured on the reader's clock, which the ask is not read on
	}
	if p.on {
		quiet := now.Sub(p.last)
		if audio {
			p.last = now
			if p.asked && now.Sub(p.askedAt) >= receiveQuiet {
				p.asked = false // it played on through the pause
			}
		} else if quiet >= receiveQuiet || (p.asked && quiet >= sendingBreak) {
			*p = PhonePlays{}
			return true
		}
		return false
	}
	if p.again.heard(true, now, audio) {
		*p = PhonePlays{on: true, last: now}
		return true
	}
	return false
}

// Playing is whether the phone is playing music, as last heard.
func (p *PhonePlays) Playing() bool { return p.on }

// audibleS16 is audible for raw S16_LE.
func audibleS16(pcm []byte) bool {
	for i := 0; i+1 < len(pcm); i += 2 {
		if v := int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8); v > audibleFloor || v < -audibleFloor {
			return true
		}
	}
	return false
}

// toSpeaker turns what a remote sends (mono or stereo, at its own rate: phones pick 44.1 or 48 kHz,
// AirPlay sends 44.1) into the speaker's interleaved stereo at its rate. Another rate goes through
// lib/audio's band-limited converter, as a station does (resampler): straight lines between
// neighboring samples fold the treble's images back into it, a 10 kHz tone with a ghost at 13.9 kHz
// only 21 dB under it. Both keep their state across calls, so a stream read in pieces comes out
// continuous.
type toSpeaker struct {
	channels int
	rate     int
	step     float64 // input frames per output frame
	conv     *audio.Converter
	in       []int16

	// Straight lines, for a rate with no small ratio to the speaker's (NewConverter).
	pos    float64 // where the next output frame falls between prev and the next input frame
	prevL  int16
	prevR  int16
	primed bool
}

func newToSpeaker(rate, channels int) *toSpeaker {
	c := &toSpeaker{channels: channels, rate: rate, step: float64(rate) / speaker.Rate}
	if rate != speaker.Rate {
		c.conv = audio.NewConverter(rate, speaker.Rate, channels)
	}
	return c
}

// run converts whole input frames. The result is freshly allocated, since queue scales it in place.
func (c *toSpeaker) run(pcm []byte) []int16 {
	frames := len(pcm) / (c.channels * 2)
	if c.step == 1 && c.channels == speaker.Channels {
		out := make([]int16, frames*speaker.Channels)
		for i := range out {
			out[i] = int16(uint16(pcm[i*2]) | uint16(pcm[i*2+1])<<8)
		}
		return out
	}
	if c.conv == nil && c.step != 1 {
		return c.lines(pcm, frames)
	}

	c.in = c.in[:0]
	for i := range frames * c.channels {
		c.in = append(c.in, int16(uint16(pcm[i*2])|uint16(pcm[i*2+1])<<8))
	}
	samples := c.in
	if c.conv != nil {
		samples = c.conv.Run(c.in, make([]int16, 0, len(c.in)*speaker.Rate/c.rate+4*c.channels))
	}
	if c.channels == speaker.Channels {
		return samples
	}
	out := make([]int16, 0, len(samples)*speaker.Channels)
	for _, v := range samples {
		out = append(out, v, v)
	}
	return out
}

// lines is the fallback: straight lines between neighboring samples, the last frame of each call
// carried into the next.
func (c *toSpeaker) lines(pcm []byte, frames int) []int16 {
	out := make([]int16, 0, int(float64(frames)/c.step+2)*speaker.Channels)
	for f := 0; f < frames; f++ {
		o := f * c.channels * 2
		l := int16(uint16(pcm[o]) | uint16(pcm[o+1])<<8)
		r := l
		if c.channels == 2 {
			r = int16(uint16(pcm[o+2]) | uint16(pcm[o+3])<<8)
		}
		if !c.primed {
			c.prevL, c.prevR, c.primed = l, r, true
			continue
		}
		for c.pos < 1 {
			out = append(out,
				int16(float64(c.prevL)+(float64(l)-float64(c.prevL))*c.pos),
				int16(float64(c.prevR)+(float64(r)-float64(c.prevR))*c.pos))
			c.pos += c.step
		}
		c.pos -= 1
		c.prevL, c.prevR = l, r
	}
	return out
}
