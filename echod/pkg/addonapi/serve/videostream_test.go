//go:build linux

package serve

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type fakeVideoStreamBackend struct {
	mu            sync.Mutex
	available     bool
	suspendErr    error
	startErr      error
	events        []string
	nextPlay      uint64
	activePlay    uint64
	activeEnd     func(err error, eof bool)
	command       func(action string, to time.Duration) bool
	waitCommand   func(action string, to time.Duration) bool // what StopForSeek was given
	readBytes     []byte
	readDone      chan struct{}
	suspendCalled chan struct{}
	suspendGate   chan struct{}
	// suspendGateBeforeAllow, when true, blocks on suspendGate before evaluating allow() to
	// simulate a show goroutine preempted between seat.Disable and Display acquiring panel.mu.
	suspendGateBeforeAllow bool
	startCalled            chan struct{}
	startGate              chan struct{}
	startGateBeforeAllow   bool
}

func (b *fakeVideoStreamBackend) Available() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.available
}

func (b *fakeVideoStreamBackend) SuspendPanel(addonID string, allow func() bool) error {
	b.mu.Lock()
	called := b.suspendCalled
	gate := b.suspendGate
	beforeAllow := b.suspendGateBeforeAllow
	b.mu.Unlock()
	if beforeAllow {
		if called != nil {
			select {
			case <-called:
			default:
				close(called)
			}
		}
		if gate != nil {
			<-gate
		}
	}
	if allow != nil && !allow() {
		return errors.New("suspend panel denied: lease no longer active")
	}
	b.mu.Lock()
	b.events = append(b.events, "suspend:"+addonID)
	err := b.suspendErr
	b.mu.Unlock()
	if !beforeAllow {
		if called != nil {
			select {
			case <-called:
			default:
				close(called)
			}
		}
		if gate != nil {
			<-gate
		}
	}
	return err
}

func (b *fakeVideoStreamBackend) ResumePanel(addonID string, allow func() bool) {
	if allow != nil && !allow() {
		return
	}
	b.mu.Lock()
	b.events = append(b.events, "resume:"+addonID)
	b.mu.Unlock()
}

func (b *fakeVideoStreamBackend) Start(addonID string, spec addonapi.VideoStreamOpen, r io.ReadCloser, allow func() bool, onEnd func(err error, eof bool), command func(action string, to time.Duration) bool) (uint64, error) {
	b.mu.Lock()
	b.command = command
	called := b.startCalled
	gate := b.startGate
	beforeAllow := b.startGateBeforeAllow
	b.mu.Unlock()
	if beforeAllow {
		if called != nil {
			select {
			case <-called:
			default:
				close(called)
			}
		}
		if gate != nil {
			<-gate
		}
	}
	if allow != nil && !allow() {
		return 0, errors.New("start stream denied: lease no longer active")
	}
	b.mu.Lock()
	b.events = append(b.events, "start:"+addonID+":"+spec.Codec)
	if b.startErr != nil {
		err := b.startErr
		b.mu.Unlock()
		return 0, err
	}
	b.nextPlay++
	id := b.nextPlay
	b.activePlay = id
	b.activeEnd = onEnd
	rd := b.readDone
	b.mu.Unlock()
	if !beforeAllow {
		if called != nil {
			select {
			case <-called:
			default:
				close(called)
			}
		}
		if gate != nil {
			<-gate
		}
	}

	// Drain reader in background like playStream's pump goroutine.
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				b.mu.Lock()
				b.readBytes = append(b.readBytes, buf[:n]...)
				b.mu.Unlock()
			}
			if err != nil {
				if rd != nil {
					select {
					case <-rd:
					default:
						close(rd)
					}
				}
				return
			}
		}
	}()
	return id, nil
}

func (b *fakeVideoStreamBackend) Clock(playID uint64, at, dur time.Duration, paused bool, rate float64) {
	b.mu.Lock()
	if dur > 0 {
		b.events = append(b.events, fmt.Sprintf("duration:%d", dur.Milliseconds()))
	}
	b.events = append(b.events, fmt.Sprintf("clock:%d:%d:%v:%g", playID, at.Milliseconds(), paused, rate))
	b.mu.Unlock()
}

func (b *fakeVideoStreamBackend) Stop(playID uint64) {
	b.mu.Lock()
	b.events = append(b.events, "stop")
	if b.activePlay == playID {
		b.activePlay = 0
		b.activeEnd = nil
	}
	b.mu.Unlock()
}

