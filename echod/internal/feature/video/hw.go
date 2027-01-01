//go:build !dot && !panel

package video

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/vdec"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// The hardware decoder's side of a session (the cores' is session.readFrames). ffmpeg only demuxes: it
// copies the picture's packets into a Matroska stream (DemuxArgs), mkv.go reads them as Annex-B access
// units with their times, and techo5-vdec (hardware/vdec) decodes them into NV12 frames in shared memory
// slots, which go through the session's queue as the cores' frames do and are shown by the GPU
// (screen.PresentMM21), scaled to their place there.
//
// Nothing here shows as an error. A stream the decoder does not take, a helper that is not there, one that
// fails before the first frame: the picture is decoded on the cores in the same run. One that fails after
// the picture has begun: the session is replaced by one on the cores from where it is (Feature.fallbackSW).

func init() { hwProbe = vdec.Available }

// gpuUp is whether the GPU is drawing the panel now, which a decoder's frames need to be shown at all;
// the display says (UseGPU).
var gpuUp = func() bool { return false }

// UseGPU is the display saying how to ask whether the GPU draws the panel (screen.UsingGPU).
func (f *Feature) UseGPU(up func() bool) {
	if up != nil {
		gpuUp = up
	}
}

// errFallbackSW says, from play to run, that the hardware decoder failed after the picture began.
var errFallbackSW = errors.New("video: the hardware decoder failed")

// firstFrameWithin is how long the decoder has, from the first access unit it is given, to give back a
// first frame.
var firstFrameWithin = 3 * time.Second

// What the session uses of the helper: vdec's Stream, and in the tests a fake.
type hwStream interface {
	Picture() vdec.Picture
	Attach(halve bool, k, bytes int) ([]*vdec.Slot, int, int, error)
	Decode(au []byte, pts time.Duration, slot int) (vdec.Result, error)
	Drain(slot int, eos bool) (vdec.Result, error)
	Close()
}

var (
	hwOpen = func(codec int, config []byte) (hwStream, error) {
		st, err := vdec.Open(codec, config)
		if err != nil {
			return nil, err
		}
		return st, nil
	}
	hwCaps = vdec.GetCaps
)

// hwError is the hardware decoder failing, as against the stream or the pipe.
type hwError struct{ err error }

func (e *hwError) Error() string { return "hardware decoder: " + e.err.Error() }
func (e *hwError) Unwrap() error { return e.err }

// hwEligible is the per-stream gate: whether the hardware decoder is to take this stream. The decoder
// is there (caps), the screen is drawn by the GPU, the stream is 8-bit 4:2:0 progressive H.264 up to High
// or H.265 Main, not turned (the GPU turns for the panel only), and in the decoder's size range.
func hwEligible(info Info, gpuUp, noHW bool, caps vdec.Caps) bool {
	if noHW || !gpuUp || info.Rotation != 0 {
		return false
	}
	codec := hwCodec(info.VideoCodec)
	if codec == 0 || !caps.Has(codec) {
		return false
	}
	if caps.MaxW > 0 && (info.Width > caps.MaxW || info.Height > caps.MaxH) {
		return false
	}
	return hwTakes(info.VideoCodec, info.Profile, info.PixFmt, info.Width, info.Height, info.Interlaced, info.FPS)
}

func hwCodec(name string) int {
	switch name {
	case "h264":
		return vdec.H264
	case "hevc":
		return vdec.HEVC
	}
	return 0
}

// hwStartWithin is how long the first picture has, from the start of the run, before the hardware path is
// given up for the cores. A variable for the tests.
var hwStartWithin = 20 * time.Second

// stuckGrace is how long a stopped session's decoder may keep a call of the helper busy before the helper
// is killed, as a time.Duration. Atomic for the tests: a watch can outlive the test that set it.
var stuckGrace atomic.Int64

func init() { stuckGrace.Store(int64(2 * time.Second)) }

