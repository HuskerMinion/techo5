//go:build !dot && !panel

package video

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/vdec"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// StreamAvailable reports whether this device has the demuxer and hardware decoder required for
// add-on video.stream offload. It does not check gpuUp because the GPU is yielded while an add-on
// holds the panel lease and only comes back on "show".
func StreamAvailable() bool {
	return Installed() && hwProbe()
}

// PlayStream starts a pipe-fed hardware-only video session (videostream1). There is no URL and no
// network fence/guard: ffmpeg reads fragmented MP4 from pipe:0 with -protocol_whitelist pipe and
// feeds MKVReader -> techo5-vdec -> techo5-gpu. On failure it never falls back to CPU ffmpeg.
func (f *Feature) PlayStream(req StreamRequest) (uint64, error) {
	if !Installed() {
		return 0, ErrNotInstalled
	}
	if !hwProbe() {
		return 0, errors.New("video: no hardware video decoder on this device")
	}
	if !gpuUp() {
		return 0, errors.New("video: the GPU is not drawing the panel")
	}
	if req.Input == nil {
		return 0, errors.New("video: stream input is nil")
	}
	if req.Codec != "h264" {
		return 0, fmt.Errorf("video: unsupported stream codec %q", req.Codec)
	}
	if req.Container != "fmp4" {
		return 0, fmt.Errorf("video: unsupported stream container %q", req.Container)
	}
	fps := req.FPS
	if fps <= 0 {
		fps = 30
	}
	if !hwTakes(req.Codec, "", "", req.Width, req.Height, false, fps) {
		return 0, fmt.Errorf("video: stream %dx%d@%.2f is outside hardware decoder limits", req.Width, req.Height, fps)
	}

	f.mu.Lock()
	if f.panelW == 0 {
		f.mu.Unlock()
		return 0, errors.New("the screen is not up")
	}
	if req.Allow != nil && !req.Allow() {
		f.mu.Unlock()
		return 0, errors.New("video: stream panel lease is no longer active")
	}
	f.seq++
	id := f.seq
	old := f.cur
	s := newSession(id, Request{Title: req.Title, Origin: FromAddon, From: "stream"}, nil, f.scr, f.panelW, f.panelH)
	s.stream = true
	s.streamInput = req.Input
	s.streamOnEnd = req.OnEnd
	s.streamControl = req.Control
	s.info = Info{
		VideoCodec: req.Codec,
		Width:      req.Width,
		Height:     req.Height,
		FPS:        fps,
		AudioIndex: -1,
	}
	s.rate = FrameRate(fps)
	s.probed = true
	s.sound = false
	s.decoding = true
	s.fallback = nil
	s.ended = f.sessionEnded
	s.changed = func() { f.Changed.Emit(struct{}{}) }
	f.cur, f.ask, f.heldByUs, f.covered, f.wait = s, nil, false, false, nil
	f.liftIdleLimit()
	f.mu.Unlock()

	if old != nil {
		old.stop(true)
	}
	slog.Debug("video: starting hardware stream", "id", id, "codec", req.Codec, "size", itoa(req.Width)+"x"+itoa(req.Height), "fps", fps)
	f.Changed.Emit(struct{}{})
	f.runs.Add(1)
	safe.Go("video stream", func() {
		defer f.runs.Done()
		s.run(false)
	})
	return id, nil
}

