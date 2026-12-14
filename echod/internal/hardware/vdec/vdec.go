//go:build linux

// Package vdec is echod's side of techo5-vdec (tools/vdec), the helper that drives the MT8163's vendor
// video decoder (/dev/Vcodec and three vendor libraries) on the Echo Show 5 2nd gen under Linux 6.18.
// The wire protocol is tools/vdec/PROTOCOL.md: one SOCK_SEQPACKET socket, fixed-size requests and
// replies, buffers passed once as memfds. The helper serves one stream at a time and is started on
// first use and kept; it is a separate, sandboxed process (sandbox_linux.go), so a fault in the vendor
// code ends it and not the daemon, and every call here reports an error the video player answers by
// decoding on the cores instead.
package vdec

import (
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	protoVersion = 1

	opHello  = 1
	opOpen   = 2
	opAttach = 3
	opDecode = 4
	opDrain  = 5
	opClose  = 6

	// NoSlot in DECODE says no output slot is offered.
	noSlot = 0xffffffff

	// InputBytes is the input memfd: config at its start at OPEN, one access unit at offset 0 per DECODE.
	InputBytes = 2 << 20
	// MaxSlots is the most output slots (the protocol's 16).
	MaxSlots = 16

	// Codecs, as OPEN names them and HELLO's mask has them (bit codec-1).
	H264 = 1
	HEVC = 2
)

// Waits bound one request each. A decode of a 1080p frame is tens of milliseconds; the player gives up
// on a helper at 3 seconds, as its plan says.
var (
	helloWait  = 30 * time.Second // the vendor libraries load first
	openWait   = 8 * time.Second  // buffers are allocated
	decodeWait = 3 * time.Second
	closeWait  = 3 * time.Second
	// openLockWait is how long Open waits for the stream before it, which is being ended.
	openLockWait = 3 * time.Second
)

// Back-off after the helper failed (a crash, a request not answered in time, or it would not start): as
// the screen's GPU path, a minute doubling to half an hour, back to a minute once a helper has run
// steadily for steady. Variables for the tests.
var (
	retryFirst = time.Minute
	retryMax   = 30 * time.Minute
	steady     = 10 * time.Minute
)

type request struct {
	op uint32
	a  [7]uint32
}

type reply struct {
	status int32
	a      [7]uint32
	text   [96]byte
}

// StatusError is the helper's own answer to a request it would not do: it is fine and serves on. Any
// other error is the transport's (a crash, a timeout) and the helper is dropped for it.
type StatusError struct {
	Errno syscall.Errno
	Text  string
}

func (e *StatusError) Error() string {
	if e.Text != "" {
		return "vdec: the helper refused: " + e.Errno.Error() + ": " + e.Text
	}
	return "vdec: the helper refused: " + e.Errno.Error()
}
func (e *StatusError) Unwrap() error { return e.Errno }

// Stale is whether err is the helper saying the stream changed its picture (-ESTALE): close and open
// again, or decode on the cores.
func Stale(err error) bool { return errors.Is(err, syscall.ESTALE) }

// Broken is whether err left the helper dropped (a transport failure) as against its own refusal.
func Broken(err error) bool {
	var st *StatusError
	return err != nil && !errors.As(err, &st)
}

// ErrBusy is Open finding another stream still open.
var ErrBusy = errors.New("vdec: another stream is open")

// proc is a running helper: its socket, how to end it, and when it is gone.
type proc struct {
	sock    int
	kill    func()
	done    chan struct{}
	started time.Time
	caps    Caps
	cmu     sync.Mutex // held by a call, and by stop before it closes sock
	closed  bool
}

// Caps is what HELLO says the helper and the decoder can do.
type Caps struct {
	Chip         int
	Codecs       uint32 // bit0 H.264, bit1 HEVC
	MaxW, MaxH   int
	helloVersion uint32
}

// Has is whether the decoder takes codec (H264 or HEVC).
func (c Caps) Has(codec int) bool { return codec > 0 && codec < 32 && c.Codecs&(1<<(codec-1)) != 0 }