func (b *fakeVideoStreamBackend) StopForSeek(playID uint64, to time.Duration, command func(action string, to time.Duration) bool) {
	b.mu.Lock()
	b.events = append(b.events, fmt.Sprintf("stop-for-seek:%d", to.Milliseconds()))
	if b.activePlay == playID {
		b.activePlay = 0
		b.activeEnd = nil
	}
	b.waitCommand = command
	b.mu.Unlock()
}

func (b *fakeVideoStreamBackend) triggerEnd(err error, eof bool) {
	b.mu.Lock()
	fn := b.activeEnd
	b.activePlay = 0
	b.activeEnd = nil
	b.mu.Unlock()
	if fn != nil {
		fn(err, eof)
	}
}

func (b *fakeVideoStreamBackend) takeEvents() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := slices.Clone(b.events)
	b.events = nil
	return out
}

// startAutoSeatClient connects a fake compositor to seat.sock, opens the seat and DRM card, and
// responds to SERVER_DISABLE_SEAT unless blockDisable is set.
func startAutoSeatClient(t *testing.T, sock string, blockDisable *bool, mu *sync.Mutex, log *[]string) func() {
	t.Helper()
	uc, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatalf("dial seat.sock: %v", err)
	}
	cli := &fakeSeatClient{t: t, conn: uc}
	cli.send(seatClientOpenSeat, nil)
	_, _, _ = cli.readMsg() // seat_opened
	_, _, _ = cli.readMsg() // enable_seat
	cli.sendOpenDevice("/dev/dri/card0")
	_, _, fds := cli.readMsg()
	for _, fd := range fds {
		_ = syscall.Close(fd)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_ = uc.SetReadDeadline(time.Time{})
			op, size, err := seatReadHeader(uc)
			if err != nil {
				return
			}
			if size > 0 {
				buf := make([]byte, size)
				if _, err := io.ReadFull(uc, buf); err != nil {
					return
				}
			}
			switch op {
			case seatServerDisableSeat:
				mu.Lock()
				*log = append(*log, "seat:disable_req")
				block := *blockDisable
				mu.Unlock()
				if !block {
					buf := make([]byte, 4)
					binary.LittleEndian.PutUint16(buf[0:2], seatClientDisableSeat)
					_, _ = uc.Write(buf)
				}
			case seatServerSeatDisabled:
				mu.Lock()
				*log = append(*log, "seat:disabled")
				mu.Unlock()
			case seatServerEnableSeat:
				mu.Lock()
				*log = append(*log, "seat:enabled")
				mu.Unlock()
			}
		}
	}()
	return func() {
		_ = uc.Close()
		<-done
	}
}

func nextVideoStreamState(t *testing.T, c *addonapi.Client) addonapi.VideoStreamState {
	t.Helper()
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				t.Fatal("events channel closed while waiting for video.stream.state")
			}
			if st, ok := addonapi.VideoStreamStateOf(ev); ok {
				return st
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for video.stream.state")
		}
	}
}