// playStream runs a pipe-fed hardware-only video session through ffmpeg (pipe:0) -> MKVReader ->
// techo5-vdec -> techo5-gpu. Any failure returns an error so the add-on restores its UI and falls
// back to software decoding in its own process rather than competing with CPU ffmpeg in echod.
func (s *session) playStream() (error, bool) {
	defer func() {
		if s.streamInput != nil {
			_ = s.streamInput.Close()
		}
	}()
	if !gpuUp() || !hwProbe() {
		return errors.New("hardware video pipeline is not ready"), false
	}
	caps, err := hwCaps()
	if err != nil {
		return fmt.Errorf("hardware decoder unavailable: %w", err), false
	}
	if !hwEligible(s.info, true, false, caps) {
		return errors.New("stream is not eligible for hardware decode"), false
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return err, false
	}
	growPipe(pr)
	growPipe(pw)

	dec, err := startPipe(s.ctx, StreamDemuxArgs(s.info.VideoCodec), pr)
	_ = pr.Close()
	if err != nil {
		_ = pw.Close()
		return err, false
	}
	s.mu.Lock()
	s.dec = dec
	s.mu.Unlock()

	// Bridge the add-on's socket reader into ffmpeg's stdin pipe. Closing streamInput when ctx is
	// canceled unblocks a blocked socket Read without closing the underlying video.sock on hide.
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		defer pw.Close()
		_, _ = io.Copy(pw, s.streamInput)
	}()
	ctxStop := context.AfterFunc(s.ctx, func() {
		_ = s.streamInput.Close()
		_ = pw.Close()
	})
	defer func() {
		ctxStop()
		_ = s.streamInput.Close()
		_ = pw.Close()
		<-pumpDone
	}()

	d := Decoding{Info: s.info, Screen: s.screen, Aspect: s.aspect0()}
	r := &hwRun{s: s, d: d, codec: hwCodec(s.info.VideoCodec), dec: dec, reopenedAt: -1, caps: caps, seen: newPTSSeen()}

	timer := time.AfterFunc(hwStartWithin, func() {
		if !r.first.Load() {
			slog.Info("video: no picture from hardware stream in time", "id", s.id)
			go dec.stop()
		}
	})
	defer timer.Stop()

	r.mkv = NewMKVReader(dec.video)
	if err := r.mkv.Header(); err != nil {
		if errors.Is(err, io.EOF) && s.ctx.Err() == nil {
			<-dec.done // it ended with nothing out: what it said is why
			err = dec.why()
		}
		return err, false
	}
	if (r.codec == vdec.H264) != (r.mkv.Codec() == codecAVC) {
		return fmt.Errorf("the demuxer's codec is %s", r.mkv.Codec()), false
	}
	st, err := hwOpen(r.codec, r.mkv.ParamSets())
	if err != nil {
		return err, false
	}
	r.setST(st)
	finished := make(chan struct{})
	defer close(finished)
	go r.watchStuck(finished)
	defer func() { r.getST().Close() }()

	if err := r.configure(); err != nil {
		return err, false
	}
	r.stats = time.NewTicker(statsEvery)
	defer r.stats.Stop()

	readErr := r.loop()
	if s.ctx.Err() != nil {
		return nil, false
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return readErr, false
	}
	if r.published == 0 {
		return errors.New("no picture came out"), false
	}
	// Drain queued frames before reporting end of stream: while they go out. A paused player keeps
	// them (a clip paused at its end stays up, as a paused stream does before its end); frames that
	// stop going out for drainStuck while the clock runs (one that never reaches them) end it, so the
	// decoder is not held for a stream that has ended.
	last, moved := -1, time.Now()
	for {
		s.mu.Lock()
		left, paused := len(s.ready), s.pausedLocked()
		s.mu.Unlock()
		if left == 0 {
			break
		}
		if left != last || paused {
			last, moved = left, time.Now()
		} else if time.Since(moved) > drainStuck {
			break
		}
		select {
		case <-s.ctx.Done():
			return nil, false
		case <-time.After(50 * time.Millisecond):
		}
	}
	<-dec.done
	if s.ctx.Err() != nil {
		return nil, false
	}
	if dec.err != nil {
		return dec.why(), false
	}
	return nil, true
}

// drainStuck is how long the frames left at a stream's end may stand still before it ends anyway:
// longer than the slowest stream's gap between frames (1 frame a second at a clock rate of 0.1 is
// 10 seconds). A variable for the tests.
var drainStuck = 15 * time.Second

// PlayStream starts a pipe-fed hardware video stream on the shared video Feature.
func PlayStream(req StreamRequest) (uint64, error) { return Get().PlayStream(req) }

// StreamClock reports the add-on's player clock for stream id (video.stream "clock"): at is the stream
// time it presents now, dur how long the video runs (0 when it does not say), paused whether it
// stands still, rate its speed. False when id is not the playing stream.
func StreamClock(id uint64, at, dur time.Duration, paused bool, rate float64) bool {
	return Get().StreamClock(id, at, dur, paused, rate)
}