var (
	mu      sync.Mutex
	running *proc
	failed  time.Time     // when the helper last could not be started or failed; not tried for wait
	wait    time.Duration // the wait after the last failure
	// spawn starts a helper and returns it with its socket; the sandboxed launch, or a fake in the tests.
	spawn = spawnSandboxed
	// present is whether the files a helper needs are there; a variable for the tests.
	present = filesPresent
	// stream is held, as a one-slot semaphore, from Open to Close.
	stream = make(chan struct{}, 1)
)

// Available is whether a helper may be tried now: the device, the vendor libraries and the binary are
// there and the helper has not failed lately. It starts nothing and never waits on a start.
func Available() bool {
	mu.Lock()
	ok := backoffOver()
	mu.Unlock()
	return ok && present()
}

func backoffOver() bool {
	return failed.IsZero() || time.Since(failed) >= wait
}

// GetCaps starts the helper if need be and says what it decodes.
func GetCaps() (Caps, error) {
	p, err := ensure()
	if err != nil {
		return Caps{}, err
	}
	startIdle() // a helper started only for its answer is not kept for ever; an open stream stops this
	return p.caps, nil
}

// startMu serializes starts, so mu (which Available takes) is never held through a spawn and a HELLO.
var startMu sync.Mutex

// ensure is the running helper, started and greeted if it is not. Called without mu.
func ensure() (*proc, error) {
	mu.Lock()
	if running != nil {
		p := running
		mu.Unlock()
		return p, nil
	}
	mu.Unlock()
	startMu.Lock()
	defer startMu.Unlock()
	mu.Lock()
	if running != nil {
		p := running
		mu.Unlock()
		return p, nil
	}
	if !backoffOver() {
		mu.Unlock()
		return nil, errors.New("vdec: helper failed recently")
	}
	mu.Unlock()
	if !present() {
		return nil, errors.New("vdec: the device, the vendor libraries or the helper is missing")
	}
	p, err := spawn()
	if err != nil {
		mu.Lock()
		noteFailure(time.Time{})
		mu.Unlock()
		return nil, fmt.Errorf("vdec: start: %w", err)
	}
	p.started = time.Now()
	r, err := p.call(request{op: opHello, a: [7]uint32{protoVersion}}, nil, helloWait)
	if err == nil && r.a[0] != protoVersion {
		err = fmt.Errorf("the helper speaks version %d", r.a[0])
	}
	if err != nil {
		p.stop()
		mu.Lock()
		noteFailure(p.started)
		mu.Unlock()
		return nil, fmt.Errorf("vdec: hello: %w", err)
	}
	p.caps = Caps{Chip: int(r.a[1]), Codecs: r.a[2], MaxW: int(r.a[3]), MaxH: int(r.a[4]), helloVersion: r.a[0]}
	slog.Info("vdec up", "chip", p.caps.Chip, "codecs", p.caps.Codecs, "max", fmt.Sprintf("%dx%d", p.caps.MaxW, p.caps.MaxH))
	mu.Lock()
	running = p
	mu.Unlock()
	return p, nil
}

// noteFailure starts or lengthens the wait before the next try. A helper that had run steady since
// started begins again at the first wait.
func noteFailure(started time.Time) {
	switch {
	case wait == 0 || (!started.IsZero() && time.Since(started) >= steady):
		wait = retryFirst
	default:
		wait = min(2*wait, retryMax)
	}
	failed = time.Now()
}

// drop ends the running helper after err: SIGKILL, which frees the decoder's lock and buffers in the
// kernel, and a wait before the next try. Wants mu.
func drop(p *proc, err error) {
	if running != p {
		return
	}
	slog.Warn("vdec: helper dropped, back to the cores", "err", err, "retry in", retryWaitFor(p))
	running = nil
	p.stop()
	noteFailure(p.started)
}

func retryWaitFor(p *proc) time.Duration {
	if time.Since(p.started) >= steady {
		return retryFirst
	}
	return min(max(2*wait, retryFirst), retryMax)
}

// Reset forgets a failure, so the next call starts the helper at once (tests, and an operator's
// retry).
func Reset() {
	mu.Lock()
	defer mu.Unlock()
	failed, wait = time.Time{}, 0
}

// Shutdown ends the helper, with no failure noted: the daemon is going, or the player has no more use
// for it.
func Shutdown() {
	mu.Lock()
	p := running
	running = nil
	mu.Unlock()
	if p != nil {
		p.stop()
	}
}