func TestVideoStreamOpenCloseValidationAndPeerUID(t *testing.T) {
	// Without CapVideoStream, video.stream.open is denied.
	noCap := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = slices.DeleteFunc(slices.Clone(g.Caps), func(s string) bool { return s == addonapi.CapVideoStream })
		return g
	})
	noCap.s.SetPanel(&fakePanel{})
	noCap.s.SetVideoStream(&fakeVideoStreamBackend{available: true})
	cNo := noCap.dial()
	if _, err := cNo.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480}); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Fatalf("without CapVideoStream: %v, want denied", err)
	}

	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = append(g.Caps, addonapi.CapVideoStream)
		return g
	})
	dev := &fakeSeatDev{}
	r.s.seatOps = dev.ops(t)
	vs := &fakeVideoStreamBackend{available: true}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(&fakePanel{})
	r.s.SetVideoStream(vs)
	c := r.dial()

	// Without an active DRM panel lease, open is refused with busy.
	if _, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480}); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("open without lease: %v, want busy", err)
	}

	// Bad parameters are refused with bad_request.
	badSpecs := []addonapi.VideoStreamOpen{
		{Codec: "vp9", Container: "fmp4", Width: 854, Height: 480},
		{Codec: "h264", Container: "mkv", Width: 854, Height: 480},
		{Codec: "h264", Container: "fmp4", Width: 32, Height: 480},
		{Codec: "h264", Container: "fmp4", Width: 3840, Height: 2160},
		{Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 120},
	}
	for _, spec := range badSpecs {
		if _, err := c.VideoStreamOpen(ctx(t), spec); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
			t.Fatalf("bad spec %+v: err=%v, want bad_request", spec, err)
		}
	}

	// Take DRM panel lease, then open video.stream.
	r.s.Asked("meals")
	if _, err := c.PanelTake(ctx(t)); err != nil {
		t.Fatalf("PanelTake: %v", err)
	}
	opened, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30, Title: "Clip"})
	if err != nil {
		t.Fatalf("VideoStreamOpen: %v", err)
	}
	if opened.ID == "" || opened.Socket == "" {
		t.Fatalf("unexpected opened: %+v", opened)
	}
	fi, err := os.Stat(opened.Socket)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("video.sock stat=%v err=%v, want 0600", fi, err)
	}

	// Second open while active is refused with busy.
	if _, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480}); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("second open: %v, want busy", err)
	}

	// Wrong peer UID and root are refused on video.sock.
	grantUID := uint32(os.Getuid())
	for _, badUID := range []uint32{0, grantUID + 1} {
		uid := badUID
		r.mu.Lock()
		r.peer = func(net.Conn) (uint32, error) { return uid, nil }
		r.mu.Unlock()
		nc, err := net.Dial("unix", opened.Socket)
		if err != nil {
			t.Fatalf("dial video.sock uid %d: %v", badUID, err)
		}
		_ = nc.SetReadDeadline(time.Now().Add(time.Second))
		var b [1]byte
		if _, err := nc.Read(b[:]); err == nil {
			_ = nc.Close()
			t.Fatalf("video.sock admitted uid %d", badUID)
		}
		_ = nc.Close()
	}

	// Matching add-on UID connects; listener closes so a second connection is refused.
	r.mu.Lock()
	r.peer = func(net.Conn) (uint32, error) { return grantUID, nil }
	r.mu.Unlock()
	vconn, err := net.Dial("unix", opened.Socket)
	if err != nil {
		t.Fatalf("dial video.sock: %v", err)
	}
	defer vconn.Close()

	// Wait briefly for acceptVideoStream to close the listener after admitting the one connection.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		nc, err := net.Dial("unix", opened.Socket)
		if err != nil {
			break
		}
		_ = nc.Close()
		time.Sleep(10 * time.Millisecond)
	}
	if nc, err := net.Dial("unix", opened.Socket); err == nil {
		_ = nc.Close()
		t.Fatal("video.sock accepted a second connection")
	}

	// Close removes video.sock and emits stopped/addon.
	if err := c.VideoStreamClose(ctx(t), opened.ID); err != nil {
		t.Fatalf("VideoStreamClose: %v", err)
	}
	st := nextVideoStreamState(t, c)
	if st.ID != opened.ID || st.State != addonapi.VideoStreamStateStopped || st.Reason != addonapi.VideoStreamReasonAddon {
		t.Fatalf("close state = %+v, want stopped/addon", st)
	}
	if _, err := os.Stat(opened.Socket); !os.IsNotExist(err) {
		t.Fatalf("video.sock still present after close: %v", err)
	}
}