// hwRun is one stream on the hardware decoder.
type hwRun struct {
	s          *session
	d          Decoding
	codec      int
	mkv        *MKVReader
	st         hwStream
	published  int
	first      atomic.Bool // the first frame has been published
	stMu       sync.Mutex
	fed        int
	firstFed   time.Time
	reopenedAt int // published when the stream was last reopened, -1 before any
	caps       vdec.Caps
	stats      *time.Ticker
	audioTaken bool
	audio      io.ReadCloser // the sound, read from the start into a bounded queue
	dec        *decoder
	shown      int
	dropped    int
	// seen drops access units at a time already fed (an add-on stream's overlapping re-append, see
	// ptsSeen); nil for other videos.
	seen    *ptsSeen
	repeats int
}

// decodeHW runs the stream on the hardware decoder. ok is false when it is not to be (or failed before
// the first frame), and nothing has been started that the cores' run would meet; the picture is then the
// cores'. Else it returns the demuxer and how the picture ended (io.EOF for its end, errFallbackSW when
// the hardware failed partway).
func (s *session) decodeHW(d Decoding) (dec *decoder, readErr error, ok bool) {
	if s.noHW || !gpuUp() || hwCodec(d.Info.VideoCodec) == 0 || !hwProbe() {
		return nil, nil, false
	}
	// What needs no helper first: a stream it would refuse anyway does not start one.
	if d.Info.Rotation != 0 || !hwTakes(d.Info.VideoCodec, d.Info.Profile, d.Info.PixFmt, d.Info.Width, d.Info.Height, d.Info.Interlaced, d.Info.FPS) {
		return nil, nil, false
	}
	caps, err := hwCaps()
	if err != nil {
		slog.Info("video: no hardware decoder; decoding on the cores", "id", s.id, "err", err)
		return nil, nil, false
	}
	if !hwEligible(d.Info, true, s.noHW, caps) {
		return nil, nil, false
	}
	dec, err = start(s.ctx, DemuxArgs(d), true, s.sound)
	if err != nil {
		return nil, nil, false
	}
	s.mu.Lock()
	s.dec = dec
	s.mu.Unlock()
	r := &hwRun{s: s, d: d, codec: hwCodec(d.Info.VideoCodec), dec: dec, reopenedAt: -1, caps: caps}
	// Before the first frame any failure is the cores': stop the demuxer, forget what was set up, and let
	// play start the cores' decoder.
	fail := func(why error) (*decoder, error, bool) {
		if s.ctx.Err() != nil {
			return dec, nil, true
		}
		dec.stop()
		s.mu.Lock()
		s.dec = nil
		s.mu.Unlock()
		s.resetSW()
		slog.Info("video: not on the hardware decoder; decoding on the cores", "id", s.id, "why", why)
		return nil, nil, false
	}
	if dec.audio != nil {
		r.audio = newHold(dec.audio, 256)
		// Whatever way the run ends, a queue no sound source took is let go (its reader would block for
		// ever on a full queue); one a source took is the source's, closed with it.
		defer func() {
			if !r.audioTaken {
				r.audio.Close()
			}
		}()
	}
	// Nothing is waited on for ever before the first picture: the demuxer is ended (its pipes close and
	// the reads below fail) when it has not shown one in hwStartWithin.
	timer := time.AfterFunc(hwStartWithin, func() {
		if !r.first.Load() {
			slog.Info("video: no picture from the hardware path in time", "id", s.id)
			go dec.stop()
		}
	})
	defer timer.Stop()
	r.mkv = NewMKVReader(dec.video)
	if err := r.mkv.Header(); err != nil {
		return fail(err)
	}
	if (r.codec == vdec.H264) != (r.mkv.Codec() == codecAVC) {
		return fail(fmt.Errorf("the demuxer's codec is %s", r.mkv.Codec()))
	}
	st, err := hwOpen(r.codec, r.mkv.ParamSets())
	if err != nil {
		return fail(err)
	}
	r.setST(st)
	// The watch outlives the close (defers run last first): a decoder that hangs in its close is killed too,
	// rather than holding the one stream (and the next video) for the close's own timeout.
	finished := make(chan struct{})
	defer close(finished)
	go r.watchStuck(finished)
	defer func() { r.getST().Close() }()
	if err := r.configure(); err != nil {
		return fail(err)
	}
	r.stats = time.NewTicker(statsEvery)
	defer r.stats.Stop()
	err = r.loop()
	switch {
	case s.ctx.Err() != nil:
		return dec, nil, true
	case err == nil || errors.Is(err, io.EOF):
		if r.published == 0 {
			return fail(errors.New("no picture came out"))
		}
		return dec, io.EOF, true
	}
	var he *hwError
	var fe formatError
	hardware := errors.As(err, &he) || errors.As(err, &fe)
	switch {
	case r.published == 0:
		return fail(err)
	case hardware:
		slog.Warn("video: the hardware decoder failed; decoding on the cores", "id", s.id, "err", err)
		return dec, errFallbackSW, true
	}
	return dec, err, true // the pipe: as the cores' run has it
}