// stop ends the process and lets its socket go: the kill makes a call in flight return, and the
// descriptor is closed only once none is (cmu), so a reused descriptor number is never written to.
func (p *proc) stop() {
	p.kill()
	_ = unix.Shutdown(p.sock, unix.SHUT_RDWR)
	p.cmu.Lock()
	if !p.closed {
		p.closed = true
		unix.Close(p.sock)
	}
	p.cmu.Unlock()
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
	}
}

// call sends one request with fds and waits for the reply. Used by one caller at a time.
func (p *proc) call(req request, fds []int, wait time.Duration) (reply, error) {
	var r reply
	p.cmu.Lock()
	defer p.cmu.Unlock()
	if p.closed {
		return r, errors.New("vdec: the helper is gone")
	}
	b := unsafe.Slice((*byte)(unsafe.Pointer(&req)), unsafe.Sizeof(req))
	var oob []byte
	if len(fds) > 0 {
		oob = unix.UnixRights(fds...)
	}
	if err := unix.Sendmsg(p.sock, b, oob, nil, 0); err != nil {
		return r, fmt.Errorf("vdec: send: %w", err)
	}
	deadline := time.Now().Add(wait)
	poll := []unix.PollFd{{Fd: int32(p.sock), Events: unix.POLLIN}}
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return r, errors.New("vdec: no reply in time")
		}
		n, err := unix.Poll(poll, int(left.Milliseconds())+1)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return r, fmt.Errorf("vdec: poll: %w", err)
		}
		if n > 0 {
			break
		}
	}
	rb := unsafe.Slice((*byte)(unsafe.Pointer(&r)), unsafe.Sizeof(r))
	n, _, _, _, err := unix.Recvmsg(p.sock, rb, nil, 0)
	if err != nil {
		return r, fmt.Errorf("vdec: receive: %w", err)
	}
	if n != len(rb) {
		return r, fmt.Errorf("vdec: short reply (%d bytes): the helper went away", n)
	}
	if r.status != 0 {
		return r, &StatusError{Errno: syscall.Errno(-r.status), Text: cstring(r.text[:])}
	}
	return r, nil
}