func TestVideoStreamShowHideStopTapEOFErrorAndPreempt(t *testing.T) {
	oldTimeout := seatDisableTimeout
	seatDisableTimeout = 50 * time.Millisecond
	t.Cleanup(func() { seatDisableTimeout = oldTimeout })

	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = append(g.Caps, addonapi.CapVideoStream)
		return g
	})
	dev := &fakeSeatDev{}
	r.s.seatOps = dev.ops(t)
	vs := &fakeVideoStreamBackend{available: true}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(&fakePanel{})
	r.s.SetVideoStream(vs)
	c := r.dial()

	r.s.Asked("meals")
	lease, err := c.PanelTake(ctx(t))
	if err != nil {
		t.Fatalf("PanelTake: %v", err)
	}

	var seatMu sync.Mutex
	var seatLog []string
	blockDisable := true
	stopSeat := startAutoSeatClient(t, lease.SeatSocket, &blockDisable, &seatMu, &seatLog)
	defer stopSeat()

	opened, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30})
	if err != nil {
		t.Fatalf("VideoStreamOpen: %v", err)
	}

	// 1. Compositor fails to ack disable-seat -> show returns error, GPU never suspended.
	if err := c.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionShow); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Fatalf("show on disable timeout: %v, want unavailable", err)
	}
	if evs := vs.takeEvents(); len(evs) != 0 {
		t.Fatalf("SuspendPanel called despite seat disable timeout: %v", evs)
	}

	// Allow disable acks from here on.
	seatMu.Lock()
	blockDisable = false
	seatMu.Unlock()

	// 2. SuspendPanel failure rolls back by re-enabling seat.
	vs.mu.Lock()
	vs.suspendErr = errors.New("gpu busy")
	vs.mu.Unlock()
	if err := c.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionShow); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Fatalf("show on suspend error: %v, want unavailable", err)
	}
	vs.mu.Lock()
	vs.suspendErr = nil
	vs.mu.Unlock()
	_ = vs.takeEvents()

	// Connect data socket and write fMP4 bytes.
	vconn, err := net.Dial("unix", opened.Socket)
	if err != nil {
		t.Fatalf("dial video.sock: %v", err)
	}
	defer vconn.Close()
	_, _ = vconn.Write([]byte("ftypmoov"))

	// 3. Successful show -> SuspendPanel -> Start -> state playing.
	if err := c.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionShow); err != nil {
		t.Fatalf("show: %v", err)
	}
	if st := nextVideoStreamState(t, c); st.State != addonapi.VideoStreamStatePlaying || st.ID != opened.ID {
		t.Fatalf("show state = %+v, want playing", st)
	}
	if evs := vs.takeEvents(); !slices.Equal(evs, []string{"suspend:meals", "start:meals:h264"}) {
		t.Fatalf("show backend events = %v", evs)
	}

	// 4. Hide ends the stream -> Stop -> ResumePanel -> seat Enable -> state stopped/addon,
	//    video.sock removed, and "show" on the stopped stream is refused with bad_request.
	if err := c.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionHide); err != nil {
		t.Fatalf("hide: %v", err)
	}
	if st := nextVideoStreamState(t, c); st.State != addonapi.VideoStreamStateStopped || st.Reason != addonapi.VideoStreamReasonAddon {
		t.Fatalf("hide state = %+v, want stopped/addon", st)
	}
	if evs := vs.takeEvents(); !slices.Equal(evs, []string{"stop", "resume:meals"}) {
		t.Fatalf("hide backend events = %v", evs)
	}
	if _, err := os.Stat(opened.Socket); !os.IsNotExist(err) {
		t.Fatalf("video.sock survived hide: %v", err)
	}
	if err := c.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionShow); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("show after hide on same stream: %v, want bad_request", err)
	}

	// 5. Open a new stream -> show -> Tap on video -> ends stream (stopped/tap), removes video.sock.
	openedTap, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480})
	if err != nil {
		t.Fatalf("VideoStreamOpen for tap: %v", err)
	}
	if err := c.VideoStreamControl(ctx(t), openedTap.ID, addonapi.VideoStreamActionShow); err != nil {
		t.Fatalf("show for tap: %v", err)
	}
	_ = nextVideoStreamState(t, c) // playing
	_ = vs.takeEvents()
	r.s.VideoStreamTap("meals")
	if st := nextVideoStreamState(t, c); st.ID != openedTap.ID || st.State != addonapi.VideoStreamStateStopped || st.Reason != addonapi.VideoStreamReasonTap {
		t.Fatalf("tap state = %+v, want stopped/tap", st)
	}
	if evs := vs.takeEvents(); !slices.Equal(evs, []string{"stop", "resume:meals"}) {
		t.Fatalf("tap backend events = %v", evs)
	}
	if _, err := os.Stat(openedTap.Socket); !os.IsNotExist(err) {
		t.Fatalf("video.sock survived tap: %v", err)
	}
	if err := c.VideoStreamControl(ctx(t), openedTap.ID, addonapi.VideoStreamActionShow); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("show after tap on same stream: %v, want bad_request", err)
	}

	// 6. Open a new stream -> show -> EOF from decoder -> ResumePanel -> seat Enable -> state stopped/ended + socket removed.
	openedEOF, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480})
	if err != nil {
		t.Fatalf("VideoStreamOpen for EOF: %v", err)
	}
	if err := c.VideoStreamControl(ctx(t), openedEOF.ID, addonapi.VideoStreamActionShow); err != nil {
		t.Fatalf("show for EOF: %v", err)
	}
	_ = nextVideoStreamState(t, c) // playing
	_ = vs.takeEvents()
	vs.triggerEnd(nil, true)
	if st := nextVideoStreamState(t, c); st.ID != openedEOF.ID || st.State != addonapi.VideoStreamStateStopped || st.Reason != addonapi.VideoStreamReasonEnded {
		t.Fatalf("eof state = %+v, want stopped/ended", st)
	}
	if evs := vs.takeEvents(); !slices.Equal(evs, []string{"resume:meals"}) {
		t.Fatalf("eof backend events = %v", evs)
	}
	if _, err := os.Stat(openedEOF.Socket); !os.IsNotExist(err) {
		t.Fatalf("video.sock survived EOF: %v", err)
	}

	// 7. Open a new stream (replaces stopped stream) -> show -> error -> stopped/error + socket removed.
	opened2, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480})
	if err != nil {
		t.Fatalf("second VideoStreamOpen: %v", err)
	}
	if err := c.VideoStreamControl(ctx(t), opened2.ID, addonapi.VideoStreamActionShow); err != nil {
		t.Fatalf("show2: %v", err)
	}
	_ = nextVideoStreamState(t, c) // playing
	_ = vs.takeEvents()
	vs.triggerEnd(errors.New("vdec failed"), false)
	if st := nextVideoStreamState(t, c); st.ID != opened2.ID || st.State != addonapi.VideoStreamStateStopped || st.Reason != addonapi.VideoStreamReasonError {
		t.Fatalf("error state = %+v, want stopped/error", st)
	}
	if evs := vs.takeEvents(); !slices.Equal(evs, []string{"resume:meals"}) {
		t.Fatalf("error backend events = %v", evs)
	}
	if _, err := os.Stat(opened2.Socket); !os.IsNotExist(err) {
		t.Fatalf("video.sock survived error: %v", err)
	}

	// 8. Open a third stream -> show -> voice preemption ends both video stream and panel lease.
	opened3, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480})
	if err != nil {
		t.Fatalf("third VideoStreamOpen: %v", err)
	}
	if err := c.VideoStreamControl(ctx(t), opened3.ID, addonapi.VideoStreamActionShow); err != nil {
		t.Fatalf("show3: %v", err)
	}
	_ = nextVideoStreamState(t, c) // playing
	_ = vs.takeEvents()

	if id := r.s.ReleasePanel("", addonapi.PanelReasonVoice); id != "meals" {
		t.Fatalf("ReleasePanel = %q, want meals", id)
	}
	if st := nextVideoStreamState(t, c); st.ID != opened3.ID || st.State != addonapi.VideoStreamStateStopped || st.Reason != addonapi.VideoStreamReasonPreempted {
		t.Fatalf("preempt state = %+v, want stopped/preempted", st)
	}
	if evs := vs.takeEvents(); !slices.Equal(evs, []string{"stop"}) {
		t.Fatalf("preempt backend events = %v, want [stop]", evs)
	}
	if _, err := os.Stat(opened3.Socket); !os.IsNotExist(err) {
		t.Fatalf("video.sock survived preemption: %v", err)
	}
	if _, err := os.Stat(lease.SeatSocket); !os.IsNotExist(err) {
		t.Fatalf("seat.sock survived preemption: %v", err)
	}
	_ = context.Background()
}

