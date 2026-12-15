//go:build linux

package serve

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeSeatClient speaks the client side of the seatd 0.9.3 wire protocol (libseat/backend/seatd.c).
type fakeSeatClient struct {
	t    *testing.T
	conn *net.UnixConn
}

func (c *fakeSeatClient) send(opcode uint16, payload []byte) {
	c.t.Helper()
	buf := make([]byte, 4+len(payload))
	binary.LittleEndian.PutUint16(buf[0:2], opcode)
	binary.LittleEndian.PutUint16(buf[2:4], uint16(len(payload)))
	copy(buf[4:], payload)
	if _, err := c.conn.Write(buf); err != nil {
		c.t.Fatalf("seat client write opcode %d: %v", opcode, err)
	}
}

func (c *fakeSeatClient) sendOpenDevice(path string) {
	c.t.Helper()
	raw := append([]byte(path), 0)
	payload := make([]byte, 2+len(raw))
	binary.LittleEndian.PutUint16(payload[0:2], uint16(len(raw)))
	copy(payload[2:], raw)
	c.send(seatClientOpenDevice, payload)
}

func (c *fakeSeatClient) sendCloseDevice(id int32) {
	c.t.Helper()
	var payload [4]byte
	binary.LittleEndian.PutUint32(payload[:], uint32(id))
	c.send(seatClientCloseDevice, payload[:])
}

func (c *fakeSeatClient) readMsg() (opcode uint16, body []byte, fds []int) {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var hdr [4]byte
	oob := make([]byte, syscall.CmsgSpace(4))
	n, oobn, _, _, err := c.conn.ReadMsgUnix(hdr[:], oob)
	if err != nil {
		c.t.Fatalf("seat client read header: %v", err)
	}
	if n < 4 {
		if _, err := io.ReadFull(c.conn, hdr[n:]); err != nil {
			c.t.Fatalf("seat client read header tail: %v", err)
		}
	}
	if oobn > 0 {
		cmsgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
		if err != nil {
			c.t.Fatalf("parse cmsg: %v", err)
		}
		for _, m := range cmsgs {
			got, err := syscall.ParseUnixRights(&m)
			if err != nil {
				c.t.Fatalf("parse unix rights: %v", err)
			}
			fds = append(fds, got...)
		}
	}
	opcode = binary.LittleEndian.Uint16(hdr[0:2])
	size := binary.LittleEndian.Uint16(hdr[2:4])
	if size > 0 {
		body = make([]byte, size)
		if _, err := io.ReadFull(c.conn, body); err != nil {
			c.t.Fatalf("seat client read body (%d bytes): %v", size, err)
		}
	}
	return opcode, body, fds
}

func newUnixSocketpair(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("socketpair: %v", err)
	}
	makeConn := func(fd int, name string) *net.UnixConn {
		f := os.NewFile(uintptr(fd), name)
		defer f.Close()
		nc, err := net.FileConn(f)
		if err != nil {
			t.Fatalf("FileConn(%s): %v", name, err)
		}
		return nc.(*net.UnixConn)
	}
	return makeConn(fds[0], "seat-srv"), makeConn(fds[1], "seat-cli")
}

type fakeSeatDev struct {
	mu      sync.Mutex
	opened  []string
	masters []string // "set:<fd>" or "drop:<fd>"
	closed  []int
	pipes   []*os.File // keep write ends alive until cleanup
}

func (d *fakeSeatDev) ops(t *testing.T) seatDeviceOps {
	t.Helper()
	t.Cleanup(func() {
		d.mu.Lock()
		for _, f := range d.pipes {
			_ = f.Close()
		}
		d.mu.Unlock()
	})
	return seatDeviceOps{
		resolvePath: func(p string) (string, error) { return filepath.Clean(p), nil },
		openDevice: func(p string) (int, error) {
			// Real pipe fd so SCM_RIGHTS transfers an actual kernel descriptor.
			r, w, err := os.Pipe()
			if err != nil {
				return -1, err
			}
			rawFD, err := syscall.Dup(int(r.Fd()))
			_ = r.Close()
			if err != nil {
				_ = w.Close()
				return -1, err
			}
			d.mu.Lock()
			d.opened = append(d.opened, p)
			d.pipes = append(d.pipes, w)
			d.mu.Unlock()
			return rawFD, nil
		},
		setMaster: func(fd int) error {
			d.mu.Lock()
			d.masters = append(d.masters, "set")
			d.mu.Unlock()
			return nil
		},
		dropMaster: func(fd int) error {
			d.mu.Lock()
			d.masters = append(d.masters, "drop")
			d.mu.Unlock()
			return nil
		},
		closeFD: func(fd int) error {
			d.mu.Lock()
			d.closed = append(d.closed, fd)
			d.mu.Unlock()
			return syscall.Close(fd)
		},
	}
}

