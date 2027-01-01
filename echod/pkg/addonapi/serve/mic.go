package serve

import (
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Room audio ("mic1", docs/mic1-plan.md): delivers the device's 16 kHz mono wake-word audio stream
// to add-ons granted mic.listen, over a per-add-on Unix stream socket (mic.sock, mode 0600, owned
// by the add-on's user alone, peer-checked with SO_PEERCRED).
//
// Audio flows only between mic.start and mic.stop, and never while the device's microphones are
// muted (not even zeroed frames). Each listening add-on gets a fixed 16-frame ring (~10 KB); when
// full, incoming frames are dropped instead of blocking PushMicFrame, so a slow add-on can never
// back up the audio pipeline or delay wake word detection.

// Mic is the device's side of room audio (Server.SetMic). Methods are called outside the server's
// lock, with ActiveChanged serialized by micMu so the device always observes active listener sets
// in the exact order they took effect.
type Mic interface {
	// Muted reports whether the device's microphones are currently muted.
	Muted() bool
	// ActiveChanged is called whenever the sorted list of add-on IDs actively receiving room audio
	// changes (empty when no add-on is receiving audio, including while muted).
	ActiveChanged(ids []string)
}

// micWriteWithin is the write deadline for one 20 ms frame on mic.sock; an add-on that stops
// reading for this long is disconnected so its writer goroutine never wedges forever.
var micWriteWithin = 5 * time.Second

// micBeforeWrite, when set (tests), runs in serveMicConn after popping a packet and before the
// generation fence check and socket write.
var micBeforeWrite atomic.Pointer[func()]

// micMeta carries the sequence number and capture metadata for one queued micRing frame so
// serveMicConn records the frame in seqRing only when it is actually written to mic.sock, and only
// when PushMicFrameAt supplied a real sample position (hasPos == true).
type micMeta struct {
	seq       uint64
	samplePos uint64
	at        time.Time
	hasPos    bool
}

// micRing is a bounded, non-blocking ring buffer of addonapi.MicRingFrames (16) encoded room audio
// packets (~10 KB, zero per-frame heap allocations). Push never blocks: when full, the incoming
// frame is dropped and the add-on sees a gap in MicFrame.Seq.
type micRing struct {
	mu      sync.Mutex
	buf     [][addonapi.MicPacketSize]byte
	meta    []micMeta
	limit   int // the most frames it holds: all of buf until it has once been read empty, then MicRingFrames
	head    int
	count   int
	gen     uint64
	dropped uint64
	closed  bool
	ready   chan struct{}
}

func newMicRing() *micRing { return newMicRingOf(addonapi.MicRingFrames) }

// newMicRingOf is a ring that holds n frames until its reader has caught up once, and MicRingFrames after.
func newMicRingOf(n int) *micRing {
	return &micRing{buf: make([][addonapi.MicPacketSize]byte, n), meta: make([]micMeta, n), limit: n, ready: make(chan struct{}, 1)}
}

// push encodes one 20 ms frame into the ring without blocking. Returns false when the ring is full
// or closed.
func (r *micRing) push(seq uint64, flags uint16, samples []int16) bool {
	return r.pushAt(seq, flags, samples, 0, time.Time{}, false)
}

// pushAt encodes one 20 ms frame with optional sample-position metadata into the ring without blocking.
func (r *micRing) pushAt(seq uint64, flags uint16, samples []int16, samplePos uint64, at time.Time, hasPos bool) bool {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return false
	}
	if r.count >= r.limit {
		r.dropped++
		r.mu.Unlock()
		return false
	}
	tail := (r.head + r.count) % len(r.buf)
	dst := r.buf[tail][:]
	binary.BigEndian.PutUint64(dst[0:8], seq)
	binary.BigEndian.PutUint16(dst[8:10], flags)
	binary.BigEndian.PutUint16(dst[10:12], addonapi.MicFrameSamples)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(dst[addonapi.MicHeaderSize+2*i:], uint16(s))
	}
	r.meta[tail] = micMeta{seq: seq, samplePos: samplePos, at: at, hasPos: hasPos}
	r.count++
	r.mu.Unlock()
	select {
	case r.ready <- struct{}{}:
	default:
	}
	return true
}