func TestVideoStreamConcurrentOpenKeepsLiveSocket(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = append(g.Caps, addonapi.CapVideoStream)
		return g
	})
	dev := &fakeSeatDev{}
	r.s.seatOps = dev.ops(t)
	r.s.SetScreen(&sink{})
	r.s.SetPanel(&fakePanel{})
	r.s.SetVideoStream(&fakeVideoStreamBackend{available: true})

	c1 := r.dial()
	c2 := r.dial()
	r.s.Asked("meals")
	if _, err := c1.PanelTake(ctx(t)); err != nil {
		t.Fatalf("PanelTake: %v", err)
	}

	// Race two concurrent video.stream.open calls on two API connections. Exactly one must succeed,
	// the other must fail with busy, and the winning stream's video.sock must stay live on disk.
	spec := addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480}
	type openRes struct {
		out addonapi.VideoStreamOpened
		err error
	}
	start := make(chan struct{})
	res1, res2 := make(chan openRes, 1), make(chan openRes, 1)
	go func() {
		<-start
		out, err := c1.VideoStreamOpen(ctx(t), spec)
		res1 <- openRes{out, err}
	}()
	go func() {
		<-start
		out, err := c2.VideoStreamOpen(ctx(t), spec)
		res2 <- openRes{out, err}
	}()
	close(start)

	r1, r2 := <-res1, <-res2
	var won addonapi.VideoStreamOpened
	var lostErr error
	switch {
	case r1.err == nil && r2.err != nil:
		won, lostErr = r1.out, r2.err
	case r2.err == nil && r1.err != nil:
		won, lostErr = r2.out, r1.err
	default:
		t.Fatalf("concurrent open results: r1=%+v r2=%+v, want one success and one busy", r1, r2)
	}
	if addonapi.CodeOf(lostErr) != addonapi.CodeBusy {
		t.Fatalf("losing open err = %v, want busy", lostErr)
	}
	// The winning socket must still exist and accept the add-on's connection.
	nc, err := net.Dial("unix", won.Socket)
	if err != nil {
		t.Fatalf("winning video.sock unlinked or broken: %v", err)
	}
	_ = nc.Close()
}