func cstring(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

// Picture is what OPEN says of the stream's pictures.
type Picture struct {
	W, H         int // the picture, SPS crop applied
	BufW, BufH   int // the library's aligned buffer
	CropX, CropY int
}

// Slot is one output buffer: a memfd the helper writes a frame into and echod reads in place.
type Slot struct {
	Index int
	Mem   []byte // the whole slot; a frame is OutW*OutH*3/2 bytes at its start
	fd    int
	gone  bool // release has run
}

// Stream is one open stream; the helper serves one at a time. Calls on it are not concurrent, except
// Abort.
type Stream struct {
	p       *proc
	mu      sync.Mutex
	in      []byte
	inFd    int
	slots   []*Slot
	pic     Picture
	outW    int
	outH    int
	closed  bool
	dead    error // set once the transport failed
	nonDead bool
}

// Open starts the helper if need be and opens a stream of codec (H264 or HEVC) whose parameter sets,
// Annex-B, are config. Only one stream is open at a time; the next Open waits briefly for the last
// one's Close. Close must be called.
func Open(codec int, config []byte) (*Stream, error) {
	if len(config) == 0 || len(config) > InputBytes {
		return nil, fmt.Errorf("vdec: a %d byte configuration", len(config))
	}
	select {
	case stream <- struct{}{}:
	case <-time.After(openLockWait):
		return nil, ErrBusy
	}
	s, err := open(codec, config)
	if err != nil {
		<-stream
		startIdle() // a helper this failed open started is not kept for ever
		return nil, err
	}
	return s, nil
}

func open(codec int, config []byte) (*Stream, error) {
	stopIdle()
	p, err := ensure()
	if err != nil {
		return nil, err
	}
	if !p.caps.Has(codec) {
		return nil, &StatusError{Errno: syscall.ENOTSUP, Text: "codec not in the decoder's mask"}
	}
	fd, err := unix.MemfdCreate("techo5-vdec-in", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, err
	}
	if err := unix.Ftruncate(fd, InputBytes); err != nil {
		unix.Close(fd)
		return nil, err
	}
	if err := sealSize(fd); err != nil {
		unix.Close(fd)
		return nil, err
	}
	mem, err := unix.Mmap(fd, 0, InputBytes, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	copy(mem, config)
	s := &Stream{p: p, in: mem, inFd: fd}
	r, err := s.call(request{op: opOpen, a: [7]uint32{uint32(codec), uint32(len(config)), 0}}, []int{fd}, openWait)
	if err != nil {
		s.release()
		return nil, err
	}
	s.pic = Picture{W: int(r.a[0]), H: int(r.a[1]), BufW: int(r.a[2]), BufH: int(r.a[3]), CropX: int(r.a[4]), CropY: int(r.a[5])}
	if s.pic.W <= 0 || s.pic.H <= 0 || s.pic.W > 8192 || s.pic.H > 8192 {
		s.shutdown() // the caller (Open) lets the stream slot go
		return nil, fmt.Errorf("vdec: a %dx%d picture", s.pic.W, s.pic.H)
	}
	return s, nil
}

// Picture is the stream's picture size (after the SPS crop), before any halving.
func (s *Stream) Picture() Picture { return s.pic }

// call is p.call that drops the helper when the transport fails. s.mu is held by the caller or not
// needed (open).
func (s *Stream) call(req request, fds []int, wait time.Duration) (reply, error) {
	if s.dead != nil {
		return reply{}, s.dead
	}
	r, err := s.p.call(req, fds, wait)
	if Broken(err) {
		s.dead = err
		mu.Lock()
		drop(s.p, err)
		mu.Unlock()
	}
	return r, err
}

// Attach gives the helper k output slots of bytes each and says whether to halve 2:1 while detiling. It
// returns the slots and the size of the frames they will hold (NV12, after the crop and the halving).
func (s *Stream) Attach(halve bool, k, bytes int) (slots []*Slot, outW, outH int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k < 1 || k > MaxSlots || bytes <= 0 || len(s.slots) != 0 {
		return nil, 0, 0, fmt.Errorf("vdec: %d slots of %d bytes", k, bytes)
	}
	var fds []int
	var made []*Slot
	undo := func() {
		for _, sl := range made {
			sl.release()
		}
	}
	for i := 0; i < k; i++ {
		fd, err := unix.MemfdCreate("techo5-vdec-out", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
		if err != nil {
			undo()
			return nil, 0, 0, err
		}
		sl := &Slot{Index: i, fd: fd}
		made = append(made, sl)
		if err := unix.Ftruncate(fd, int64(bytes)); err != nil {
			undo()
			return nil, 0, 0, err
		}
		if err := sealSize(fd); err != nil {
			undo()
			return nil, 0, 0, err
		}
		mem, err := unix.Mmap(fd, 0, bytes, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
		if err != nil {
			undo()
			return nil, 0, 0, err
		}
		sl.Mem = mem
		fds = append(fds, fd)
	}
	var flags uint32
	if halve {
		flags = 1
	}
	r, err := s.call(request{op: opAttach, a: [7]uint32{flags, uint32(k), uint32(bytes)}}, fds, openWait)
	if err != nil {
		undo()
		return nil, 0, 0, err
	}
	s.outW, s.outH = int(r.a[0]), int(r.a[1])
	if s.outW <= 0 || s.outH <= 0 || s.outW*s.outH*3/2 > bytes {
		undo()
		return nil, 0, 0, fmt.Errorf("vdec: the helper's %dx%d output does not fit %d byte slots", s.outW, s.outH, bytes)
	}
	s.slots = made
	return made, s.outW, s.outH, nil
}

// Result is a DECODE or DRAIN's answer.
type Result struct {
	Has  bool          // the slot offered now holds a frame
	PTS  time.Duration // that frame's presentation time
	More int           // frames still ready inside the helper
}

// Decode gives the helper one access unit (Annex-B, with its parameter sets where they change) with its
// presentation time, and offers output slot (or none: slot < 0) for a frame that is ready.
func (s *Stream) Decode(au []byte, pts time.Duration, slot int) (Result, error) {
	if len(au) == 0 {
		return Result{}, &StatusError{Errno: syscall.EINVAL, Text: "empty access unit"}
	}
	if len(au) > InputBytes {
		return Result{}, &StatusError{Errno: syscall.ENOSPC, Text: "access unit larger than the input"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Result{}, errors.New("vdec: stream closed")
	}
	copy(s.in, au)
	us := uint64(pts.Microseconds())
	return s.result(s.call(request{op: opDecode, a: [7]uint32{uint32(len(au)), uint32(us), uint32(us >> 32), slotArg(slot)}}, nil, decodeWait))
}

// Drain asks for a frame the helper holds into slot; eos flushes the decoder first (the stream ended).
// Has is false when nothing is left.
func (s *Stream) Drain(slot int, eos bool) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Result{}, errors.New("vdec: stream closed")
	}
	var e uint32
	if eos {
		e = 1
	}
	return s.result(s.call(request{op: opDrain, a: [7]uint32{uint32(slot), e}}, nil, decodeWait))
}

func slotArg(slot int) uint32 {
	if slot < 0 {
		return noSlot
	}
	return uint32(slot)
}

func (s *Stream) result(r reply, err error) (Result, error) {
	if err != nil {
		return Result{}, err
	}
	pts := int64(uint64(r.a[1]) | uint64(r.a[2])<<32)
	return Result{Has: r.a[0] != 0, PTS: time.Duration(pts) * time.Microsecond, More: int(r.a[3])}, nil
}

// Abort kills the helper under a call that is waiting on it: the call returns an error, and the helper
// is dropped like one that crashed. For the player stopping a video whose decoder is stuck.
func (s *Stream) Abort(reason error) {
	mu.Lock()
	drop(s.p, reason)
	mu.Unlock()
}

// Close ends the stream: CLOSE to the helper (which then serves the next), and the slots' and the
// input's descriptors let go. The slots' memory stays mapped until the last frame using it is
// unreachable, since the screen may still be showing one. The helper is ended after idleAfter with no
// stream.
func (s *Stream) Close() {
	if s.shutdown() {
		<-stream
		startIdle()
	}
}

// shutdown does Close's work but leaves the stream slot to the caller; false when already done.
func (s *Stream) shutdown() bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	s.closed = true
	if s.dead == nil {
		if r, err := s.call(request{op: opClose}, nil, closeWait); err == nil {
			if t := cstring(r.text[:]); t != "" {
				slog.Debug("vdec: closed", "helper", t) // "leaked=N dma_live=N"
			}
		}
	}
	s.mu.Unlock()
	s.release()
	return true
}

// idleAfter is how long the helper is kept once the last stream has closed.
var idleAfter = 2 * time.Minute

var idleTimer *time.Timer

func startIdle() {
	mu.Lock()
	defer mu.Unlock()
	if idleTimer != nil {
		idleTimer.Stop()
	}
	idleTimer = time.AfterFunc(idleAfter, func() {
		select {
		case stream <- struct{}{}: // no stream is open: the slot is ours for the moment
			Shutdown()
			<-stream
		default:
		}
	})
}

func stopIdle() {
	mu.Lock()
	if idleTimer != nil {
		idleTimer.Stop()
	}
	mu.Unlock()
}

// release lets the descriptors go and unmaps the input; the slots' memory is unmapped by a cleanup once
// nothing refers to it.
func (s *Stream) release() {
	for _, sl := range s.slots {
		sl.release()
	}
	if s.in != nil {
		_ = unix.Munmap(s.in)
		s.in = nil
	}
	if s.inFd != 0 {
		unix.Close(s.inFd)
		s.inFd = 0
	}
}

func (sl *Slot) release() {
	if sl.gone {
		return
	}
	sl.gone = true
	if sl.fd != 0 {
		unix.Close(sl.fd)
		sl.fd = 0
	}
	if sl.Mem != nil {
		runtimeUnmapLater(sl, sl.Mem)
	}
}

// runtimeUnmapLater unmaps mem once sl is unreachable (see Close).
func runtimeUnmapLater(sl *Slot, mem []byte) {
	runtime.AddCleanup(sl, func(m []byte) { _ = unix.Munmap(m) }, mem)
}

// sealSize makes the memfd's size final (never resized after OPEN/ATTACH): the helper refuses a memfd
// that could shrink under its mapping, which would end it with SIGBUS.
func sealSize(fd int) error {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_ADD_SEALS, unix.F_SEAL_SHRINK|unix.F_SEAL_GROW)
	return err
}