func TestSeatProtocolHandshakeAndMasterOverSocketpair(t *testing.T) {
	srvConn, cliConn := newUnixSocketpair(t)
	t.Cleanup(func() { _ = cliConn.Close() })

	dev := &fakeSeatDev{}
	ss := newSeatServerFromConn("/dev/dri/card0", srvConn, dev.ops(t))
	t.Cleanup(ss.Close)

	cli := &fakeSeatClient{t: t, conn: cliConn}

	// 1. Open seat -> SERVER_SEAT_OPENED("seat0\x00") + SERVER_ENABLE_SEAT.
	cli.send(seatClientOpenSeat, nil)
	op, body, _ := cli.readMsg()
	if op != seatServerSeatOpened {
		t.Fatalf("open seat reply opcode = %#x, want %#x", op, seatServerSeatOpened)
	}
	nameLen := binary.LittleEndian.Uint16(body[0:2])
	if int(nameLen) != len(body)-2 || string(body[2:]) != "seat0\x00" {
		t.Fatalf("seat_opened body = %q (len=%d), want seat0\\x00", body[2:], nameLen)
	}
	op, body, _ = cli.readMsg()
	if op != seatServerEnableSeat || len(body) != 0 {
		t.Fatalf("second open_seat msg = %#x (len=%d), want SERVER_ENABLE_SEAT", op, len(body))
	}

	// 2. Ping -> Pong.
	cli.send(seatClientPing, nil)
	op, body, _ = cli.readMsg()
	if op != seatServerPong || len(body) != 0 {
		t.Fatalf("ping reply = %#x (len=%d), want SERVER_PONG", op, len(body))
	}

	// 3. Refused device paths: other card, render node, evdev, arbitrary file, path traversal.
	for _, badPath := range []string{"/dev/dri/card1", "/dev/dri/renderD128", "/dev/input/event0", "/etc/passwd", "/dev/dri/../fb0"} {
		cli.sendOpenDevice(badPath)
		op, body, fds := cli.readMsg()
		if op != seatServerError || len(body) != 4 || len(fds) != 0 {
			t.Fatalf("open %q: op=%#x body=%x fds=%v, want SERVER_ERROR", badPath, op, body, fds)
		}
		if code := int32(binary.LittleEndian.Uint32(body)); code != int32(syscall.EACCES) {
			t.Fatalf("open %q: errno = %d, want EACCES (%d)", badPath, code, syscall.EACCES)
		}
	}

	// 4. Open leased DRM card -> SERVER_DEVICE_OPENED + SCM_RIGHTS fd + setMaster.
	cli.sendOpenDevice("/dev/dri/card0")
	op, body, fds := cli.readMsg()
	if op != seatServerDeviceOpened || len(body) != 4 || len(fds) != 1 {
		t.Fatalf("open card0: op=%#x body=%x fds=%v", op, body, fds)
	}
	devID := int32(binary.LittleEndian.Uint32(body))
	if devID != 1 {
		t.Fatalf("device_id = %d, want 1", devID)
	}
	_ = syscall.Close(fds[0])

	// Re-opening same path increments refCnt and reuses device_id without reopening card.
	cli.sendOpenDevice("/dev/dri/./card0")
	op, body, fds = cli.readMsg()
	if op != seatServerDeviceOpened || int32(binary.LittleEndian.Uint32(body)) != 1 || len(fds) != 1 {
		t.Fatalf("re-open card0: op=%#x body=%x fds=%v", op, body, fds)
	}
	_ = syscall.Close(fds[0])
	dev.mu.Lock()
	openCount := len(dev.opened)
	dev.mu.Unlock()
	if openCount != 1 {
		t.Fatalf("underlying opens = %d, want 1", openCount)
	}

	// 5. Switch session is unsupported on single-session seat.
	var sess [4]byte
	binary.LittleEndian.PutUint32(sess[:], 2)
	cli.send(seatClientSwitchSession, sess[:])
	op, body, _ = cli.readMsg()
	if op != seatServerError || int32(binary.LittleEndian.Uint32(body)) != int32(syscall.ENOSYS) {
		t.Fatalf("switch_session: op=%#x body=%x, want ENOSYS", op, body)
	}

	// 6. Disable handshake: server sends SERVER_DISABLE_SEAT -> client acks CLIENT_DISABLE_SEAT ->
	//    server calls dropMaster and sends SERVER_SEAT_DISABLED.
	disErr := make(chan error, 1)
	go func() { disErr <- ss.Disable(500 * time.Millisecond) }()
	op, body, _ = cli.readMsg()
	if op != seatServerDisableSeat || len(body) != 0 {
		t.Fatalf("disable event = %#x (len=%d), want SERVER_DISABLE_SEAT", op, len(body))
	}
	cli.send(seatClientDisableSeat, nil)
	op, body, _ = cli.readMsg()
	if op != seatServerSeatDisabled || len(body) != 0 {
		t.Fatalf("disable ack reply = %#x (len=%d), want SERVER_SEAT_DISABLED", op, len(body))
	}
	if err := <-disErr; err != nil {
		t.Fatalf("Disable() = %v, want nil", err)
	}

	// Opening a device while disabled is refused with EPERM.
	cli.sendOpenDevice("/dev/dri/card0")
	op, body, _ = cli.readMsg()
	if op != seatServerError || int32(binary.LittleEndian.Uint32(body)) != int32(syscall.EPERM) {
		t.Fatalf("open while disabled: op=%#x body=%x, want EPERM", op, body)
	}

	// 7. Enable: server calls setMaster and sends SERVER_ENABLE_SEAT.
	if err := ss.Enable(); err != nil {
		t.Fatalf("Enable() = %v", err)
	}
	op, body, _ = cli.readMsg()
	if op != seatServerEnableSeat || len(body) != 0 {
		t.Fatalf("enable event = %#x (len=%d), want SERVER_ENABLE_SEAT", op, len(body))
	}

	// 8. Close device twice (refCnt 2 -> 1 -> 0 drops master and closes fd).
	cli.sendCloseDevice(1)
	op, _, _ = cli.readMsg()
	if op != seatServerDeviceClosed {
		t.Fatalf("first close_device = %#x", op)
	}
	dev.mu.Lock()
	closedAfterFirst := len(dev.closed)
	dev.mu.Unlock()
	if closedAfterFirst != 0 {
		t.Fatalf("fd closed early while refCnt > 0")
	}

	cli.sendCloseDevice(1)
	op, _, _ = cli.readMsg()
	if op != seatServerDeviceClosed {
		t.Fatalf("second close_device = %#x", op)
	}
	// Closing unknown device returns EBADF.
	cli.sendCloseDevice(99)
	op, body, _ = cli.readMsg()
	if op != seatServerError || int32(binary.LittleEndian.Uint32(body)) != int32(syscall.EBADF) {
		t.Fatalf("close unknown: op=%#x body=%x, want EBADF", op, body)
	}

	// 9. Close seat -> SERVER_SEAT_CLOSED.
	cli.send(seatClientCloseSeat, nil)
	op, _, _ = cli.readMsg()
	if op != seatServerSeatClosed {
		t.Fatalf("close_seat = %#x, want SERVER_SEAT_CLOSED", op)
	}

	dev.mu.Lock()
	gotMasters := slices.Clone(dev.masters)
	gotClosed := len(dev.closed)
	dev.mu.Unlock()
	wantMasters := []string{"set", "drop", "set", "drop"}
	if !slices.Equal(gotMasters, wantMasters) || gotClosed != 1 {
		t.Fatalf("masters=%v closed=%d, want %v closed=1", gotMasters, gotClosed, wantMasters)
	}
}