func TestVideoStreamPreemptionDoesNotWaitForInFlightShow(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = append(g.Caps, addonapi.CapVideoStream)
		return g
	})
	dev := &fakeSeatDev{}
	r.s.seatOps = dev.ops(t)
	vs := &fakeVideoStreamBackend{
		available:     true,
		suspendCalled: make(chan struct{}),
		suspendGate:   make(chan struct{}),
	}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(&fakePanel{})
	r.s.SetVideoStream(vs)

	c := r.dial()
	r.s.Asked("meals")
	lease, err := c.PanelTake(ctx(t))
	if err != nil {
		t.Fatalf("PanelTake: %v", err)
	}
	var seatMu sync.Mutex
	var seatLog []string
	blockDisable := false
	stopSeat := startAutoSeatClient(t, lease.SeatSocket, &blockDisable, &seatMu, &seatLog)
	defer stopSeat()

	opened, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480})
	if err != nil {
		t.Fatalf("VideoStreamOpen: %v", err)
	}

	// Start "show", which blocks inside SuspendPanel (simulating slow enterGPU).
	showErr := make(chan error, 1)
	go func() {
		showErr <- c.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionShow)
	}()
	<-vs.suspendCalled

	// Voice preemption runs while SuspendPanel is still blocked: ReleasePanel must NOT block on
	// st.mu waiting for show to finish.
	relDone := make(chan string, 1)
	go func() {
		relDone <- r.s.ReleasePanel("", addonapi.PanelReasonVoice)
	}()
	select {
	case id := <-relDone:
		if id != "meals" {
			t.Fatalf("ReleasePanel = %q, want meals", id)
		}
	case <-time.After(500 * time.Millisecond):
		close(vs.suspendGate)
		t.Fatal("ReleasePanel stalled waiting for in-flight video.stream.control(show)")
	}

	// Unblock SuspendPanel: show must abort cleanly without calling Start or ResumePanel.
	close(vs.suspendGate)
	if err := <-showErr; addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Fatalf("aborted show err = %v, want unavailable", err)
	}
	if st := nextVideoStreamState(t, c); st.ID != opened.ID || st.State != addonapi.VideoStreamStateStopped || st.Reason != addonapi.VideoStreamReasonPreempted {
		t.Fatalf("preempt state = %+v, want stopped/preempted", st)
	}
	if evs := vs.takeEvents(); !slices.Equal(evs, []string{"suspend:meals"}) {
		t.Fatalf("backend events after preempted show = %v, want [suspend:meals]", evs)
	}
}

func TestVideoStreamStateEventsStrictlyOrdered(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = append(g.Caps, addonapi.CapVideoStream)
		return g
	})
	dev := &fakeSeatDev{}
	r.s.seatOps = dev.ops(t)
	vs := &fakeVideoStreamBackend{available: true}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(&fakePanel{})
	r.s.SetVideoStream(vs)

	r.freeze()
	c := r.dial()
	c2 := r.dial()
	r.s.Asked("meals")
	lease, err := c.PanelTake(ctx(t))
	if err != nil {
		t.Fatalf("PanelTake: %v", err)
	}
	var seatMu sync.Mutex
	var seatLog []string
	blockDisable := false
	stopSeat := startAutoSeatClient(t, lease.SeatSocket, &blockDisable, &seatMu, &seatLog)
	defer stopSeat()

	spec := addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480}
	for i := range 20 {
		r.advance(time.Second)
		opened, err := c.VideoStreamOpen(ctx(t), spec)
		if err != nil {
			t.Fatalf("iter %d open: %v", i, err)
		}
		startCalled := make(chan struct{})
		vs.mu.Lock()
		vs.startCalled = startCalled
		vs.startGate = nil
		vs.startGateBeforeAllow = false
		vs.mu.Unlock()

		showDone := make(chan error, 1)
		go func() {
			showDone <- c.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionShow)
		}()
		<-startCalled
		// Race immediate EOF, tap, or stop right as Start returns and videoStreamShow commits Playing.
		switch i % 3 {
		case 0:
			go vs.triggerEnd(nil, true)
		case 1:
			go r.s.VideoStreamTap("meals")
		default:
			go func() {
				_ = c2.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionStop)
			}()
		}
		showErr := <-showDone
		if showErr == nil && i%3 == 1 {
			// If the concurrent tap ran before st.state became playing (a no-op), tap once more so
			// the stream transitions to stopped.
			r.s.VideoStreamTap("meals")
		}

		// Drain state events for this stream id: if show succeeded, "playing" MUST precede
		// "stopped"; if aborted before playing, "playing" must never follow "stopped".
		var states []string
		deadline := time.After(2 * time.Second)
		for len(states) == 0 || states[len(states)-1] != addonapi.VideoStreamStateStopped {
			select {
			case ev, ok := <-c.Events():
				if !ok {
					t.Fatalf("iter %d events closed", i)
				}
				if st, ok := addonapi.VideoStreamStateOf(ev); ok && st.ID == opened.ID {
					states = append(states, st.State)
				}
			case <-deadline:
				t.Fatalf("iter %d timed out waiting for stopped; got %v (showErr=%v)", i, states, showErr)
			}
		}
		// Give any misordered trailing "playing" event a moment to surface if buggy.
		select {
		case ev := <-c.Events():
			if extra, ok := addonapi.VideoStreamStateOf(ev); ok && extra.ID == opened.ID {
				t.Fatalf("iter %d unexpected event %+v after stopped (states=%v)", i, extra, states)
			}
		default:
		}
		if showErr == nil {
			want := []string{addonapi.VideoStreamStatePlaying, addonapi.VideoStreamStateStopped}
			if !slices.Equal(states, want) {
				t.Fatalf("iter %d states = %v, want %v", i, states, want)
			}
		} else {
			for j, st := range states {
				if st == addonapi.VideoStreamStatePlaying {
					t.Fatalf("iter %d emitted playing at index %d despite failed show (%v): %v", i, j, showErr, states)
				}
			}
		}
		if err := c.VideoStreamClose(ctx(t), opened.ID); err != nil {
			t.Fatalf("iter %d close: %v", i, err)
		}
	}
}

