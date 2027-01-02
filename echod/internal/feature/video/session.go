//go:build !dot && !panel

package video

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/vdec"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// TrackName is what the video's sound is called as a received track: what the media player and the
// screen's music pages see playing.
const TrackName = "Video"

// queueBytes bounds the frames decoded ahead of the picture, about 22 MB: half a second of the Show
// 5's frames. The sound runs ahead of the picture by about what this holds, since the decoder makes
// both as it goes.
const queueBytes = 22 << 20

// stuckFor is how long the frames may wait full, with the sound not moving and nothing paused, before
// the oldest is dropped: a stream whose sound comes later in the file than its picture would
// otherwise wait forever on a decoder waiting for the frames to be taken.
const stuckFor = 400 * time.Millisecond

// statsEvery is how often a playing video's numbers go in the log.
const statsEvery = 10 * time.Second

// Frame is one picture, ready for the panel (hardware/screen.PresentFrame), and its place in the video.
type Frame struct {
	Pix []byte
	N   int

	// NV12 is set for a frame the hardware decoder made: Pix is its packed NV12 (in the decoder's shared
	// memory), and NV12 says how the GPU takes it (hardware/screen.PresentMM21), already placed on the
	// canvas. PTS is its time in the video, which is when it is due. Nil and unset for the cores' frames.
	NV12   *gpu.MM21
	PTS    time.Duration
	HasPTS bool

	slot  *vdec.Slot // keeps the slot's memory mapped for as long as the frame is used
	gen   int        // the decoder's generation the frame belongs to (reopened after a change of picture)
	owner *session
}

// session is one video, from the request to its end.
type session struct {
	id      uint64
	req     Request
	u       *url.URL
	ctx     context.Context
	cancel  context.CancelFunc
	screen  Screen
	panelW  int
	panelH  int
	ended   func(s *session, err error, itself bool)
	changed func()
	// fallback replaces this session with one that decodes on the cores, where it was (Feature.fallbackSW);
	// false when it could not.
	fallback func(s *session) bool
	// noHW keeps the session off the hardware decoder: set on the one that replaced a session whose hardware
	// decode failed, so a failing helper is not tried again and again.
	noHW bool

	// Pipe-fed hardware-only video.stream session (stream.go): no URL, no network, no CPU fallback.
	stream bool
	// streamControl is the add-on's player for the device's controls (StreamRequest.Control).
	streamControl func(StreamCommand) bool
	streamInput   io.ReadCloser
	streamOnEnd   func(id uint64, err error, itself bool)
	streamErr     error // internal error (such as PresentMM21 failing) that ends a stream session with an error

	// pauses is held through setPaused and through the sound's handover (soundSource.begin), so a pause
	// or a resume never lands between the track becoming the clock and a pause held until then reaching
	// it. Taken before mu.
	pauses sync.Mutex

	mu     sync.Mutex
	cond   *sync.Cond
	info   Info
	rate   Rate
	probed bool // info is known: probed, or handed on by the session a seek replaced
	// decoding is the decoder's command line fixed, req.Start with it: a seek from here on starts a
	// session in this one's place (Feature.Seek), where before it only moves where this one starts.
	decoding bool
	// aspect is how the picture takes the screen (PlaceIn): AspectFit for a new video, and what the
	// session before had for one a seek or a change of the way started in its place (Feature.Refit).
	// Fixed with the decoder's command line, as req.Start is.
	aspect  Aspect
	dec     *decoder
	ready   []*Frame // decoded, oldest first
	free    []*Frame
	made    int  // frames there are buffers for
	most    int  // frames there may be
	read    int  // frames read off the pipe
	videoIn bool // the picture's pipe has ended
	shown   int
	dropped int
	playing bool // started (the first frame has arrived)
	// The hardware decoder's frames: gen counts the decoder's openings, newFrame makes the next frame for
	// a slot not made one yet, and hw says the session decodes on it.
	gen           int
	newFrame      func() *Frame
	hw            bool
	presentFailed bool          // the screen could not show a hardware frame; the cores take over
	hwBase        time.Duration // what is taken off a packet's time to be the video's time (a seek's start)

	// The clock. With sound, it is how far the room has heard (media.Player.Heard) until the sound runs
	// out, and the wall clock from there; without, the wall clock alone. wallBase is where the wall
	// clock was when it last started or stopped, wallFrom when it started (zero while it is stopped).
	sound      bool
	src        *soundSource
	soundIn    bool // the sound's pipe has ended
	soundGone  bool // the speaker was taken from it: the video is over
	wallBase   time.Duration
	wallFrom   time.Time
	wallPaused bool // a video with no sound, or with its sound run out, paused
	lastHeard  time.Duration
	lastClock  time.Duration // the wall clock's last answer: it does not go back
	lastMove   time.Time     // when the clock last moved, for stuckFor

	// The add-on's clock (video.stream "clock"): once one has come, an add-on stream's pictures follow
	// the add-on's player (Chromium's video.currentTime) instead of the wall clock, on the stream's own
	// times (frames keep their packet times, hwBase 0). extBase is where that clock was at extAt; it
	// runs at extRate unless extPaused.
	extOn     bool
	extBase   time.Duration
	extAt     time.Time
	extRate   float64
	extPaused bool
}