func TestSeatDisableTimeoutAndRecovery(t *testing.T) {
	srvConn, cliConn := newUnixSocketpair(t)
	t.Cleanup(func() { _ = cliConn.Close() })

	dev := &fakeSeatDev{}
	ss := newSeatServerFromConn("/dev/dri/card0", srvConn, dev.ops(t))
	t.Cleanup(ss.Close)

	cli := &fakeSeatClient{t: t, conn: cliConn}
	cli.send(seatClientOpenSeat, nil)
	_, _, _ = cli.readMsg() // seat_opened
	_, _, _ = cli.readMsg() // enable_seat
	cli.sendOpenDevice("/dev/dri/card0")
	_, _, fds := cli.readMsg()
	for _, fd := range fds {
		_ = syscall.Close(fd)
	}

	// Client reads SERVER_DISABLE_SEAT but never acks.
	disErr := make(chan error, 1)
	go func() { disErr <- ss.Disable(40 * time.Millisecond) }()
	op, _, _ := cli.readMsg()
	if op != seatServerDisableSeat {
		t.Fatalf("got %#x, want SERVER_DISABLE_SEAT", op)
	}
	if err := <-disErr; err == nil {
		t.Fatal("Disable succeeded despite missing client ack")
	}
	// Server sends SERVER_ENABLE_SEAT on timeout so a slow compositor is not left paused.
	op, _, _ = cli.readMsg()
	if op != seatServerEnableSeat {
		t.Fatalf("timeout recovery msg = %#x, want SERVER_ENABLE_SEAT", op)
	}
	dev.mu.Lock()
	gotMasters := slices.Clone(dev.masters)
	dev.mu.Unlock()
	if !slices.Equal(gotMasters, []string{"set"}) {
		t.Fatalf("dropMaster must not run on timeout: masters=%v", gotMasters)
	}
}