// resetSW puts the session's frame bookkeeping back to the cores' for a run that starts over.
func (s *session) resetSW() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hw, s.newFrame = false, nil
	s.most = max(queueBytes/max(FrameBytes(s.panelW, s.panelH), 1), 3)
	s.made, s.free, s.ready = 0, nil, nil
	s.gen++
}

// configure sizes the stream's output: where the picture goes on the canvas (PlaceIn), whether the
// decoder halves it while it detiles (gpu.ShouldHalve), the slots, and the frames that carry them.
func (r *hwRun) configure() error {
	s, d := r.s, r.d
	pic := r.st.Picture()
	// The first picture was checked against the decoder's largest before it was opened (hwEligible); one
	// that a reopen brings (an adaptive stream stepping up) is checked here.
	if r.caps.MaxW > 0 && (pic.W > r.caps.MaxW || pic.H > r.caps.MaxH) {
		return fmt.Errorf("a %dx%d picture is past the decoder's %dx%d", pic.W, pic.H, r.caps.MaxW, r.caps.MaxH)
	}
	fit, cut := PlaceIn(d.Info, d.Screen, d.Aspect)
	dst := image.Rect(fit.X, fit.Y, fit.X+fit.W, fit.Y+fit.H)
	cw, ch := even(int(float64(pic.W)*cut.W)), even(int(float64(pic.H)*cut.H))
	half := gpu.ShouldHalve(image.Rect(0, 0, cw, ch), dst)
	ow, oh := pic.W&^1, pic.H&^1
	if half {
		ow, oh = gpu.HalfSize(pic.W, pic.H)
	}
	if ow < 2 || oh < 2 {
		return fmt.Errorf("a %dx%d picture", pic.W, pic.H)
	}
	bytes := ow * oh * 3 / 2
	maxSlots := 12
	if s.stream {
		// Cap video.stream to 6 NV12 slots (~3.6 MiB at 480p, ~8 MiB at 720p) so memory stays
		// comfortable alongside Chromium on 1 GB boards.
		maxSlots = 6
	}
	k := min(maxSlots, max(4, queueBytes/bytes))
	slots, outW, outH, err := r.st.Attach(half, k, bytes)
	if err != nil {
		return err
	}
	cropW, cropH := max(even(int(float64(outW)*cut.W)), 2), max(even(int(float64(outH)*cut.H)), 2)
	cropW, cropH = min(cropW, outW&^1), min(cropH, outH&^1)
	x, y := even((outW-cropW)/2), even((outH-cropH)/2)
	mm := gpu.MM21{BufW: outW &^ 1, BufH: outH &^ 1, Crop: image.Rect(x, y, x+cropW, y+cropH), Dst: dst,
		BT709: d.Info.BT709, FullRange: d.Info.FullRange, Linear: true}
	size := mm.BufW * mm.BufH * 3 / 2
	s.mu.Lock()
	gen := s.gen
	frames := make([]*Frame, len(slots))
	for i, sl := range slots {
		m := mm
		frames[i] = &Frame{Pix: sl.Mem[:size], NV12: &m, slot: sl, gen: gen}
	}
	next := 0
	s.hw, s.most, s.made, s.free = true, len(frames), 0, nil
	// Keep the first-frame PTS anchor across mid-stream SPS/resolution reopens (s.playing is
	// already true); resetting hwBase to 0 would stall a mid-video stream for minutes.
	if !s.playing {
		s.hwBase = 0
		if d.Start > 0 {
			s.hwBase = d.Start // DemuxArgs keeps the file's own times past a seek
		}
	}
	s.newFrame = func() *Frame {
		fr := frames[next]
		next++
		return fr
	}
	s.mu.Unlock()
	slog.Log(context.TODO(), s.level(), "video: on the hardware decoder", "id", s.id, "picture", itoa(pic.W)+"x"+itoa(pic.H),
		"output", itoa(outW)+"x"+itoa(outH), "halved", half, "slots", len(slots))
	return nil
}