// Clock following (setExtClock): a report within extIgnore of where the clock already is changes
// nothing, one within extSnap is met a part (extSlew) at a time so the picture never judders, and a
// farther one (a seek, a stall) is jumped to.
const (
	extIgnore = 25 * time.Millisecond
	extSnap   = 250 * time.Millisecond
	extSlew   = 0.3
)

// extAhead: after the add-on's clock jumps back (a seek back on the same stream), queued frames due
// more than this past the new time are from where the clock was and would hold the picture until
// it came back round: they go.
const extAhead = time.Second

// dropAheadLocked drops queued frames due after limit. Caller holds s.mu.
func (s *session) dropAheadLocked(limit time.Duration) {
	kept := s.ready[:0]
	for _, fr := range s.ready {
		if s.due(fr) > limit {
			s.recycleLocked(fr)
			s.dropped++
			continue
		}
		kept = append(kept, fr)
	}
	for i := len(kept); i < len(s.ready); i++ {
		s.ready[i] = nil // the backing array would keep the frame, and its slot mapped
	}
	s.ready = kept
}

// extNowLocked is the add-on's clock now. Caller holds s.mu.
func (s *session) extNowLocked(now time.Time) time.Duration {
	if s.extPaused {
		return s.extBase
	}
	return s.extBase + time.Duration(float64(now.Sub(s.extAt))*s.extRate)
}

// holdExtClock stops or starts the add-on's clock where it is now, ahead of the report that will say
// so (a pause or a play sent from the device's controls). False when there is no clock yet or it
// already stands that way.
func (s *session) holdExtClock(paused bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.extOn || s.extPaused == paused {
		return false
	}
	now := time.Now()
	s.extBase, s.extAt = s.extNowLocked(now), now
	s.extPaused = paused
	if !paused {
		s.lastMove = now
	}
	s.cond.Broadcast()
	return true
}