func TestSeatSocketPeerUIDAndCleanupOnLeaseEnd(t *testing.T) {
	r := newRig(t, everything)
	dev := &fakeSeatDev{}
	r.s.seatOps = dev.ops(t)
	p := &fakePanel{}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(p)

	c := r.dial()
	ch := c.WatchPanel()
	r.s.Asked("meals")
	lease, err := c.PanelTake(ctx(t))
	if err != nil {
		t.Fatalf("PanelTake: %v", err)
	}
	<-ch // active: true
	if lease.SeatSocket == "" {
		t.Fatal("DRM PanelLease missing seat_socket")
	}
	fi, err := os.Stat(lease.SeatSocket)
	if err != nil {
		t.Fatalf("stat seat.sock: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("seat.sock mode = %o, want 0600", fi.Mode().Perm())
	}

	// Wrong peer UID and root (0) are rejected at accept.
	grantUID := uint32(os.Getuid())
	for _, badUID := range []uint32{0, grantUID + 1} {
		uid := badUID
		r.mu.Lock()
		r.peer = func(net.Conn) (uint32, error) { return uid, nil }
		r.mu.Unlock()
		nc, err := net.Dial("unix", lease.SeatSocket)
		if err != nil {
			t.Fatalf("dial seat.sock (uid %d): %v", badUID, err)
		}
		_ = nc.SetReadDeadline(time.Now().Add(time.Second))
		var b [1]byte
		if _, err := nc.Read(b[:]); err == nil {
			_ = nc.Close()
			t.Fatalf("seat.sock admitted peer uid %d", badUID)
		}
		_ = nc.Close()
	}

	// Matching add-on UID connects, opens seat and DRM card.
	r.mu.Lock()
	r.peer = func(net.Conn) (uint32, error) { return grantUID, nil }
	r.mu.Unlock()
	uc, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: lease.SeatSocket, Net: "unix"})
	if err != nil {
		t.Fatalf("dial seat.sock: %v", err)
	}
	defer uc.Close()
	cli := &fakeSeatClient{t: t, conn: uc}
	cli.send(seatClientOpenSeat, nil)
	_, _, _ = cli.readMsg() // seat_opened
	_, _, _ = cli.readMsg() // enable_seat
	cli.sendOpenDevice("/dev/dri/card0")
	_, _, fds := cli.readMsg()
	for _, fd := range fds {
		_ = syscall.Close(fd)
	}

	// Ending the panel lease drops master, closes retained fds, disconnects client, and removes seat.sock.
	if err := c.PanelRelease(ctx(t)); err != nil {
		t.Fatalf("PanelRelease: %v", err)
	}
	<-ch // active: false
	if _, err := os.Stat(lease.SeatSocket); !os.IsNotExist(err) {
		t.Fatalf("seat.sock survived lease end: err=%v", err)
	}
	dev.mu.Lock()
	closed := len(dev.closed)
	masters := slices.Clone(dev.masters)
	dev.mu.Unlock()
	if closed != 1 || !slices.Equal(masters, []string{"set", "drop"}) {
		t.Fatalf("after lease end: closed=%d masters=%v, want closed=1 masters=[set drop]", closed, masters)
	}
}