// loop feeds access units to the decoder and publishes the frames that come out, until the stream
// ends (nil or io.EOF), is stopped, or fails.
func (r *hwRun) loop() error {
	for {
		pkt, err := r.mkv.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return r.flush()
			}
			return err
		}
		if r.seen != nil && r.seen.repeat(pkt.PTS) {
			r.repeats++
			if r.repeats == 1 || r.repeats%100 == 0 {
				slog.Info("video: access units at a time already decoded, dropped", "id", r.s.id, "count", r.repeats)
			}
			continue
		}
		fr := r.buffer()
		if fr == nil {
			return nil
		}
		res, err := r.st.Decode(pkt.Data, pkt.PTS, fr.slot.Index)
		if err != nil && vdec.Stale(err) && r.published > r.reopenedAt {
			// The picture changed (a new SPS): a new stream from the parameter sets in this access unit.
			// Again at each change (an adaptive stream steps up and down), but only once a frame of the last
			// new stream came out, so a stream that makes nothing before it changes again goes to the cores.
			r.putBack(fr)
			if err = r.reopen(pkt.Data); err != nil {
				return err
			}
			if fr = r.buffer(); fr == nil {
				return nil
			}
			res, err = r.st.Decode(pkt.Data, pkt.PTS, fr.slot.Index)
		}
		if err != nil {
			r.putBack(fr)
			return &hwError{err}
		}
		if r.fed == 0 {
			r.firstFed = time.Now()
		}
		r.fed++
		if res.Has {
			r.publish(fr, res.PTS)
		} else {
			r.putBack(fr)
		}
		// Frames of one access unit can queue in the helper: drained until it says none is left.
		for more := res.More > 0; more; {
			if fr = r.buffer(); fr == nil {
				return nil
			}
			if res, err = r.st.Drain(fr.slot.Index, false); err != nil {
				r.putBack(fr)
				return &hwError{err}
			}
			if !res.Has {
				r.putBack(fr)
				break
			}
			r.publish(fr, res.PTS)
		}
		if r.published == 0 && time.Since(r.firstFed) > firstFrameWithin {
			return &hwError{errors.New("no frame in time")}
		}
	}
}

// buffer is the session's next free buffer, never one of a decoder that has been closed.
func (r *hwRun) buffer() *Frame {
	for {
		fr := r.s.buffer()
		if fr == nil {
			return nil
		}
		r.s.mu.Lock()
		old := fr.gen != r.s.gen
		r.s.mu.Unlock()
		if !old {
			return fr
		}
	}
}