// setExtClock takes a report of the add-on's player: at is the stream time it is presenting now,
// paused whether it stands still, rate its speed (1 when zero).
func (s *session) setExtClock(at time.Duration, paused bool, rate float64) {
	if rate <= 0 {
		rate = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now() // under the lock: reports that contend never move the clock's base back
	if !s.extOn {
		// From the wall clock to the add-on's: frames already queued go back onto the stream's own
		// times, and later ones keep theirs.
		for _, fr := range s.ready {
			if fr.HasPTS {
				fr.PTS += s.hwBase
			}
		}
		first := time.Duration(-1)
		if len(s.ready) > 0 && s.ready[0].HasPTS {
			first = s.ready[0].PTS
		}
		s.hwBase = 0
		s.extOn = true
		s.extBase, s.extAt = at, now
		// The oldest queued frame against the add-on's clock: a constant gap here on every stream
		// would be a timeline shift (an edit list) rather than the stream's own place.
		slog.Info("video: following the add-on's clock", "id", s.id, "clock", at, "first_frame", first, "queued", len(s.ready))
	} else {
		cur := s.extNowLocked(now)
		diff := at - cur
		switch {
		case paused != s.extPaused || diff >= extSnap || diff <= -extSnap:
			s.extBase = at
			if diff <= -extSnap {
				s.dropAheadLocked(at + extAhead)
			}
		case diff > extIgnore || diff < -extIgnore:
			s.extBase = cur + time.Duration(float64(diff)*extSlew)
		default:
			s.extBase = cur
		}
		s.extAt = now
	}
	s.extPaused, s.extRate = paused, rate
	if !paused {
		s.lastMove = now
	}
	s.cond.Broadcast()
}

func newSession(id uint64, req Request, u *url.URL, scr Screen, panelW, panelH int) *session {
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{id: id, req: req, u: u, ctx: ctx, cancel: cancel, screen: scr, panelW: panelW, panelH: panelH}
	s.cond = sync.NewCond(&s.mu)
	s.most = max(queueBytes/max(FrameBytes(panelW, panelH), 1), 3)
	return s
}

// scrub takes addresses out of what ffmpeg said, as Redacted does: any of them (the one asked for, a
// redirect's, a playlist's parts) can carry a password or a server's token.
func (s *session) scrub(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(scrubURLs(err.Error()))
}

var reURL = regexp.MustCompile(`(?i)\bhttps?://[^\s'"]+`)

func scrubURLs(msg string) string {
	return reURL.ReplaceAllStringFunc(msg, func(raw string) string {
		if u, err := url.Parse(raw); err == nil {
			return Redacted(u)
		}
		return "the address"
	})
}

// run plays the video until it ends, fails or is stopped.
func (s *session) run(insecure bool) {
	err, itself := s.play(insecure)
	if errors.Is(err, errFallbackSW) {
		// The hardware decoder failed after the picture had begun: the cores carry on from here, and
		// this session ends as one a seek replaced does (nothing shown, no error).
		if s.fallback == nil || !s.fallback(s) {
			err = errors.New("the hardware decoder stopped")
		} else {
			err, itself = nil, false
		}
	}
	s.mu.Lock()
	streamErr := s.streamErr
	s.mu.Unlock()
	if streamErr != nil {
		err, itself = streamErr, false
	} else if s.ctx.Err() != nil {
		// Stopped from outside (a stop, another video, a seek's session in its place): whatever failed
		// after that failed because of it (the decoder not started, its network refused), and is not
		// the video failing.
		err, itself = nil, false
	}
	s.cancel()
	s.mu.Lock()
	dec := s.dec
	s.videoIn = true
	// The frames go with the session: some 22 MB, which nothing reads again. A frame the screen still
	// has comes back to a list nobody takes from, and goes with it.
	s.ready, s.free = nil, nil
	s.cond.Broadcast()
	s.mu.Unlock()
	if dec != nil {
		dec.stop()
	}
	if src := s.sound0(); src != nil {
		soundTurns.Lock()
		src.end()
		soundTurns.Unlock()
	}
	err = s.scrub(err)
	if s.stream && err != nil {
		// The add-on is told "error" and plays it itself, and nothing on the screen says so.
		slog.Warn("video: the hardware stream failed", "id", s.id, "err", err)
	}
	s.ended(s, err, itself)
}

// aspect0 is how the session's picture takes the screen.
func (s *session) aspect0() Aspect {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.aspect
}

// sound0 is the sound's source, once there is one.
func (s *session) sound0() *soundSource {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.src
}

// stop ends the session from outside: stopped, or replaced by another video. quiet silences what of
// its sound the speaker still has queued, which a video that ends by itself plays out instead.
func (s *session) stop(quiet bool) {
	s.cancel()
	src := s.sound0()
	if src == nil {
		return
	}
	soundTurns.Lock()
	defer soundTurns.Unlock()
	if started := src.end(); quiet && started && media.Get().Receiving() == TrackName {
		media.Get().Stop()
	}
}

func (s *session) play(insecure bool) (error, bool) {
	if s.stream {
		return s.playStream()
	}
	began := time.Now()
	// The network it may reach is everything but the device itself, by the kernel's fence or through
	// the daemon's proxy (fence.go, guard.go): nothing is decoded until one of them holds.
	proxy, err := netGuard(s.ctx)
	if err != nil {
		return err, false
	}
	s.mu.Lock()
	probed := s.probed
	s.mu.Unlock()
	// A session a seek started knows what the video is from the one before it: asking the server
	// again would only hold the picture up.
	if !probed {
		info, err := probe(s.ctx, Decoding{URL: s.u.String(), Insecure: insecure, Proxy: proxy, Referer: s.req.Referer, UserAgent: s.req.UserAgent})
		if s.ctx.Err() != nil {
			return nil, false
		}
		if err != nil {
			return err, false
		}
		s.mu.Lock()
		s.info, s.rate, s.probed = info, FrameRate(info.FPS), true
		s.sound = info.AudioIndex >= 0
		s.mu.Unlock()
		fit := FitIn(info, s.screen)
		slog.Log(context.TODO(), s.level(), "video: playing", "id", s.id, "url", Redacted(s.u), "video", info.VideoCodec,
			"size", itoa(info.Width)+"x"+itoa(info.Height), "fps", info.FPS, "shown", itoa(fit.W)+"x"+itoa(fit.H),
			"sound", info.AudioCodec, "silent", !s.sound, "duration", info.Duration.Round(time.Second),
			"probed in", time.Since(began).Round(time.Millisecond))
	}
	// Where it starts is fixed here, with the decoder's command line: a seek from now on is a new
	// session. A video that says no length cannot be moved through, and one asked to start past its end
	// starts at its start.
	s.mu.Lock()
	info := s.info
	from := s.req.Start
	if from > 0 && (info.Duration <= 0 || from >= info.Duration) {
		slog.Info("video: not started where asked", "id", s.id, "at", from.Round(time.Second), "duration", info.Duration.Round(time.Second))
		from = 0
	}
	s.req.Start, s.decoding = from, true
	aspect := s.aspect
	s.mu.Unlock()
	s.changed()

	dec, readErr, err := s.decode(Decoding{URL: s.u.String(), Info: info, Screen: s.screen, CAFile: caFileIf(), Insecure: insecure, Proxy: proxy, Start: from, Aspect: aspect, Referer: s.req.Referer, UserAgent: s.req.UserAgent})
	if err != nil {
		return err, false
	}
	if s.ctx.Err() != nil {
		return nil, false
	}
	if errors.Is(readErr, errFallbackSW) {
		return errFallbackSW, false
	}
	// The picture has ended: what is left of it is shown, then the video is over.
	for {
		s.mu.Lock()
		left, gone := len(s.ready), s.soundGone
		s.mu.Unlock()
		if gone {
			return nil, false
		}
		if left == 0 {
			break
		}
		select {
		case <-s.ctx.Done():
			return nil, false
		case <-time.After(50 * time.Millisecond):
		}
	}
	<-dec.done
	s.mu.Lock()
	read := s.read
	s.mu.Unlock()
	switch {
	case s.ctx.Err() != nil:
		return nil, false
	case readErr != nil && !errors.Is(readErr, io.EOF):
		return readErr, false
	case read == 0 || dec.err != nil:
		// No picture at all, or the decoder failed partway (a connection lost, a stream it could not
		// read): not a video that played to its end.
		return dec.why(), false
	}
	return nil, true
}

// decode starts the decoder and reads the picture until it ends: on the hardware decoder when the stream
// takes it (hw.go), and where that fails before the first frame, or does not apply, on the cores. The
// error returned is of starting; the one beside the decoder is how the picture ended.
func (s *session) decode(d Decoding) (*decoder, error, error) {
	if dec, readErr, ok := s.decodeHW(d); ok {
		return dec, readErr, nil
	}
	dec, err := start(s.ctx, DecodeArgs(d), true, s.sound)
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	s.dec = dec
	s.mu.Unlock()

	if s.sound {
		src := &soundSource{f: dec.audio, s: s, quit: make(chan struct{})}
		s.mu.Lock()
		s.src = src
		s.mu.Unlock()
		safe.Go("video sound", src.begin)
	}
	return dec, s.readFrames(dec.video), nil
}

// readFrames reads the picture off its pipe until it ends.
func (s *session) readFrames(r *os.File) error {
	size := FrameBytes(s.panelW, s.panelH)
	stats := time.NewTicker(statsEvery)
	defer stats.Stop()
	shown, dropped := 0, 0
	for {
		fr := s.buffer()
		if fr == nil {
			return nil // stopped
		}
		if _, err := io.ReadFull(r, fr.Pix[:size]); err != nil {
			s.mu.Lock()
			s.free = append(s.free, fr)
			s.videoIn = true
			s.mu.Unlock()
			return err
		}
		s.mu.Lock()
		fr.N = s.read
		s.read++
		s.ready = append(s.ready, fr)
		first := !s.playing
		s.playing = true
		if first {
			s.lastMove = time.Now()
			if !s.sound {
				s.wallFrom = time.Now()
			}
		}
		s.mu.Unlock()
		if first {
			s.changed()
		}
		select {
		case <-stats.C:
			s.mu.Lock()
			sh, dr := s.shown-shown, s.dropped-dropped
			shown, dropped = s.shown, s.dropped
			s.mu.Unlock()
			slog.Log(context.TODO(), s.level(), "video: playing", "id", s.id, "shown", sh, "dropped", dr, "at", s.clock().Round(100*time.Millisecond),
				"fps", float64(sh)/statsEvery.Seconds())
		default:
		}
	}
}

// buffer is a free frame buffer, waiting for one while the frames decoded ahead are as many as there
// may be. Nil once the video is over.
func (s *session) buffer() *Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if s.ctx.Err() != nil {
			return nil
		}
		if n := len(s.free); n > 0 {
			fr := s.free[n-1]
			s.free = s.free[:n-1]
			return fr
		}
		// What is queued counts too: after the hardware decoder reopened for a new picture size, the
		// old stream's frames still waiting to be shown hold their memory, and a stream that changed its
		// size every few frames would otherwise stack a new set of buffers on them each time.
		if s.made < s.most && len(s.ready) < s.most {
			s.made++
			if s.newFrame != nil {
				return s.newFrame()
			}
			return &Frame{Pix: make([]byte, FrameBytes(s.panelW, s.panelH))}
		}
		// Full. Waiting is right while the clock moves or the video is paused; full with the clock
		// standing still, the decoder is waiting on these frames to make the sound that would move
		// it, and the oldest goes.
		if len(s.ready) > 0 && !s.pausedLocked() && time.Since(s.lastMove) > stuckFor {
			s.dropped++
			s.lastMove = time.Now()
			fr := s.ready[0]
			s.ready[0] = nil // the backing array would keep the frame, and its slot mapped
			s.ready = s.ready[1:]
			if fr.gen != s.gen {
				continue // a closed decoder's frame: dropped, never a buffer for the open one
			}
			return fr
		}
		s.waitLocked(50 * time.Millisecond)
	}
}