func TestSeatDisableAckRacesTimerAndWriteFailureResetsDisabled(t *testing.T) {
	// Scenario A: handleDisableSeatAck drops master and is midway through writing
	// SERVER_SEAT_DISABLED when Disable()'s timer fires. Disable must wait for the ack and return
	// nil rather than reporting timeout while master is dropped and the compositor is paused.
	srvConn, cliConn := newUnixSocketpair(t)
	t.Cleanup(func() { _ = cliConn.Close() })

	dev := &fakeSeatDev{}
	ops := dev.ops(t)
	dropGate := make(chan struct{})
	dropEntered := make(chan struct{})
	origDrop := ops.dropMaster
	ops.dropMaster = func(fd int) error {
		select {
		case <-dropEntered:
		default:
			close(dropEntered)
		}
		<-dropGate
		return origDrop(fd)
	}
	ss := newSeatServerFromConn("/dev/dri/card0", srvConn, ops)
	t.Cleanup(ss.Close)

	cli := &fakeSeatClient{t: t, conn: cliConn}
	cli.send(seatClientOpenSeat, nil)
	_, _, _ = cli.readMsg() // seat_opened
	_, _, _ = cli.readMsg() // enable_seat
	cli.sendOpenDevice("/dev/dri/card0")
	_, _, fds := cli.readMsg()
	for _, fd := range fds {
		_ = syscall.Close(fd)
	}

	disErr := make(chan error, 1)
	go func() { disErr <- ss.Disable(25 * time.Millisecond) }()
	op, _, _ := cli.readMsg()
	if op != seatServerDisableSeat {
		t.Fatalf("got %#x, want SERVER_DISABLE_SEAT", op)
	}
	// Ack immediately, then hold inside dropMaster past the 25 ms timer so Disable's timer fires
	// while handleDisableSeatAck is finishing.
	cli.send(seatClientDisableSeat, nil)
	<-dropEntered
	time.Sleep(40 * time.Millisecond)
	close(dropGate)

	op, _, _ = cli.readMsg()
	if op != seatServerSeatDisabled {
		t.Fatalf("after ack: got %#x, want SERVER_SEAT_DISABLED", op)
	}
	if err := <-disErr; err != nil {
		t.Fatalf("Disable() = %v, want nil when ack won the race", err)
	}

	// Scenario B: if writing SERVER_SEAT_DISABLED fails (client drops right after sending
	// CLIENT_DISABLE_SEAT), ss.disabled must NOT stay stuck true: a restarted compositor connecting
	// to seat.sock must still receive SERVER_ENABLE_SEAT.
	dir := t.TempDir()
	dev2 := &fakeSeatDev{}
	ops2 := dev2.ops(t)
	dropGate2 := make(chan struct{})
	dropEntered2 := make(chan struct{})
	origDrop2 := ops2.dropMaster
	var onceDrop2 sync.Once
	ops2.dropMaster = func(fd int) error {
		onceDrop2.Do(func() {
			close(dropEntered2)
			<-dropGate2
		})
		return origDrop2(fd)
	}
	uid := uint32(os.Getuid())
	ss2, sockPath, err := newSeatServer("browser", dir, "/dev/dri/card0", uid,
		func(string, int) error { return nil },
		func(net.Conn) (uint32, error) { return uid, nil },
		func(uint32) bool { return true },
		ops2)
	if err != nil {
		t.Fatalf("newSeatServer: %v", err)
	}
	t.Cleanup(ss2.Close)

	uc1, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		t.Fatalf("dial 1: %v", err)
	}
	c1 := &fakeSeatClient{t: t, conn: uc1}
	c1.send(seatClientOpenSeat, nil)
	_, _, _ = c1.readMsg()
	_, _, _ = c1.readMsg()
	c1.sendOpenDevice("/dev/dri/card0")
	_, _, fds = c1.readMsg()
	for _, fd := range fds {
		_ = syscall.Close(fd)
	}

	disErr2 := make(chan error, 1)
	go func() { disErr2 <- ss2.Disable(500 * time.Millisecond) }()
	_, _, _ = c1.readMsg() // SERVER_DISABLE_SEAT
	c1.send(seatClientDisableSeat, nil)
	<-dropEntered2
	// Close the client socket before SERVER_SEAT_DISABLED can be written.
	_ = uc1.Close()
	close(dropGate2)
	if err := <-disErr2; err == nil {
		t.Fatal("Disable succeeded despite broken client socket on SERVER_SEAT_DISABLED")
	}

	// Wait briefly for cleanupClient to finish before the restarted compositor connects.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		ss2.mu.Lock()
		empty := ss2.client == nil
		ss2.mu.Unlock()
		if empty {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	uc2, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		t.Fatalf("dial 2: %v", err)
	}
	defer uc2.Close()
	c2 := &fakeSeatClient{t: t, conn: uc2}
	c2.send(seatClientOpenSeat, nil)
	op, _, _ = c2.readMsg()
	if op != seatServerSeatOpened {
		t.Fatalf("restarted compositor open reply = %#x, want SERVER_SEAT_OPENED", op)
	}
	op, _, _ = c2.readMsg()
	if op != seatServerEnableSeat {
		t.Fatalf("restarted compositor did not receive SERVER_ENABLE_SEAT (got %#x); ss.disabled stuck true", op)
	}
}