func TestVideoStreamStaleShowCannotSuspendNextLeaseOrStart(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = append(g.Caps, addonapi.CapVideoStream)
		return g
	})
	dev := &fakeSeatDev{}
	r.s.seatOps = dev.ops(t)
	vs := &fakeVideoStreamBackend{
		available:              true,
		suspendCalled:          make(chan struct{}),
		suspendGate:            make(chan struct{}),
		suspendGateBeforeAllow: true,
	}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(&fakePanel{})
	r.s.SetVideoStream(vs)

	c1 := r.dial()
	c2 := r.dial()
	r.s.Asked("meals")
	lease1, err := c1.PanelTake(ctx(t))
	if err != nil {
		t.Fatalf("PanelTake #1: %v", err)
	}
	var seatMu sync.Mutex
	var seatLog []string
	blockDisable := false
	stopSeat1 := startAutoSeatClient(t, lease1.SeatSocket, &blockDisable, &seatMu, &seatLog)
	defer stopSeat1()

	spec := addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480}
	opened1, err := c1.VideoStreamOpen(ctx(t), spec)
	if err != nil {
		t.Fatalf("open #1: %v", err)
	}

	// Pause Lease #1's show on c1 right before SuspendPanel checks allow().
	show1Err := make(chan error, 1)
	go func() {
		show1Err <- c1.VideoStreamControl(ctx(t), opened1.ID, addonapi.VideoStreamActionShow)
	}()
	<-vs.suspendCalled

	// Preempt Lease #1 and immediately acquire Lease #2 on c2 for the SAME add-on while c1's
	// show is still blocked.
	if id := r.s.ReleasePanel("", addonapi.PanelReasonVoice); id != "meals" {
		t.Fatalf("ReleasePanel #1 = %q, want meals", id)
	}
	r.s.Asked("meals")
	lease2, err := c2.PanelTake(ctx(t))
	if err != nil {
		t.Fatalf("PanelTake #2: %v", err)
	}
	stopSeat2 := startAutoSeatClient(t, lease2.SeatSocket, &blockDisable, &seatMu, &seatLog)
	defer stopSeat2()

	// Unblock Lease #1's stale show: allow() must return false so Lease #2 is NEVER suspended.
	close(vs.suspendGate)
	if err := <-show1Err; addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Fatalf("stale show #1 err = %v, want unavailable", err)
	}
	if evs := vs.takeEvents(); len(evs) != 0 {
		t.Fatalf("stale show #1 touched backend on Lease #2: %v", evs)
	}

	// Now test the Start race: pause Lease #2's show right before Start checks allow(), preempt
	// Lease #2, then unblock Start -> allow() must return false so Start never runs.
	startCalled := make(chan struct{})
	startGate := make(chan struct{})
	vs.mu.Lock()
	vs.suspendCalled = nil
	vs.suspendGate = nil
	vs.suspendGateBeforeAllow = false
	vs.startCalled = startCalled
	vs.startGate = startGate
	vs.startGateBeforeAllow = true
	vs.mu.Unlock()

	opened2, err := c2.VideoStreamOpen(ctx(t), spec)
	if err != nil {
		t.Fatalf("open #2: %v", err)
	}
	show2Err := make(chan error, 1)
	go func() {
		show2Err <- c2.VideoStreamControl(ctx(t), opened2.ID, addonapi.VideoStreamActionShow)
	}()
	<-startCalled
	if id := r.s.ReleasePanel("", addonapi.PanelReasonVoice); id != "meals" {
		t.Fatalf("ReleasePanel #2 = %q, want meals", id)
	}
	close(startGate)
	if err := <-show2Err; addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Fatalf("stale show #2 err = %v, want unavailable", err)
	}
	if evs := vs.takeEvents(); !slices.Equal(evs, []string{"suspend:meals"}) {
		t.Fatalf("stale Start ran after preemption: events = %v, want [suspend:meals]", evs)
	}
}