// waitLocked waits on the session's condition for at most d. Wants mu.
func (s *session) waitLocked(d time.Duration) {
	t := time.AfterFunc(d, func() {
		s.mu.Lock()
		s.cond.Broadcast()
		s.mu.Unlock()
	})
	s.cond.Wait()
	t.Stop()
}

// due is when a frame is due: its own time for one the hardware decoder made, else from its place in
// the video.
func (s *session) due(fr *Frame) time.Duration {
	if fr.HasPTS {
		return fr.PTS
	}
	return s.at(fr.N)
}

// recycleLocked takes a frame back for reuse, unless it belongs to a decoder that has been closed since.
func (s *session) recycleLocked(fr *Frame) {
	if fr.gen == s.gen {
		s.free = append(s.free, fr)
	}
}

// at is when frame n is due, from the start of the video.
func (s *session) at(n int) time.Duration {
	r := s.rate
	if r.Num <= 0 {
		r = Rate{30, 1}
	}
	return time.Duration(int64(n) * int64(r.Den) * int64(time.Second) / int64(r.Num))
}

// next is the frame due now, if one is, dropping those a later frame has already overtaken; else how
// long until the next one is due.
func (s *session) next() (*Frame, time.Duration) {
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ready) == 0 {
		return nil, 10 * time.Millisecond
	}
	for len(s.ready) > 1 && s.due(s.ready[1]) <= now {
		s.recycleLocked(s.ready[0])
		s.ready[0] = nil // the backing array would keep the frame, and its slot mapped
		s.ready = s.ready[1:]
		s.dropped++
	}
	fr := s.ready[0]
	if due := s.due(fr); due > now+2*time.Millisecond {
		wait := due - now
		if s.extOn && !s.extPaused && s.extRate > 0 {
			// Stream time to wall time at the player's speed, asked again within a second at most.
			wait = time.Duration(min(float64(wait)/s.extRate, float64(time.Second)))
		}
		return nil, wait

	}
	s.ready[0] = nil // the backing array would keep the frame, and its slot mapped
	s.ready = s.ready[1:]
	s.shown++
	s.cond.Broadcast()
	return fr, 0
}

