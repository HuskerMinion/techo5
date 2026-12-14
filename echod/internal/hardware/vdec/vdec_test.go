//go:build linux

package vdec

import (
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// fake is an in-process helper speaking PROTOCOL.md on a socketpair.
type fake struct {
	t        *testing.T
	sock     int
	mmu      sync.Mutex
	mode     string // "", "stale", "eio", "silent", "crash"; set with setMode
	frames   int    // frames DECODE reports as ready
	decodes  atomic.Int32
	opens    atomic.Int32
	unsealed atomic.Int32
	closes   atomic.Int32
	openW    atomic.Uint32 // the picture OPEN reports; 1280x720 when zero
	openH    atomic.Uint32
	outW     uint32
	outH     uint32
	killed   chan struct{}
	finished chan struct{}
}

func install(t *testing.T, f *fake) {
	t.Helper()
	Reset()
	Shutdown()
	select {
	case <-stream: // a test that left its stream open
	default:
	}
	present = func() bool { return true }
	f.t = t
	if f.outW == 0 {
		f.outW, f.outH = 4, 2
	}
	spawn = func() (*proc, error) {
		fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		f.sock = fds[1]
		f.killed = make(chan struct{})
		f.finished = make(chan struct{})
		p := &proc{sock: fds[0], done: make(chan struct{})}
		p.kill = func() {
			select {
			case <-f.killed:
			default:
				close(f.killed)
				unix.Shutdown(f.sock, unix.SHUT_RDWR)
			}
		}
		go func() { f.serve(); close(p.done) }()
		return p, nil
	}
	t.Cleanup(func() {
		Shutdown()
		spawn, present = spawnSandboxed, filesPresent
		Reset()
	})
}

func (f *fake) getMode() string  { f.mmu.Lock(); defer f.mmu.Unlock(); return f.mode }
func (f *fake) setMode(m string) { f.mmu.Lock(); f.mode = m; f.mmu.Unlock() }

func (f *fake) serve() {
	defer unix.Close(f.sock)
	var out [][]byte
	var inMem []byte
	for {
		var req request
		rb := unsafe.Slice((*byte)(unsafe.Pointer(&req)), unsafe.Sizeof(req))
		oob := make([]byte, unix.CmsgSpace(4*MaxSlots))
		n, oobn, _, _, err := unix.Recvmsg(f.sock, rb, oob, 0)
		if err != nil || n == 0 {
			return
		}
		var fds []int
		if oobn > 0 {
			msgs, _ := unix.ParseSocketControlMessage(oob[:oobn])
			for _, m := range msgs {
				got, _ := unix.ParseUnixRights(&m)
				fds = append(fds, got...)
			}
		}
		var rep reply
		// Like the real helper: a memfd that could shrink under its mapping is refused.
		refused := false
		for _, fd := range fds {
			if seals, err := unix.FcntlInt(uintptr(fd), unix.F_GET_SEALS, 0); err != nil || seals&unix.F_SEAL_SHRINK == 0 || seals&unix.F_SEAL_GROW == 0 {
				f.unsealed.Add(1)
				refused = true
			}
		}
		op := req.op
		if refused {
			op = 0
		}
		switch op {
		case opHello:
			rep.a = [7]uint32{1, 19, 3, 1920, 1088}
		case opOpen:
			f.opens.Add(1)
			inMem, _ = unix.Mmap(fds[0], 0, InputBytes, unix.PROT_READ, unix.MAP_SHARED)
			if string(inMem[:4]) != "\x00\x00\x00\x01" {
				rep.status = -int32(syscall.EINVAL)
			}
			if w, h := f.openW.Load(), f.openH.Load(); w != 0 || h != 0 {
				rep.a = [7]uint32{w, h, w, h}
			} else {
				rep.a = [7]uint32{1280, 720, 1280, 736, 0, 0}
			}
		case opAttach:
			out = nil
			for _, fd := range fds {
				m, _ := unix.Mmap(fd, 0, int(req.a[2]), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
				out = append(out, m)
			}
			rep.a = [7]uint32{f.outW, f.outH}
		case opDecode:
			n := f.decodes.Add(1)
			switch f.getMode() {
			case "silent":
				continue
			case "crash":
				return
			case "stale":
				rep.status = -int32(syscall.ESTALE)
			case "eio":
				rep.status = -int32(syscall.EIO)
			default:
				if int(n) > 1 && req.a[3] != noSlot { // one access unit of latency
					pts := uint64(req.a[1]) | uint64(req.a[2])<<32
					copy(out[req.a[3]], []byte(strings.Repeat("x", 12)))
					out[req.a[3]][0] = inMem[0] // proves the AU reached the helper
					rep.a = [7]uint32{1, uint32(pts), uint32(pts >> 32), 1}
				}
			}
		case opDrain:
			f.mmu.Lock()
			have := f.frames > 0
			if have {
				f.frames--
			}
			f.mmu.Unlock()
			if have {
				binary.LittleEndian.PutUint32(unsafe.Slice((*byte)(unsafe.Pointer(&rep.a[1])), 4), 7)
				rep.a[0] = 1
			}
		case opClose:
			f.closes.Add(1)
		}
		if refused {
			rep.status = -int32(syscall.EINVAL)
		}
		wb := unsafe.Slice((*byte)(unsafe.Pointer(&rep)), unsafe.Sizeof(rep))
		if err := unix.Sendmsg(f.sock, wb, nil, nil, 0); err != nil {
			return
		}
	}
}

var annexB = []byte{0, 0, 0, 1, 0x67, 1, 2, 3}

func TestRoundTrip(t *testing.T) {
	f := &fake{}
	install(t, f)
	c, err := GetCaps()
	if err != nil || c.Chip != 19 || !c.Has(H264) || !c.Has(HEVC) || c.MaxW != 1920 {
		t.Fatalf("caps %+v %v", c, err)
	}
	s, err := Open(H264, annexB)
	if err != nil {
		t.Fatal(err)
	}
	pic := s.Picture()
	if pic.W != 1280 || pic.H != 720 || pic.BufH != 736 {
		t.Fatalf("picture %+v", pic)
	}
	slots, w, h, err := s.Attach(false, 4, 64)
	if err != nil || len(slots) != 4 || w != 4 || h != 2 {
		t.Fatalf("attach %v %d %d %v", slots, w, h, err)
	}
	au := []byte{0xAB, 2, 3}
	if r, err := s.Decode(au, 40*time.Millisecond, 1); err != nil || r.Has {
		t.Fatalf("first decode %+v %v", r, err)
	}
	r, err := s.Decode(au, 80*time.Millisecond, 2)
	if err != nil || !r.Has || r.PTS != 80*time.Millisecond || r.More != 1 {
		t.Fatalf("second decode %+v %v", r, err)
	}
	if slots[2].Mem[0] != 0xAB {
		t.Errorf("slot not filled through the shared memory: %x", slots[2].Mem[:2])
	}
	f.mmu.Lock()
	f.frames = 1
	f.mmu.Unlock()
	if r, err := s.Drain(0, true); err != nil || !r.Has {
		t.Fatalf("drain %+v %v", r, err)
	}
	if r, _ := s.Drain(0, true); r.Has {
		t.Error("drained more than there was")
	}
	s.Close()
	if f.closes.Load() != 1 {
		t.Error("CLOSE not sent")
	}
	// The helper serves the next stream.
	s2, err := Open(H264, annexB)
	if err != nil || f.opens.Load() != 2 {
		t.Fatalf("second stream: %v", err)
	}
	s2.Close()
}

func TestOneStreamAtATime(t *testing.T) {
	install(t, &fake{})
	openLockWait = 50 * time.Millisecond
	defer func() { openLockWait = 3 * time.Second }()
	s, err := Open(H264, annexB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(H264, annexB); err != ErrBusy {
		t.Errorf("second open: %v", err)
	}
	s.Close()
}

func TestStatusErrorsKeepTheHelper(t *testing.T) {
	f := &fake{mode: "stale"}
	install(t, f)
	s, _ := Open(H264, annexB)
	s.Attach(false, 2, 64)
	_, err := s.Decode([]byte{1}, 0, 0)
	if !Stale(err) || Broken(err) {
		t.Fatalf("err %v", err)
	}
	f.setMode("eio")
	_, err = s.Decode([]byte{1}, 0, 0)
	if Broken(err) || Stale(err) || err == nil {
		t.Fatalf("err %v", err)
	}
	s.Close()
	if !Available() {
		t.Error("a status error must not start the back-off")
	}
}

func TestTimeoutDropsAndBacksOff(t *testing.T) {
	f := &fake{mode: "silent"}
	install(t, f)
	decodeWait = 100 * time.Millisecond
	defer func() { decodeWait = 3 * time.Second }()
	s, _ := Open(H264, annexB)
	s.Attach(false, 2, 64)
	if _, err := s.Decode([]byte{1}, 0, 0); !Broken(err) {
		t.Fatalf("err %v", err)
	}
	select {
	case <-f.killed:
	case <-time.After(time.Second):
		t.Error("helper not killed")
	}
	s.Close()
	if Available() {
		t.Error("available straight after a timeout")
	}
	if _, err := Open(H264, annexB); err == nil {
		t.Error("opened during the back-off")
	}
	// The wait doubles per failure up to the maximum.
	mu.Lock()
	w1 := wait
	mu.Unlock()
	if w1 != retryFirst {
		t.Errorf("first wait %v", w1)
	}
}

func TestCrashAndRecovery(t *testing.T) {
	f := &fake{mode: "crash"}
	install(t, f)
	retryFirst = 20 * time.Millisecond
	defer func() { retryFirst = time.Minute }()
	s, _ := Open(H264, annexB)
	s.Attach(false, 2, 64)
	if _, err := s.Decode([]byte{1}, 0, 0); !Broken(err) {
		t.Fatalf("err %v", err)
	}
	s.Close()
	time.Sleep(60 * time.Millisecond)
	f.setMode("")
	s2, err := Open(H264, annexB)
	if err != nil {
		t.Fatalf("not back after the wait: %v", err)
	}
	s2.Close()
}

func TestBackoffDoubles(t *testing.T) {
	Reset()
	mu.Lock()
	defer mu.Unlock()
	noteFailure(time.Time{})
	a := wait
	noteFailure(time.Time{})
	b := wait
	for i := 0; i < 10; i++ {
		noteFailure(time.Time{})
	}
	if a != time.Minute || b != 2*time.Minute || wait != 30*time.Minute {
		t.Errorf("%v %v %v", a, b, wait)
	}
	noteFailure(time.Now().Add(-time.Hour)) // ran steady
	if wait != time.Minute {
		t.Errorf("after a steady run: %v", wait)
	}
	failed, wait = time.Time{}, 0
}

func TestUnavailableWhenFilesMissing(t *testing.T) {
	Reset()
	savedLib := libSource
	libSource = "/nonexistent"
	defer func() { libSource = savedLib }()
	if filesPresent() || Available() {
		t.Error("available without the libraries")
	}
}

func TestSandboxAttr(t *testing.T) {
	a := sysProcAttr(&syscall.Credential{Uid: 91, Gid: 91})
	if a.Chroot != rootDir || !a.Setpgid || a.Pdeathsig != syscall.SIGKILL ||
		a.Cloneflags != syscall.CLONE_NEWNET|syscall.CLONE_NEWNS || a.Credential.Uid != 91 {
		t.Errorf("%+v", a)
	}
}

func TestMountInfo(t *testing.T) {
	p := t.TempDir() + "/mi"
	os.WriteFile(p, []byte("36 35 98:0 /a /run/techo5/vdec/lib ro,nosuid shared:1 - ext4 /dev/x rw\n"), 0o644)
	m, err := mountedAt(p)
	if err != nil || m["/run/techo5/vdec/lib"] != "ro,nosuid" || m["/run/techo5/vdec"] != "" {
		t.Errorf("%v %v", m, err)
	}
}

func TestBadPictureSizeDoesNotLeakTheStream(t *testing.T) {
	for _, sz := range [][2]uint32{{0, 1}, {9000, 9000}} {
		f := &fake{}
		f.openW.Store(sz[0])
		f.openH.Store(sz[1])
		install(t, f)
		openLockWait = 200 * time.Millisecond
		if _, err := Open(H264, annexB); err == nil {
			t.Fatalf("%v: accepted", sz)
		}
		f.openW.Store(0)
		f.openH.Store(0)
		s, err := Open(H264, annexB) // would be ErrBusy if the slot leaked, or deadlock if released twice
		if err != nil {
			t.Fatalf("%v: next open: %v", sz, err)
		}
		s.Close()
		openLockWait = 3 * time.Second
	}
}

func TestIdleHelperIsEnded(t *testing.T) {
	f := &fake{}
	install(t, f)
	idleAfter = 50 * time.Millisecond
	defer func() { idleAfter = 2 * time.Minute }()
	s, err := Open(H264, annexB)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	select {
	case <-f.killed:
	case <-time.After(2 * time.Second):
		t.Fatal("the idle helper was not ended")
	}
	idleDone(t)
	s2, err := Open(H264, annexB) // starts a new one
	if err != nil {
		t.Fatal(err)
	}
	idleAfter = 2 * time.Minute // so the timer this Close arms cannot fire in a later test
	s2.Close()
	stopIdle()
}

// idleDone waits until the idle timer's callback, which has ended the helper, lets the stream slot go:
// install drains a slot left held, and would otherwise take the callback's, so that the callback then
// takes the next test's and that test's Close waits for ever.
func idleDone(t *testing.T) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		select {
		case stream <- struct{}{}:
			<-stream
			return
		default:
		}
	}
	t.Fatal("the idle callback kept the stream slot")
}

func TestAvailableDoesNotWaitOnAStart(t *testing.T) {
	Reset()
	Shutdown()
	present = func() bool { return true }
	release := make(chan struct{})
	spawn = func() (*proc, error) { <-release; return nil, errors.New("no") }
	defer func() { spawn, present = spawnSandboxed, filesPresent }()
	go GetCaps()
	time.Sleep(50 * time.Millisecond)
	done := make(chan bool)
	go func() { done <- Available() }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Available waited on a spawn")
	}
	close(release)
	time.Sleep(50 * time.Millisecond)
	Reset()
}