func TestSeatEnableRollsBackOnSetMasterFailure(t *testing.T) {
	srvConn, cliConn := newUnixSocketpair(t)
	t.Cleanup(func() { _ = cliConn.Close() })

	dev := &fakeSeatDev{}
	ops := dev.ops(t)
	var failMu sync.Mutex
	failSet := false
	origSet := ops.setMaster
	ops.setMaster = func(fd int) error {
		failMu.Lock()
		shouldFail := failSet
		failMu.Unlock()
		if shouldFail {
			return syscall.EACCES
		}
		return origSet(fd)
	}
	ss := newSeatServerFromConn("/dev/dri/card0", srvConn, ops)
	t.Cleanup(ss.Close)

	cli := &fakeSeatClient{t: t, conn: cliConn}
	cli.send(seatClientOpenSeat, nil)
	_, _, _ = cli.readMsg() // seat_opened
	_, _, _ = cli.readMsg() // enable_seat
	cli.sendOpenDevice("/dev/dri/card0")
	_, _, fds := cli.readMsg()
	for _, fd := range fds {
		_ = syscall.Close(fd)
	}

	// Disable cleanly.
	disErr := make(chan error, 1)
	go func() { disErr <- ss.Disable(500 * time.Millisecond) }()
	_, _, _ = cli.readMsg() // SERVER_DISABLE_SEAT
	cli.send(seatClientDisableSeat, nil)
	_, _, _ = cli.readMsg() // SERVER_SEAT_DISABLED
	if err := <-disErr; err != nil {
		t.Fatalf("Disable: %v", err)
	}

	// Enable with setMaster failing: must return error, NOT send SERVER_ENABLE_SEAT, and keep
	// ss.disabled true so a retry works once DRM master is free.
	failMu.Lock()
	failSet = true
	failMu.Unlock()
	if err := ss.Enable(); err == nil {
		t.Fatal("Enable succeeded despite setMaster failure")
	}
	_ = cliConn.SetReadDeadline(time.Now().Add(40 * time.Millisecond))
	var b [1]byte
	if n, err := cliConn.Read(b[:]); err == nil || n > 0 {
		t.Fatalf("Enable sent %d bytes despite setMaster failure", n)
	}
	ss.mu.Lock()
	stillDisabled := ss.disabled
	ss.mu.Unlock()
	if !stillDisabled {
		t.Fatal("ss.disabled became false after setMaster failure")
	}

	// Retry Enable once setMaster succeeds -> compositor receives SERVER_ENABLE_SEAT.
	failMu.Lock()
	failSet = false
	failMu.Unlock()
	if err := ss.Enable(); err != nil {
		t.Fatalf("retry Enable: %v", err)
	}
	op, _, _ := cli.readMsg()
	if op != seatServerEnableSeat {
		t.Fatalf("retry Enable msg = %#x, want SERVER_ENABLE_SEAT", op)
	}
}