// done takes a frame back once the screen has finished with it.
func (s *session) done(fr *Frame) {
	if fr == nil {
		return
	}
	s.mu.Lock()
	s.recycleLocked(fr)
	s.cond.Broadcast()
	s.mu.Unlock()
}

// clock is how far into the video the room is.
func (s *session) clock() time.Duration {
	s.mu.Lock()
	if s.extOn {
		at := s.extNowLocked(time.Now())
		if !s.extPaused {
			s.lastMove = time.Now()
		}
		s.mu.Unlock()
		return at
	}
	sound, soundIn := s.sound, s.soundIn
	s.mu.Unlock()
	if sound && !soundIn {
		at, ok := media.Get().Heard(TrackName)
		s.mu.Lock()
		defer s.mu.Unlock()
		// Only forward: what is queued is counted as it is handed over, so a moment's count can come
		// out short of the last one, and a picture is never sent back for it.
		if ok && at > s.lastHeard {
			s.lastHeard, s.lastMove = at, time.Now()
		}
		return s.lastHeard
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s.wallBase
	if !s.wallFrom.IsZero() && !s.wallPaused {
		at += time.Since(s.wallFrom)
		s.lastMove = time.Now()
	}
	at = max(at, s.lastClock)
	s.lastClock = at
	return at
}

// soundOut is the sound's pipe running out: the clock goes on from where the sound was heard to, by
// the wall clock, so a picture longer than its sound plays to its end.
func (s *session) soundOut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.soundIn {
		return
	}
	s.soundIn = true
	s.wallBase, s.wallFrom = s.lastHeard, time.Now()
	// A pause held by the sound's track is the wall clock's now.
	if s.src != nil && s.src.handedOver() && media.Get().Receiving() == TrackName {
		if _, p := media.Get().Playing(); p {
			s.wallPaused = true
		}
	}
}