func TestAbortWhileACallIsInFlight(t *testing.T) {
	f := &fake{mode: "silent"}
	install(t, f)
	s, err := Open(H264, annexB)
	if err != nil {
		t.Fatal(err)
	}
	s.Attach(false, 2, 64)
	errc := make(chan error)
	go func() { _, err := s.Decode([]byte{1}, 0, 0); errc <- err }()
	time.Sleep(50 * time.Millisecond)
	s.Abort(errors.New("test"))
	select {
	case err := <-errc:
		if !Broken(err) {
			t.Errorf("%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the call did not return after Abort")
	}
	s.Close()
}

func TestFailedOpenArmsTheIdleTimer(t *testing.T) {
	f := &fake{}
	f.openW.Store(9000)
	f.openH.Store(9000)
	install(t, f)
	idleAfter = 50 * time.Millisecond
	defer func() { idleAfter = 2 * time.Minute }()
	if _, err := Open(H264, annexB); err == nil {
		t.Fatal("accepted")
	}
	select {
	case <-f.killed:
	case <-time.After(2 * time.Second):
		t.Fatal("the helper of a failed open stayed")
	}
	idleDone(t)
}

func TestMemfdsAreSealedAgainstShrinking(t *testing.T) {
	f := &fake{}
	install(t, f)
	s, err := Open(H264, annexB) // the fake refuses an unsealed input
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Attach(false, 2, 64); err != nil { // and unsealed outputs
		t.Fatal(err)
	}
	if f.unsealed.Load() != 0 {
		t.Errorf("%d unsealed memfds sent", f.unsealed.Load())
	}
	// The slot cannot be shrunk from our side either.
	if err := unix.Ftruncate(s.slots[0].fd, 1); err == nil {
		t.Error("a slot could be truncated")
	}
	s.Close()
}

// A helper started only to answer GetCaps (the stream then not taken) is ended once idle, like one a
// stream used.
func TestCapsOnlyHelperIsEnded(t *testing.T) {
	f := &fake{}
	install(t, f)
	idleAfter = 50 * time.Millisecond
	defer func() { idleAfter = 2 * time.Minute }()
	if _, err := GetCaps(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.killed:
	case <-time.After(2 * time.Second):
		t.Fatal("the helper started for its caps was kept")
	}
	idleDone(t)
}