func TestSeatOpenSeatWireOrderVsDisable(t *testing.T) {
	// Disable racing against handleOpenSeat must never inject SERVER_DISABLE_SEAT before
	// SERVER_SEAT_OPENED or between SERVER_SEAT_OPENED and SERVER_ENABLE_SEAT.
	for range 8 {
		srvConn, cliConn := newUnixSocketpair(t)
		dev := &fakeSeatDev{}
		ss := newSeatServerFromConn("/dev/dri/card0", srvConn, dev.ops(t))
		cli := &fakeSeatClient{t: t, conn: cliConn}

		done := make(chan struct{})
		go func() {
			defer close(done)
			for range 20 {
				if err := ss.Disable(5 * time.Millisecond); err == nil {
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
		cli.send(seatClientOpenSeat, nil)
		op1, _, _ := cli.readMsg()
		op2, _, _ := cli.readMsg()
		if op1 != seatServerSeatOpened || op2 != seatServerEnableSeat {
			_ = cliConn.Close()
			ss.Close()
			<-done
			t.Fatalf("open_seat wire order = (%#x, %#x), want (SEAT_OPENED, ENABLE_SEAT)", op1, op2)
		}
		_ = cliConn.Close()
		ss.Close()
		<-done
	}
}

func TestSeatConnectionCapAndCloseDrainsIdleAndHalfFrameConns(t *testing.T) {
	dir := t.TempDir()
	dev := &fakeSeatDev{}
	uid := uint32(os.Getuid())
	ss, sockPath, err := newSeatServer("browser", dir, "/dev/dri/card0", uid,
		func(string, int) error { return nil },
		func(net.Conn) (uint32, error) { return uid, nil },
		func(uint32) bool { return true },
		dev.ops(t))
	if err != nil {
		t.Fatalf("newSeatServer: %v", err)
	}

	// Open seatMaxConns connections in various states:
	// 1) never sends CLIENT_OPEN_SEAT
	// 2) opens seat then closes seat without closing socket
	// 3) sends a 4-byte header with body size > 0 and stalls mid-frame
	// 4) opens seat normally
	var conns []*net.UnixConn
	for i := range seatMaxConns {
		uc, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		conns = append(conns, uc)
	}
	defer func() {
		for _, uc := range conns {
			_ = uc.Close()
		}
	}()

	// conn 1: open then close seat, keep socket open.
	c1 := &fakeSeatClient{t: t, conn: conns[1]}
	c1.send(seatClientOpenSeat, nil)
	_, _, _ = c1.readMsg()
	_, _, _ = c1.readMsg()
	c1.send(seatClientCloseSeat, nil)
	_, _, _ = c1.readMsg()

	// conn 2: send header claiming 20-byte body and never send the body.
	var halfHdr [4]byte
	binary.LittleEndian.PutUint16(halfHdr[0:2], seatClientOpenDevice)
	binary.LittleEndian.PutUint16(halfHdr[2:4], 20)
	_, _ = conns[2].Write(halfHdr[:])

	// conn 3: open seat and hold it.
	c3 := &fakeSeatClient{t: t, conn: conns[3]}
	c3.send(seatClientOpenSeat, nil)
	_, _, _ = c3.readMsg()
	_, _, _ = c3.readMsg()

	// Wait until all seatMaxConns are registered in ss.conns.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		ss.mu.Lock()
		n := len(ss.conns)
		ss.mu.Unlock()
		if n == seatMaxConns {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Extra connection past seatMaxConns is closed immediately by acceptLoop.
	extra, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		t.Fatalf("dial extra: %v", err)
	}
	_ = extra.SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	if _, err := extra.Read(b[:]); err == nil {
		_ = extra.Close()
		t.Fatal("seat.sock admitted connection past seatMaxConns")
	}
	_ = extra.Close()

	// Close() must close ALL tracked connections (idle, closed-seat, stalled half-frame, active)
	// and wait for every serveConn goroutine to exit cleanly.
	closeDone := make(chan struct{})
	go func() {
		ss.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("seatServer.Close() hung waiting on idle/half-frame connections")
	}
	for i, uc := range conns {
		_ = uc.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		if _, err := uc.Read(b[:]); err == nil {
			t.Fatalf("conn %d still open after seatServer.Close()", i)
		}
	}
}

func TestSeatOpenDeviceNoRootPathOracle(t *testing.T) {
	srvConn, cliConn := newUnixSocketpair(t)
	t.Cleanup(func() { _ = cliConn.Close() })

	dev := &fakeSeatDev{}
	ops := dev.ops(t)
	var resolved []string
	var mu sync.Mutex
	ops.resolvePath = func(p string) (string, error) {
		mu.Lock()
		resolved = append(resolved, p)
		mu.Unlock()
		switch p {
		case "/dev/dri/card0":
			return "/dev/dri/card0", nil
		case "/dev/dri/missing":
			return "", syscall.ENOENT
		case "/dev/dri/notdir/x":
			return "", syscall.ENOTDIR
		default:
			return p, nil
		}
	}
	ss := newSeatServerFromConn("/dev/dri/card0", srvConn, ops)
	t.Cleanup(ss.Close)

	cli := &fakeSeatClient{t: t, conn: cliConn}
	cli.send(seatClientOpenSeat, nil)
	_, _, _ = cli.readMsg()
	_, _, _ = cli.readMsg()

	// Clear initial allowedDevice resolution from newSeatServerFromConn.
	mu.Lock()
	resolved = nil
	mu.Unlock()

	for _, probe := range []string{
		"/root/secret",
		"/data/misc/techo5/state.json",
		"/dev/dri/../etc/passwd",
		"/dev/dri/missing",
		"/dev/dri/notdir/x",
	} {
		cli.sendOpenDevice(probe)
		op, body, fds := cli.readMsg()
		if op != seatServerError || len(body) != 4 || len(fds) != 0 {
			t.Fatalf("probe %q: op=%#x body=%x fds=%v", probe, op, body, fds)
		}
		if code := int32(binary.LittleEndian.Uint32(body)); code != int32(syscall.EACCES) {
			t.Fatalf("probe %q: errno = %d, want uniform EACCES (%d)", probe, code, syscall.EACCES)
		}
	}

	mu.Lock()
	gotResolved := slices.Clone(resolved)
	mu.Unlock()
	// Paths outside /dev/dri/ must never even reach resolvePath as root.
	wantResolved := []string{"/dev/dri/missing", "/dev/dri/notdir/x"}
	if !slices.Equal(gotResolved, wantResolved) {
		t.Fatalf("resolvePath called for %v, want only %v", gotResolved, wantResolved)
	}
}

func TestSeatDisableDisconnectRightAfterAckDoesNotStickDisabled(t *testing.T) {
	dir := t.TempDir()
	dev := &fakeSeatDev{}
	ss, sockPath, err := newSeatServer("browser", dir, "/dev/dri/card0", 30001,
		func(string, int) error { return nil },
		func(net.Conn) (uint32, error) { return 30001, nil },
		nil, dev.ops(t))
	if err != nil {
		t.Fatalf("newSeatServer: %v", err)
	}
	t.Cleanup(ss.Close)

	// Repeat across many iterations so Go's select in Disable() exercises both ready-ack and
	// ready-gone branches when the compositor disconnects right after acknowledging disable.
	for i := range 50 {
		uc, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
		if err != nil {
			t.Fatalf("iter %d dial: %v", i, err)
		}
		cli := &fakeSeatClient{t: t, conn: uc}
		cli.send(seatClientOpenSeat, nil)
		if op, _, _ := cli.readMsg(); op != seatServerSeatOpened {
			t.Fatalf("iter %d open op = %#x, want SEAT_OPENED", i, op)
		}
		if op, _, _ := cli.readMsg(); op != seatServerEnableSeat {
			t.Fatalf("iter %d enable op = %#x, want ENABLE_SEAT (ss.disabled stuck true?)", i, op)
		}

		// Wait until serveConn finishes transitioning c.state to seatClientActive.
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			ss.mu.Lock()
			ready := ss.client != nil && ss.client.state == seatClientActive
			ss.mu.Unlock()
			if ready {
				break
			}
			time.Sleep(time.Millisecond)
		}

		cliDone := make(chan struct{})
		go func() {
			defer close(cliDone)
			op, _, _ := cli.readMsg()
			if op != seatServerDisableSeat {
				return
			}
			cli.send(seatClientDisableSeat, nil)
			if i%2 == 0 {
				_, _, _ = cli.readMsg() // read SERVER_SEAT_DISABLED then immediately disconnect
			}
			_ = uc.Close()
		}()

		err = ss.Disable(time.Second)
		<-cliDone
		if err == nil {
			// Mirror videoStreamShow: only call Enable when Disable succeeded. Write to the just-
			// closed peer may return EPIPE, which still clears ss.disabled and drops the dead conn.
			_ = ss.Enable()
		}

		// Wait for cleanupClient to clear ss.client before reconnecting.
		deadline = time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			ss.mu.Lock()
			gone := ss.client == nil
			stuck := ss.disabled
			ss.mu.Unlock()
			if gone {
				if stuck {
					t.Fatalf("iter %d ss.disabled left stuck true after Disable err=%v", i, err)
				}
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// A client that stops reading and fills its socket with pings is cut off within seatWriteWithin, so
// Disable does not wait on it for long.
func TestSeatClientThatStopsReadingIsCutOff(t *testing.T) {
	srvConn, cliConn := newUnixSocketpair(t)
	t.Cleanup(func() { _ = cliConn.Close() })
	dev := &fakeSeatDev{}
	ss := newSeatServerFromConn("/dev/dri/card0", srvConn, dev.ops(t))
	t.Cleanup(ss.Close)
	cli := &fakeSeatClient{t: t, conn: cliConn}
	cli.send(seatClientOpenSeat, nil)
	_, _, _ = cli.readMsg() // seat_opened
	_, _, _ = cli.readMsg() // enable_seat

	// Pings, never reading a pong, until the server stops taking them.
	go func() {
		ping := make([]byte, 4)
		binary.LittleEndian.PutUint16(ping[0:2], seatClientPing)
		_ = cliConn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		for {
			if _, err := cliConn.Write(ping); err != nil {
				return
			}
		}
	}()
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	_ = ss.Disable(50 * time.Millisecond)
	if d := time.Since(start); d > 2*seatWriteWithin+time.Second {
		t.Fatalf("Disable waited %v on a client that does not read", d)
	}
}

// A seat socket that cannot be made leaves the panel leased without seat_socket, for an add-on that
// needs no compositor or video.stream (video.stream.open already refuses a lease without one).
func TestPanelLeasedWithoutSeatSocketWhenItCannotBeMade(t *testing.T) {
	r := newRig(t, everything)
	r.s.seatOps = (&fakeSeatDev{}).ops(t)
	chown := r.s.Chown
	r.s.Chown = func(path string, uid int) error {
		if filepath.Base(path) == SeatSocketName {
			return errors.New("chown refused")
		}
		if chown != nil {
			return chown(path, uid)
		}
		return nil
	}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(&fakePanel{})

	c := r.dial()
	ch := c.WatchPanel()
	r.s.Asked("meals")
	lease, err := c.PanelTake(ctx(t))
	if err != nil {
		t.Fatalf("PanelTake without a seat socket: %v", err)
	}
	<-ch // active: true
	if lease.SeatSocket != "" || lease.AudioSocket == "" {
		t.Fatalf("lease seat_socket %q audio_socket %q, want no seat socket and the audio one", lease.SeatSocket, lease.AudioSocket)
	}
	if err := c.PanelRelease(ctx(t)); err != nil {
		t.Fatalf("PanelRelease: %v", err)
	}
	<-ch // active: false
}