// paused is whether the video is paused: its sound, held by the media player (a pause from here, from
// Home Assistant's media player or the screen), or its own wall clock.
func (s *session) paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pausedLocked()
}

func (s *session) pausedLocked() bool {
	if s.extOn {
		return s.extPaused
	}
	if s.sound && !s.soundIn && s.src != nil && s.src.handedOver() {
		if media.Get().Receiving() != TrackName {
			return false
		}
		_, p := media.Get().Playing()
		return p
	}
	return s.wallPaused
}

// setPaused pauses the video or carries it on.
func (s *session) setPaused(on bool) {
	s.pauses.Lock()
	s.mu.Lock()
	soundClock := s.sound && !s.soundIn && s.src != nil && s.src.handedOver()
	if !soundClock {
		switch {
		case on && !s.wallPaused:
			if !s.wallFrom.IsZero() {
				s.wallBase += time.Since(s.wallFrom)
			}
			s.wallPaused = true
		case !on && s.wallPaused:
			s.wallPaused = false
			if !s.wallFrom.IsZero() {
				s.wallFrom = time.Now()
			}
		}
	}
	s.mu.Unlock()
	if soundClock && media.Get().Receiving() == TrackName {
		if on {
			media.Get().Pause()
		} else {
			media.Get().Resume()
		}
	}
	s.pauses.Unlock()
	s.changed()
}

// position is how far into the video it is: where it started (a seek's place, else zero) and the
// clock from there, never past its length.
func (s *session) position(started bool) time.Duration {
	s.mu.Lock()
	from, dur := s.req.Start, s.info.Duration
	s.mu.Unlock()
	at := from
	if started {
		at += s.clock()
	}
	if dur > 0 {
		at = min(at, dur)
	}
	return at
}

// numbers are the session's counts, for State: frames shown and dropped, and whether the picture has
// begun arriving.
func (s *session) numbers() (shown, dropped int, started bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shown, s.dropped, s.playing
}

// soundSource is the video's sound as the media player reads a received track. It starts the track
// once the first of the sound has come (begin), holds the track open after the sound's pipe ends so
// the picture can carry on and what was queued plays out, and tells the session when the track was
// taken from it (Close from the media player: something else is playing).
type soundSource struct {
	f    io.ReadCloser
	s    *session
	quit chan struct{}

	mu      sync.Mutex
	first   []byte
	started bool // the sound has begun arriving: its track is started, or about to be
	handed  bool // the track is the media player's: the sound is the clock, and a pause is the track's
	closed  bool
	ending  bool
	once    sync.Once
	endOnce sync.Once
}