// flush takes the frames the decoder still holds once the stream has ended.
func (r *hwRun) flush() error {
	for {
		fr := r.buffer()
		if fr == nil {
			return nil
		}
		res, err := r.st.Drain(fr.slot.Index, true)
		if err != nil {
			r.putBack(fr)
			return &hwError{err}
		}
		if !res.Has {
			r.putBack(fr)
			return io.EOF
		}
		r.publish(fr, res.PTS)
	}
}

// reopen closes the stream and opens another from the parameter sets in au, with the output sized again.
// Frames of the old one still in the queue play out; their slots are not reused.
func (r *hwRun) reopen(au []byte) error {
	r.reopenedAt = r.published
	cfg := paramNALs(r.codec, au)
	if len(cfg) == 0 {
		return &hwError{errors.New("the picture changed with no parameter sets")}
	}
	r.st.Close()
	r.s.mu.Lock()
	r.s.gen++
	r.s.mu.Unlock()
	st, err := hwOpen(r.codec, cfg)
	if err != nil {
		r.setST(closedStream{})
		return &hwError{err}
	}
	r.setST(st)
	// The new picture may be another size: where it goes and how it is halved are worked out again.
	if err := r.configure(); err != nil {
		return &hwError{err}
	}
	return nil
}

func (r *hwRun) setST(st hwStream) { r.stMu.Lock(); r.st = st; r.stMu.Unlock() }
func (r *hwRun) getST() hwStream   { r.stMu.Lock(); defer r.stMu.Unlock(); return r.st }

// watchStuck kills the helper when the session has been stopped for stuckGrace and the run is still
// inside a call to it, so a stuck helper cannot hold the stream (and the next video) for the call's
// own timeout and then some.
func (r *hwRun) watchStuck(finished <-chan struct{}) {
	select {
	case <-finished:
		return
	case <-r.s.ctx.Done():
	}
	select {
	case <-finished:
	case <-time.After(time.Duration(stuckGrace.Load())):
		if a, ok := r.getST().(interface{ Abort(error) }); ok {
			a.Abort(errors.New("the video was stopped with the decoder stuck"))
		}
	}
}

// holdReader reads the demuxer's sound from the start into a bounded queue, so that ffmpeg is not held up
// on a full sound pipe while the picture's first frame is still being waited for.
type holdReader struct {
	f    io.Closer
	quit chan struct{}
	once sync.Once
	ch   chan []byte
	cur  []byte
	err  error
}

func newHold(f io.ReadCloser, chunks int) *holdReader {
	h := &holdReader{f: f, ch: make(chan []byte, chunks), quit: make(chan struct{})}
	go func() {
		defer close(h.ch)
		for {
			buf := make([]byte, 16<<10)
			n, err := f.Read(buf)
			if n > 0 {
				select {
				case h.ch <- buf[:n]:
				case <-h.quit:
					return
				}
			}
			if err != nil {
				h.err = err
				return
			}
		}
	}()
	return h
}

func (h *holdReader) Read(p []byte) (int, error) {
	if len(h.cur) == 0 {
		c, ok := <-h.ch
		if !ok {
			if h.err == nil {
				return 0, io.EOF
			}
			return 0, h.err
		}
		h.cur = c
	}
	n := copy(p, h.cur)
	h.cur = h.cur[n:]
	return n, nil
}

func (h *holdReader) Close() error {
	h.once.Do(func() { close(h.quit) })
	return h.f.Close()
}

// closedStream is what is left once a stream could not be reopened: Close does nothing.
type closedStream struct{ hwStream }

func (closedStream) Close() {}

func (r *hwRun) putBack(fr *Frame) {
	s := r.s
	s.mu.Lock()
	s.recycleLocked(fr)
	s.cond.Broadcast()
	s.mu.Unlock()
}