// StreamClock: see the package function.
func (f *Feature) StreamClock(id uint64, at, dur time.Duration, paused bool, rate float64) bool {
	f.mu.Lock()
	s := f.cur
	f.mu.Unlock()
	if s == nil || s.id != id || !s.stream {
		return false
	}
	s.mu.Lock()
	changed := dur > 0 && dur != s.info.Duration
	if dur > 0 {
		s.info.Duration = dur
	}
	s.mu.Unlock()
	s.setExtClock(at, paused, rate)
	if changed {
		f.Changed.Emit(struct{}{})
	}
	return true
}

// streamCommand sends cmd to stream session s's add-on, when it takes the device's controls.
func (s *session) streamCommand(cmd StreamCommand) bool {
	if s == nil || !s.stream || s.streamControl == nil {
		return false
	}
	ok := s.streamControl(cmd)
	if !ok {
		slog.Info("video: the add-on did not take a command", "id", s.id, "action", cmd.Action)
	}
	return ok
}

// streamWait is an add-on's video stopped for a seek from the device's controls, until the stream the
// add-on restarts it with comes (State.Waiting).
type streamWait struct {
	id          uint64
	title, from string
	origin      Origin
	pos, dur    time.Duration
	control     func(StreamCommand) bool
	paused      bool // the controls paused it meanwhile; under Feature.mu
}

// command sends cmd to the waiting video's add-on.
func (w *streamWait) command(cmd StreamCommand) bool {
	if w == nil || w.control == nil {
		return false
	}
	ok := w.control(cmd)
	if !ok {
		slog.Info("video: the add-on did not take a command", "id", w.id, "action", cmd.Action, "waiting", true)
	}
	return ok
}

// StopForSeek stops add-on stream id, which the add-on stopped to restart it from to after a seek
// from the device's controls, and keeps its place until the next stream comes (State.Waiting): its
// controls stay, going to the add-on through control. StopID ends the wait; a new stream replaces it.
func (f *Feature) StopForSeek(id uint64, to time.Duration, control func(StreamCommand) bool) {
	// Its place is read before f.mu: s.mu is never taken under it.
	f.mu.Lock()
	s := f.cur
	f.mu.Unlock()
	var w *streamWait
	if s != nil && s.id == id && s.stream {
		w = s.waitFor(to, control)
	}
	f.mu.Lock()
	if w == nil || f.cur != s {
		s = f.cur // ended or replaced meanwhile
	}
	if s == nil || s.id != id || !s.stream || w == nil {
		// Ended by itself just before (its input was closed first): its place is kept all the same,
		// when nothing else has come up since.
		if l := f.lastStream; s == nil && f.ask == nil && l != nil && l.id == id {
			w := *l
			w.pos, w.control = to, control
			f.wait = &w
			f.mu.Unlock()
			slog.Info("video: ended before its seek's stop; waiting for the next stream", "id", id, "to", to)
			f.Changed.Emit(struct{}{})
			return
		}
		f.mu.Unlock()
		f.StopID(id)
		return
	}
	f.cur, f.heldByUs = nil, false
	f.wait = w
	f.mu.Unlock()
	slog.Info("video: stopped for a seek; waiting for the next stream", "id", s.id, "to", to)
	s.stop(true)
	f.Changed.Emit(struct{}{})
}

// waitFor is stream session s's place, kept while it waits for the stream after a seek to to.
func (s *session) waitFor(to time.Duration, control func(StreamCommand) bool) *streamWait {
	s.mu.Lock()
	dur := s.info.Duration
	s.mu.Unlock()
	return &streamWait{id: s.id, title: s.req.Title, from: s.req.From, origin: s.req.Origin, pos: to, dur: dur, control: control}
}

// StopForSeek is Feature.StopForSeek on the player.
func StopForSeek(id uint64, to time.Duration, control func(StreamCommand) bool) {
	Get().StopForSeek(id, to, control)
}