// pop removes the oldest queued packet into dst and returns the ring's generation fence at pop
// time. The writer re-checks current(gen) right before writing to mic.sock so a packet popped just
// before drain() or close() is dropped rather than written after a mute or mic.stop.
func (r *micRing) pop(dst *[addonapi.MicPacketSize]byte) (gen uint64, ok, closed bool) {
	_, gen, ok, closed = r.popMeta(dst)
	return gen, ok, closed
}

func (r *micRing) popMeta(dst *[addonapi.MicPacketSize]byte) (meta micMeta, gen uint64, ok, closed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return micMeta{}, 0, false, true
	}
	if r.count == 0 {
		return micMeta{}, r.gen, false, false
	}
	*dst = r.buf[r.head]
	meta = r.meta[r.head]
	r.head = (r.head + 1) % len(r.buf)
	if r.count--; r.count == 0 {
		r.limit = min(r.limit, addonapi.MicRingFrames)
	}
	return meta, r.gen, true, false
}

// current reports whether the ring is still open and has not been drained since gen was popped.
func (r *micRing) current(gen uint64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.closed && r.gen == gen
}

// drain discards any queued frames and advances the generation fence without closing the ring
// (used on mute and mic.stop so neither queued nor already-popped pre-mute frames are written to
// mic.sock).
func (r *micRing) drain() {
	r.mu.Lock()
	r.head, r.count = 0, 0
	r.gen++
	r.mu.Unlock()
}

// droppedCount returns how many frames were dropped because the ring was full.
func (r *micRing) droppedCount() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dropped
}

// close empties and permanently closes the ring, advancing the generation fence and waking any
// blocked writer goroutine.
func (r *micRing) close() {
	r.mu.Lock()
	was := r.closed
	r.closed = true
	r.head, r.count = 0, 0
	r.gen++
	r.mu.Unlock()
	if !was {
		select {
		case r.ready <- struct{}{}:
		default:
		}
	}
}

// micSeqEntry maps one mic.sock frame sequence number to the monotonic history sample position of
// its first sample and the wall-clock time the frame was published.
type micSeqEntry struct {
	seq       uint64
	samplePos uint64
	at        time.Time
}

// micSeqRing remembers the last WakeSeqRingFrames frames pushed to one add-on on mic.sock so
// wake.report can validate sequence numbers and slice the exact history sample offset.
type micSeqRing struct {
	entries   [addonapi.WakeSeqRingFrames]micSeqEntry
	latestSeq uint64
	latestAt  time.Time
}

func (r *micSeqRing) record(seq, samplePos uint64, at time.Time) {
	r.entries[seq%addonapi.WakeSeqRingFrames] = micSeqEntry{seq: seq, samplePos: samplePos, at: at}
	r.latestSeq = seq
	r.latestAt = at
}

func (r *micSeqRing) lookup(seq uint64) (micSeqEntry, bool) {
	if seq == 0 {
		return micSeqEntry{}, false
	}
	e := r.entries[seq%addonapi.WakeSeqRingFrames]
	if e.seq != seq {
		return micSeqEntry{}, false
	}
	return e, true
}

func (r *micSeqRing) clear() {
	*r = micSeqRing{}
}

// micState holds one add-on's room audio socket, active stream connection, ring buffer, and flow
// state, guarded by the server's mu.
type micState struct {
	ln        net.Listener
	conn      net.Conn
	ring      *micRing
	connGen   uint64
	wanted    bool // add-on called mic.start and has not called mic.stop
	flowing   bool // wanted && !muted
	seq       uint64
	seqRing   micSeqRing
	stateSent bool
	lastState addonapi.MicState
}

type micEmit struct {
	id    string
	state addonapi.MicState
}

// SetMic gives the server the device's side of room audio; nil refuses mic ops with unavailable
// (as on a device without microphones).
func (s *Server) SetMic(m Mic) {
	s.micMu.Lock()
	defer s.micMu.Unlock()
	muted := false
	if m != nil {
		muted = m.Muted()
	}
	s.mu.Lock()
	s.mic = m
	s.micMuted = muted
	s.mu.Unlock()
}

func (s *Server) micSink() Mic {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mic
}

// MicListeners returns the sorted IDs of add-ons actively receiving room audio right now.
func (s *Server) MicListeners() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.micListenersLocked()
}