// The "clock" action: refused when its numbers are out of bounds, ignored (no error) before show,
// and passed to the playing stream's backend with the stream time in milliseconds.
func TestVideoStreamClock(t *testing.T) {
	oldTimeout := seatDisableTimeout
	seatDisableTimeout = 50 * time.Millisecond
	t.Cleanup(func() { seatDisableTimeout = oldTimeout })
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = append(g.Caps, addonapi.CapVideoStream)
		return g
	})
	dev := &fakeSeatDev{}
	r.s.seatOps = dev.ops(t)
	vs := &fakeVideoStreamBackend{available: true}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(&fakePanel{})
	r.s.SetVideoStream(vs)
	c := r.dial()
	r.s.Asked("meals")
	lease, err := c.PanelTake(ctx(t))
	if err != nil {
		t.Fatalf("PanelTake: %v", err)
	}
	var seatMu sync.Mutex
	var seatLog []string
	blockDisable := false
	stopSeat := startAutoSeatClient(t, lease.SeatSocket, &blockDisable, &seatMu, &seatLog)
	defer stopSeat()
	opened, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30})
	if err != nil {
		t.Fatalf("VideoStreamOpen: %v", err)
	}

	call := func(ctrl addonapi.VideoStreamControl) error {
		return c.Call(ctx(t), addonapi.OpVideoStreamControl, ctrl, nil)
	}
	f := func(v float64) *float64 { return &v }
	for _, bad := range []addonapi.VideoStreamControl{
		{ID: opened.ID, Action: addonapi.VideoStreamActionClock},                                 // no clock_ms
		{ID: opened.ID, Action: addonapi.VideoStreamActionClock, ClockMS: f(-1)},                 // negative
		{ID: opened.ID, Action: addonapi.VideoStreamActionClock, ClockMS: f(2e10)},               // too far
		{ID: opened.ID, Action: addonapi.VideoStreamActionClock, ClockMS: f(1000), Rate: 5},      // too fast
		{ID: opened.ID, Action: addonapi.VideoStreamActionClock, ClockMS: f(1000), Rate: -0.5},   // negative rate
		{ID: opened.ID, Action: addonapi.VideoStreamActionClock, ClockMS: f(1000), Rate: 1e-300}, // too slow
	} {
		if err := call(bad); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
			t.Fatalf("clock %+v: %v, want bad_request", bad, err)
		}
	}
	// Before show: accepted, nothing passed on.
	if err := c.VideoStreamClock(ctx(t), opened.ID, 1000, false, 1); err != nil {
		t.Fatalf("clock before show: %v", err)
	}
	if evs := vs.takeEvents(); len(evs) != 0 {
		t.Fatalf("clock before show reached the backend: %v", evs)
	}

	vconn, err := net.Dial("unix", opened.Socket)
	if err != nil {
		t.Fatalf("dial video.sock: %v", err)
	}
	defer vconn.Close()
	_, _ = vconn.Write([]byte("ftypmoov"))
	if err := c.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionShow); err != nil {
		t.Fatalf("show: %v", err)
	}
	if st := nextVideoStreamState(t, c); st.State != addonapi.VideoStreamStatePlaying {
		t.Fatalf("state %+v, want playing", st)
	}
	_ = vs.takeEvents()
	if err := c.VideoStreamClock(ctx(t), opened.ID, 1500.4, true, 1); err != nil {
		t.Fatalf("clock: %v", err)
	}
	evs := vs.takeEvents()
	if len(evs) != 1 || !strings.HasPrefix(evs[0], "clock:") || !strings.HasSuffix(evs[0], ":1500:true:1") {
		t.Fatalf("clock events %v, want one clock:<play>:1500:true:1", evs)
	}
	// An unknown stream id is not found.
	if err := c.VideoStreamClock(ctx(t), "nope", 1, false, 1); addonapi.CodeOf(err) != addonapi.CodeNotFound {
		t.Fatalf("clock on unknown id: %v, want not_found", err)
	}
}