// publish queues a decoded frame: its time is the packet's, less where the video was started from.
func (r *hwRun) publish(fr *Frame, pts time.Duration) {
	s := r.s
	s.mu.Lock()
	first := !s.playing
	if first && s.stream && !s.extOn {
		// Anchor wall-clock playback to the first decoded frame's PTS so mid-video streams
		// whose fMP4 tfdt is non-zero begin displaying right away, until the add-on's clock comes
		// (setExtClock), which puts frames back on the stream's own times.
		s.hwBase = pts
	}
	fr.PTS, fr.HasPTS = pts-s.hwBase, true
	fr.N = s.read
	s.read++
	s.ready = append(s.ready, fr)
	s.playing = true
	var src *soundSource
	if first {
		s.lastMove = time.Now()
		if !s.sound {
			s.wallFrom = time.Now()
		}
		// The sound waits for the first picture, so a hardware decoder that fails before it leaves the
		// speaker to the cores' run, which plays the sound from its own start. The check and the source's
		// being set are one hold of the session's lock, which stop's look at it also takes after canceling:
		// either the session was stopped first and no track starts, or stop finds the source and ends it.
		if s.sound && s.ctx.Err() == nil {
			src = &soundSource{f: r.audio, s: s, quit: make(chan struct{})}
			s.src = src
			r.audioTaken = true
		}
	}
	s.mu.Unlock()
	r.published++
	if first {
		r.first.Store(true)
		if src != nil {
			safe.Go("video sound", src.begin)
		}
		s.changed()
	}
	select {
	case <-r.stats.C:
		s.mu.Lock()
		sh, dr := s.shown-r.shown, s.dropped-r.dropped
		r.shown, r.dropped = s.shown, s.dropped
		s.mu.Unlock()
		slog.Log(context.TODO(), s.level(), "video: playing", "id", s.id, "shown", sh, "dropped", dr, "at", s.clock().Round(100*time.Millisecond),
			"fps", float64(sh)/statsEvery.Seconds(), "hardware", true)
	default:
	}
}

// paramNALs is the parameter sets (SPS and PPS; VPS too for H.265) in an Annex-B access unit, Annex-B.
func paramNALs(codec int, au []byte) []byte {
	// Where each NAL starts, after its start code, and where its start code is.
	var starts, codes []int
	for i := 0; i+3 <= len(au); i++ {
		if au[i] == 0 && au[i+1] == 0 && au[i+2] == 1 {
			c := i
			if c > 0 && au[c-1] == 0 {
				c--
			}
			codes = append(codes, c)
			starts = append(starts, i+3)
			i += 2
		}
	}
	var out []byte
	for n, st := range starts {
		end := len(au)
		if n+1 < len(codes) {
			end = codes[n+1]
		}
		if st >= end {
			continue
		}
		nal := au[st:end]
		typ := int(nal[0] & 0x1f)
		keep := typ == 7 || typ == 8
		if codec == vdec.HEVC {
			typ = int(nal[0] >> 1 & 0x3f)
			keep = typ >= 32 && typ <= 34
		}
		if keep {
			out = append(append(out, startCode...), nal...)
		}
	}
	return out
}

// hwPresentFailed is the screen failing to show a hardware frame (the GPU is gone, or refused it): the
// picture goes on on the cores from here.
func (s *session) hwPresentFailed() {
	s.mu.Lock()
	if !s.hw || s.presentFailed {
		s.mu.Unlock()
		return
	}
	s.presentFailed = true
	fb := s.fallback
	isStream := s.stream
	s.mu.Unlock()
	if isStream {
		// A video.stream session never falls back to CPU ffmpeg: fail it so the add-on restores
		// its compositor and falls back cleanly.
		s.failStream(errors.New("the GPU stopped drawing"))
		return
	}
	if fb != nil {
		safe.Go("video fallback", func() { fb(s) })
	}
}

func (s *session) failStream(err error) {
	s.mu.Lock()
	if s.streamErr == nil {
		s.streamErr = err
	}
	s.mu.Unlock()
	s.cancel()
}