func (s *Server) micListenersLocked() []string {
	var ids []string
	for id, a := range s.addons {
		if a.mic.flowing {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// notifyMicActiveLocked calls sink.ActiveChanged if the active listener set changed. Caller must
// hold s.micMu and NOT s.mu.
func (s *Server) notifyMicActiveLocked(sink Mic, ids []string) {
	if slices.Equal(s.micActive, ids) {
		return
	}
	s.micActive = slices.Clone(ids)
	if sink != nil {
		sink.ActiveChanged(slices.Clone(ids))
	}
}

// MicMuted tells the server that the device's microphones were muted or unmuted. While muted,
// queued rings are drained immediately, no frames are sent to any add-on, mic.state says muted,
// and ActiveChanged reports no active listeners. When unmuted, add-ons that previously called
// mic.start resume flowing automatically and receive mic.state{flowing: true, reason: "started"}.
func (s *Server) MicMuted(muted bool) {
	s.micMu.Lock()
	defer s.micMu.Unlock()
	var emits []micEmit
	s.mu.Lock()
	s.micMuted = muted
	for _, a := range s.addons {
		if muted {
			a.mic.seqRing.clear()
			if a.talk.turn != nil {
				a.talk.turn.ring.drain()
			}
		}
		if !a.mic.wanted {
			continue
		}
		st := addonapi.MicState{Flowing: !muted, Reason: addonapi.MicReasonStarted}
		if muted {
			st = addonapi.MicState{Flowing: false, Reason: addonapi.MicReasonMuted}
			if a.mic.ring != nil {
				a.mic.ring.drain()
			}
		}
		a.mic.flowing = st.Flowing
		if !a.mic.stateSent || a.mic.lastState != st {
			a.mic.lastState = st
			a.mic.stateSent = true
			emits = append(emits, micEmit{id: a.grant.ID, state: st})
		}
	}
	ids := s.micListenersLocked()
	sink := s.mic
	s.mu.Unlock()
	for _, e := range emits {
		s.Emit(e.id, addonapi.EventMicState, e.state)
	}
	s.notifyMicActiveLocked(sink, ids)
}

// MicDrain discards queued frames and clears every add-on's sequence-number ring without changing
// mic.start state. Called when audio is withheld for a phone call or software cut so an add-on
// cannot receive queued pre-call frames or report wakes against them.
func (s *Server) MicDrain() {
	s.mu.Lock()
	for _, a := range s.addons {
		if a.mic.ring != nil {
			a.mic.ring.drain()
		}
		if a.talk.turn != nil {
			a.talk.turn.ring.drain()
		}
		a.mic.seqRing.clear()
	}
	s.mu.Unlock()
}

// PushMicFrame enqueues one 20 ms frame (320 samples at 16 kHz mono) to every add-on currently
// receiving room audio. It never blocks on socket I/O and drops frames for any add-on whose
// 16-frame ring is full. While muted, it does nothing. Because no history sample position is
// supplied, frames pushed via PushMicFrame are not recorded in seqRing for wake.report.
func (s *Server) PushMicFrame(samples []int16, flags uint16) {
	s.pushMicFrame(samples, flags, 0, time.Time{}, false)
}

// PushMicFrameAt enqueues one 20 ms frame tagged with its monotonic history sample position and
// capture time so wake.report can map mic.sock sequence numbers back to exact PCM boundaries once
// the frame is written to mic.sock.
func (s *Server) PushMicFrameAt(samples []int16, flags uint16, samplePos uint64, capturedAt time.Time) {
	if capturedAt.IsZero() {
		capturedAt = s.Now()
	}
	s.pushMicFrame(samples, flags, samplePos, capturedAt, true)
}

func (s *Server) pushMicFrame(samples []int16, flags uint16, samplePos uint64, capturedAt time.Time, hasPos bool) {
	if len(samples) != addonapi.MicFrameSamples {
		return
	}
	s.mu.Lock()
	if s.micMuted {
		s.mu.Unlock()
		return
	}
	for _, a := range s.addons {
		if !a.mic.flowing {
			continue
		}
		a.mic.seq++
		if a.mic.ring != nil {
			a.mic.ring.pushAt(a.mic.seq, flags, samples, samplePos, capturedAt, hasPos)
		}
	}
	s.mu.Unlock()
}

func (s *Server) micOp(c *conn, req addonapi.Request) (any, error) {
	if err := args(req, &addonapi.None{}); err != nil {
		return nil, err
	}
	sink := s.micSink()
	if sink == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no microphone for an add-on")
	}
	a := c.a
	s.micMu.Lock()
	defer s.micMu.Unlock()
	// Re-read the sink under micMu in case SetMic changed it.
	sink = s.micSink()
	if sink == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no microphone for an add-on")
	}

	switch req.Op {
	case addonapi.OpMicStart:
		// Read the device's current mute state for this add-on's own start decision (failing closed
		// on a read error), without modifying the server-wide s.micMuted so a transient error cannot
		// latch other listeners muted. Only SetMic and MicMuted update s.micMuted.
		sinkMuted := sink.Muted()
		s.mu.Lock()
		select {
		case <-c.gone:
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the connection has closed")
		default:
		}
		if s.addons[a.grant.ID] != a || a.ctx.Err() != nil {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on has stopped")
		}
		muted := s.micMuted || sinkMuted
		a.mic.wanted = true
		st := addonapi.MicState{Flowing: !muted, Reason: addonapi.MicReasonStarted}
		if muted {
			st = addonapi.MicState{Flowing: false, Reason: addonapi.MicReasonMuted}
		}
		a.mic.flowing = st.Flowing
		emit := !a.mic.stateSent || a.mic.lastState != st
		a.mic.lastState = st
		a.mic.stateSent = true
		ids := s.micListenersLocked()
		s.mu.Unlock()
		if emit {
			s.Emit(a.grant.ID, addonapi.EventMicState, st)
		}
		s.notifyMicActiveLocked(sink, ids)
		return st, nil

	case addonapi.OpMicStop:
		s.mu.Lock()
		select {
		case <-c.gone:
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the connection has closed")
		default:
		}
		if s.addons[a.grant.ID] != a || a.ctx.Err() != nil {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on has stopped")
		}
		a.mic.wanted = false
		a.mic.flowing = false
		a.mic.seqRing.clear()
		if a.mic.ring != nil {
			a.mic.ring.drain()
		}
		st := addonapi.MicState{Flowing: false, Reason: addonapi.MicReasonStopped}
		emit := !a.mic.stateSent || a.mic.lastState != st
		a.mic.lastState = st
		a.mic.stateSent = true
		ids := s.micListenersLocked()
		s.mu.Unlock()
		if emit {
			s.Emit(a.grant.ID, addonapi.EventMicState, st)
		}
		s.notifyMicActiveLocked(sink, ids)
		return st, nil

	case addonapi.OpMicStatus:
		s.mu.Lock()
		if s.addons[a.grant.ID] != a || a.ctx.Err() != nil {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on has stopped")
		}
		var st addonapi.MicState
		switch {
		case !a.mic.wanted:
			st = addonapi.MicState{Flowing: false, Reason: addonapi.MicReasonStopped}
		case a.mic.flowing && !s.micMuted:
			st = addonapi.MicState{Flowing: true, Reason: addonapi.MicReasonStarted}
		default:
			st = addonapi.MicState{Flowing: false, Reason: addonapi.MicReasonMuted}
		}
		s.mu.Unlock()
		return st, nil
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q", req.Op)
}

func (s *Server) openMicSocket(dir string, uid uint32) (net.Listener, error) {
	path := filepath.Join(dir, addonapi.MicSocketName)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	err = os.Chmod(path, 0o600)
	if err == nil {
		err = s.Chown(path, int(uid))
	}
	if err != nil {
		ln.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return ln, nil
}

func (s *Server) acceptMic(a *addon, ln net.Listener) {
	for {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		go s.serveMicConn(a, nc)
	}
}

func (s *Server) serveMicConn(a *addon, nc net.Conn) {
	defer nc.Close()
	uid, err := s.PeerUID(nc)
	if err != nil || uid == 0 || uid != a.grant.UID || (s.Allowed != nil && !s.Allowed(uid)) {
		s.warn(a.grant.ID, "mic refused", "addonapi: a mic audio connection was refused", "uid", uid, "err", err)
		return
	}
	// Keep the kernel send buffer as small as the kernel allows while still fitting one packet:
	// Linux clamps SO_SNDBUF up to SOCK_MIN_SNDBUF (4608 bytes, holding only a few 652-byte frames
	// after sk_buff overhead), so a slow reader exercises the 16-frame ring promptly and at most a
	// few already-written frames can sit in the socket after a mute or mic.stop.
	if u, ok := nc.(*net.UnixConn); ok {
		_ = u.SetWriteBuffer(addonapi.MicPacketSize)
	}
	ring := newMicRing()
	s.mu.Lock()
	if s.addons[a.grant.ID] != a || s.Now().Before(a.banned) {
		s.mu.Unlock()
		return
	}
	oldConn := a.mic.conn
	oldRing := a.mic.ring
	a.mic.connGen++
	gen := a.mic.connGen
	a.mic.conn = nc
	a.mic.ring = ring
	a.mic.seqRing.clear()
	s.mu.Unlock()

	if oldRing != nil {
		oldRing.close()
	}
	if oldConn != nil {
		_ = oldConn.Close()
	}

	defer func() {
		ring.close()
		s.mu.Lock()
		if a.mic.connGen == gen {
			a.mic.conn = nil
			a.mic.ring = nil
			a.mic.seqRing.clear()
		}
		s.mu.Unlock()
	}()

	// Watch for client close (or unexpected writes on this server-to-client socket) so the writer
	// exits immediately even while stopped or muted.
	go func() {
		var b [1]byte
		_, _ = nc.Read(b[:])
		ring.close()
		_ = nc.Close()
	}()

	var pkt [addonapi.MicPacketSize]byte
	for {
		for {
			meta, rgen, ok, closed := ring.popMeta(&pkt)
			if closed {
				return
			}
			if !ok {
				break
			}
			if hook := micBeforeWrite.Load(); hook != nil {
				(*hook)()
			}
			_ = nc.SetWriteDeadline(time.Now().Add(micWriteWithin))
			if meta.hasPos {
				s.mu.Lock()
				still := a.mic.connGen == gen && ring.current(rgen) && a.mic.flowing && !s.micMuted
				if still {
					a.mic.seqRing.record(meta.seq, meta.samplePos, meta.at)
				}
				s.mu.Unlock()
				if !still {
					continue
				}
			} else if !ring.current(rgen) {
				continue
			}
			if _, err := nc.Write(pkt[:]); err != nil {
				return
			}
		}
		<-ring.ready
	}
}

// micClearLocked clears an add-on's room audio flow state atomically under s.mu when its last API
// connection closes, returning any active mic.sock stream connection and ring for the caller to
// close outside the lock.
func (s *Server) micClearLocked(a *addon) (net.Conn, *micRing) {
	conn := a.mic.conn
	ring := a.mic.ring
	if conn != nil || ring != nil {
		a.mic.connGen++
	}
	a.mic.conn = nil
	a.mic.ring = nil
	a.mic.wanted = false
	a.mic.flowing = false
	a.mic.seqRing.clear()
	a.mic.stateSent = false
	return conn, ring
}

// micDrop syncs the device's active listener set after an add-on's last API connection closed and
// cleared its room audio state (micClearLocked). Re-reading the current listener set under s.micMu
// ensures a new connection that called mic.start in between is never cleared or dropped.
func (s *Server) micDrop(_ *addon) {
	s.micMu.Lock()
	defer s.micMu.Unlock()
	s.mu.Lock()
	ids := s.micListenersLocked()
	sink := s.mic
	s.mu.Unlock()
	s.notifyMicActiveLocked(sink, ids)
}

// micClose immediately shuts down an add-on's mic.sock listener and active stream connection when
// the add-on stops, is removed, or has its grant reopened without mic.listen.
func (s *Server) micClose(a *addon) {
	s.micMu.Lock()
	defer s.micMu.Unlock()
	s.mu.Lock()
	ln := a.mic.ln
	conn := a.mic.conn
	ring := a.mic.ring
	if conn != nil || ring != nil {
		a.mic.connGen++
	}
	a.mic.ln = nil
	a.mic.conn = nil
	a.mic.ring = nil
	a.mic.wanted = false
	a.mic.flowing = false
	a.mic.seqRing.clear()
	ids := s.micListenersLocked()
	sink := s.mic
	s.mu.Unlock()
	if ring != nil {
		ring.close()
	}
	if conn != nil {
		_ = conn.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if a.dir != "" { // a stream-served add-on (ServePipe) has no folder of its own: the name joined
		// onto the empty one would be a mic.sock in the daemon's working directory
		_ = os.Remove(filepath.Join(a.dir, addonapi.MicSocketName))
	}
	s.notifyMicActiveLocked(sink, ids)
}