// soundTurns is held while a video's sound track is started or a session's sound is ended, so the two
// never cross: a track started by a session already over would take the speaker from the next.
var soundTurns sync.Mutex

// begin waits for the first of the sound, and plays it as a received track.
func (a *soundSource) begin() {
	buf := make([]byte, 16384)
	n, err := a.f.Read(buf)
	if err != nil || n == 0 {
		a.s.soundOut()
		return
	}
	// Starting the track and ending a session take turns (soundTurns), so a session stopped meanwhile
	// either never starts its track or knows it has one to stop. Not under a.mu: the clock and the
	// state read it, and they are not to wait on the media player starting a track.
	soundTurns.Lock()
	a.mu.Lock()
	if a.ending {
		a.mu.Unlock()
		soundTurns.Unlock()
		return
	}
	a.first, a.started = buf[:n], true
	a.mu.Unlock()
	media.Get().PlayReceived(TrackName, a, soundRate, soundChannels)
	media.Get().SetReceivedTrack(TrackName, a.s.req.Title, "", "")
	// Paused before the sound came (covered while loading, or a pause from Home Assistant): the pause is
	// the track's from now, since the sound is the clock. Handed over and taken off the wall clock under
	// one hold of the session's lock (then a.mu, as pausedLocked takes them), and with pauses held until
	// the track has it: a resume in between would go to the wall clock, or to the track before the
	// pause, and be lost.
	a.s.pauses.Lock()
	a.s.mu.Lock()
	a.mu.Lock()
	a.handed = true
	a.mu.Unlock()
	held := a.s.wallPaused
	a.s.wallPaused = false
	a.s.mu.Unlock()
	if held {
		media.Get().Pause()
	}
	a.s.pauses.Unlock()
	soundTurns.Unlock()
}

// handedOver is whether the media player has the sound's track. Until then a pause is the wall
// clock's, which begin hands to the track: a pause between the sound arriving and the track
// starting was neither, and was lost.
func (a *soundSource) handedOver() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.handed
}

func (a *soundSource) Read(p []byte) (int, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return 0, os.ErrClosed
	}
	if len(a.first) > 0 {
		n := copy(p, a.first)
		a.first = a.first[n:]
		a.mu.Unlock()
		return n, nil
	}
	a.mu.Unlock()
	n, err := a.f.Read(p)
	if err == nil || n > 0 {
		return n, nil
	}
	// The sound has run out (or the decoder has gone). The track is held, so the picture keeps its
	// clock and the speaker plays out what it has, until the video is over.
	a.s.soundOut()
	select {
	case <-a.quit:
	case <-a.s.ctx.Done():
	}
	return 0, io.EOF
}

// SetReadDeadline is nothing: the decoder gives up on a silent connection itself (-rw_timeout), and a
// pause in a stream is not the video ending.
func (a *soundSource) SetReadDeadline(time.Time) error { return nil }

// Close is the media player letting the track go. When the session did not ask for it, something else
// took the speaker, and the video ends with its sound.
func (a *soundSource) Close() error {
	a.once.Do(func() {
		a.mu.Lock()
		a.closed = true
		ours := a.ending
		a.mu.Unlock()
		if !ours {
			slog.Info("video: the speaker was taken; the video ends", "id", a.s.id)
			a.s.mu.Lock()
			a.s.soundGone = true
			a.s.mu.Unlock()
			a.s.cancel()
		}
		_ = a.f.Close()
	})
	return nil
}

// end is the session over: the track is let go, and its sound with it once it has played out. It
// says whether the track had started.
func (a *soundSource) end() bool {
	a.mu.Lock()
	a.ending = true
	started := a.started
	a.mu.Unlock()
	a.endOnce.Do(func() {
		close(a.quit)
		if !started {
			_ = a.f.Close()
		}
	})
	return started
}

func itoa(n int) string { return strconv.Itoa(n) }

// level is what a session's lines are said at: Info, but Debug for an add-on's video, which it may
// start as often as its limit lets it, while the log is on the flash.
func (s *session) level() slog.Level {
	if s.req.Origin == FromAddon {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}
