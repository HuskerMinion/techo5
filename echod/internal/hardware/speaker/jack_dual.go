package speaker

import (
	"errors"
	"log/slog"
	"sync/atomic"
	"syscall"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// jackDelayLine delays interleaved S16_LE stereo frames by a configurable number of frames so an
// untuned secondary jack stream stays time- and phase-aligned with the speaker's DSP and upsampler
// latency. Owned solely by the write loop.
type jackDelayLine struct {
	buf    []byte
	pos    int
	frames int
}

// setDelay updates the delay length in stereo frames, resizing cleanly only when it changes.
func (d *jackDelayLine) setDelay(frames int) {
	frames = max(0, frames)
	if frames == d.frames {
		return
	}
	d.frames = frames
	d.pos = 0
	if frames == 0 {
		d.buf = nil
		return
	}
	need := frames * Channels * Bits / 8
	if cap(d.buf) < need {
		d.buf = make([]byte, need)
	} else {
		d.buf = d.buf[:need]
		clear(d.buf)
	}
}

// reset clears buffered delay history without releasing capacity, so re-entering OutputBoth never
// replays stale samples left over from before a mode switch.
func (d *jackDelayLine) reset() {
	d.pos = 0
	clear(d.buf)
}

// apply delays interleaved S16_LE stereo bytes from in into out (same length).
func (d *jackDelayLine) apply(in, out []byte) {
	if d.frames == 0 || len(d.buf) == 0 {
		copy(out, in)
		return
	}
	n := len(d.buf)
	pos := d.pos
	for i := 0; i < len(in); i++ {
		out[i] = d.buf[pos]
		d.buf[pos] = in[i]
		pos++
		if pos == n {
			pos = 0
		}
	}
	d.pos = pos
}

const (
	dualJackQueueDepth   = 4
	dualJackPoolSize     = dualJackQueueDepth + 2
	dualJackSyncLogAt    = 30 // periods after opening before logging DL2-vs-DL3 hardware ring offset
	dualJackMaxUnderruns = 8  // consecutive underruns on the same period before shutting DL3 down
)

// dualJack feeds an untuned secondary PCM stream (jackStream) from a bounded non-blocking queue so
// a slow or failing jack device can never stall or underrun the internal speaker's write loop.
type dualJack struct {
	spec      *jackStream
	pb        playback
	ch        chan []byte
	free      chan []byte
	done      chan struct{}
	failed    atomic.Bool
	closing   atomic.Bool
	lastDelay atomic.Int64 // -1 when unknown
	pushed    int
	dropped   atomic.Uint64
	synced    bool
}

var openJackPlayback = openAuxPlayback

func startDualJack(m *alsa.Mixer, spec *jackStream) (*dualJack, error) {
	pb, err := openJackPlayback(m, spec)
	if err != nil {
		return nil, err
	}
	periodBytes := period * spec.rate / Rate * Channels * spec.bits / 8
	free := make(chan []byte, dualJackPoolSize)
	for range dualJackPoolSize {
		free <- make([]byte, periodBytes)
	}
	j := &dualJack{
		spec: spec,
		pb:   pb,
		ch:   make(chan []byte, dualJackQueueDepth),
		free: free,
		done: make(chan struct{}),
	}
	j.lastDelay.Store(-1)
	startsFull := false
	if sf, ok := pb.(interface{ StartsFull() bool }); ok {
		startsFull = sf.StartsFull()
	}
	safe.Go("dual jack writer", j.loop)
	slog.Info("dual jack stream up", "device", spec.device, "rate", spec.rate, "bits", spec.bits, "start_full", startsFull)
	return j, nil
}

func (j *dualJack) loop() {
	defer close(j.done)
	for b := range j.ch {
		if j.closing.Load() {
			j.release(b)
			j.drain()
			return
		}
		rem := b
		xruns := 0
		for len(rem) > 0 {
			if j.closing.Load() {
				j.release(b)
				j.drain()
				return
			}
			n, err := j.pb.Write(rem)
			if err == nil {
				xruns = 0
				if n <= 0 {
					j.fail(errors.New("short write"))
					j.release(b)
					j.drain()
					return
				}
				rem = rem[n:]
				continue
			}
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			if err == alsa.ErrUnderrun {
				if xruns++; xruns < dualJackMaxUnderruns {
					continue
				}
			}
			j.fail(err)
			j.release(b)
			j.drain()
			return
		}
		if d, err := j.pb.Delay(); err == nil && d >= 0 {
			j.lastDelay.Store(int64(d))
		} else {
			j.lastDelay.Store(-1)
		}
		j.release(b)
	}
}

func (j *dualJack) fail(err error) {
	if j.failed.CompareAndSwap(false, true) {
		slog.Warn("speaker: dual jack write failed; closing jack stream and keeping speaker active",
			"device", j.spec.device, "err", err)
	}
}

func (j *dualJack) release(b []byte) {
	select {
	case j.free <- b:
	default:
	}
}

func (j *dualJack) drain() {
	for b := range j.ch {
		j.release(b)
	}
}

// push queues one interleaved stereo period at Rate without blocking the caller.
func (j *dualJack) push(b []byte) {
	if j == nil || j.failed.Load() || j.closing.Load() {
		return
	}
	var dst []byte
	select {
	case dst = <-j.free:
	default:
		j.drop()
		return
	}
	if len(dst) != len(b) {
		j.release(dst)
		j.fail(errors.New("dual jack period size mismatch"))
		return
	}
	copy(dst, b)
	select {
	case j.ch <- dst:
		j.pushed++
	default:
		j.release(dst)
		j.drop()
	}
}

// drop counts a period the jack had no room for, and says so now and then.
func (j *dualJack) drop() {
	if n := j.dropped.Add(1); n == 1 || n%100 == 0 {
		slog.Warn("speaker: dual jack queue full, dropped period", "device", j.spec.device, "times", n)
	}
}

// logSync logs the hardware ring-delay offset between DL2 and DL3 once both rings have settled.
func (j *dualJack) logSync(dl2Delay48, dspDelayFrames int) {
	if j == nil || j.synced || j.failed.Load() || j.pushed < dualJackSyncLogAt {
		return
	}
	dl3Delay := j.lastDelay.Load()
	if dl3Delay < 0 {
		return
	}
	j.synced = true
	dl3Delay48 := int(dl3Delay) * Rate / j.spec.rate
	slog.Info("dual jack alignment",
		"device", j.spec.device,
		"dsp_delay_frames", dspDelayFrames,
		"dl2_delay_frames48", dl2Delay48,
		"dl3_delay_frames48", dl3Delay48,
		"hw_delta_ms", float64(dl2Delay48-dl3Delay48)*1000/Rate)
}

func (j *dualJack) close(m *alsa.Mixer) {
	if j == nil {
		return
	}
	j.closing.Store(true)
	close(j.ch)
	<-j.done
	_ = j.pb.Close()
	if m != nil && len(j.spec.close) > 0 {
		applyTo(m, j.spec.close)
	}
	slog.Info("dual jack stream closed", "device", j.spec.device)
}
