package serve

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// SeatSocketName is the Unix stream socket in an add-on's folder that speaks the seatd wire
// protocol while the add-on holds a DRM panel lease, so its Wayland compositor (such as cage with
// LIBSEAT_BACKEND=seatd SEATD_SOCK=<path>) receives its DRM card fd from echod and participates in
// disable/enable seat handshakes without needing root or DRM master privileges of its own.
const SeatSocketName = "seat.sock"

// seatd 0.9.3 wire protocol constants (include/protocol.h).
const (
	seatName       = "seat0"
	seatMaxPathLen = 256
	seatMaxDevices = 128
	seatMaxConns   = 4

	seatClientOpenSeat      uint16 = 1
	seatClientCloseSeat     uint16 = 2
	seatClientOpenDevice    uint16 = 3
	seatClientCloseDevice   uint16 = 4
	seatClientDisableSeat   uint16 = 5
	seatClientSwitchSession uint16 = 6
	seatClientPing          uint16 = 7

	seatServerEventBase       uint16 = 1 << 15
	seatServerSeatOpened      uint16 = seatServerEventBase + 1
	seatServerSeatClosed      uint16 = seatServerEventBase + 2
	seatServerDeviceOpened    uint16 = seatServerEventBase + 3
	seatServerDeviceClosed    uint16 = seatServerEventBase + 4
	seatServerDisableSeat     uint16 = seatServerEventBase + 5
	seatServerEnableSeat      uint16 = seatServerEventBase + 6
	seatServerPong            uint16 = seatServerEventBase + 7
	seatServerSessionSwitched uint16 = seatServerEventBase + 8
	seatServerSeatDisabled    uint16 = seatServerEventBase + 9
	seatServerError           uint16 = seatServerEventBase + 0x7FFF
)

// seatDisableTimeout is how long echod waits for the compositor to acknowledge SERVER_DISABLE_SEAT
// before refusing to take the screen for hardware video so the add-on can fall back cleanly.
var seatDisableTimeout = 500 * time.Millisecond

// seatWriteWithin bounds each write to a seat client: one that stops reading (a compositor stuck, or
// an add-on filling its socket with pings) is cut off within it, so Disable and Enable never wait on
// it for long.
const seatWriteWithin = time.Second

// seatIdleTimeout bounds how long a connection that does not hold the open seat (never sent
// CLIENT_OPEN_SEAT, received EBUSY, or already sent CLIENT_CLOSE_SEAT) may stay open idle.
var seatIdleTimeout = 5 * time.Second

type seatDeviceOps struct {
	resolvePath func(path string) (string, error)
	openDevice  func(path string) (int, error)
	setMaster   func(fd int) error
	dropMaster  func(fd int) error
	closeFD     func(fd int) error
}

type seatClientState int

const (
	seatClientNew seatClientState = iota
	seatClientOpening
	seatClientActive
	seatClientPendingDisable
	seatClientDisabling
	seatClientDisabled
	seatClientEnabling
	seatClientClosed
)

type seatDevice struct {
	id     int32
	path   string
	fd     int
	refCnt int
	active bool
}

type seatClient struct {
	conn       *net.UnixConn
	writeMu    sync.Mutex
	state      seatClientState
	devices    map[int32]*seatDevice
	nextDevID  int32
	disableAck chan error
	gone       chan struct{}
}

// seatServer serves the single-seat seatd protocol for one DRM panel lease.
type seatServer struct {
	ln            net.Listener
	path          string
	allowedDevice string
	addonID       string
	uid           uint32
	peerUID       func(net.Conn) (uint32, error)
	allowed       func(uint32) bool
	ops           seatDeviceOps

	mu       sync.Mutex
	closed   bool
	disabled bool
	client   *seatClient
	conns    map[*net.UnixConn]struct{}
	wg       sync.WaitGroup
}

func newSeatServer(addonID, dir, allowedDevice string, uid uint32,
	chownFn func(string, int) error,
	peerUIDFn func(net.Conn) (uint32, error),
	allowedFn func(uint32) bool,
	ops seatDeviceOps) (*seatServer, string, error) {
	if ops.resolvePath == nil {
		ops = defaultSeatDeviceOps()
	}
	canonical := filepath.Clean(allowedDevice)
	if resolved, err := ops.resolvePath(allowedDevice); err == nil {
		canonical = resolved
	}
	path := filepath.Join(dir, SeatSocketName)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, "", err
	}
	err = os.Chmod(path, 0o600)
	if err == nil {
		err = chownFn(path, int(uid))
	}
	if err != nil {
		_ = ln.Close()
		_ = os.Remove(path)
		return nil, "", err
	}
	ss := &seatServer{
		ln:            ln,
		path:          path,
		allowedDevice: canonical,
		addonID:       addonID,
		uid:           uid,
		peerUID:       peerUIDFn,
		allowed:       allowedFn,
		ops:           ops,
		conns:         map[*net.UnixConn]struct{}{},
	}
	go ss.acceptLoop(ln)
	return ss, path, nil
}

// newSeatServerFromConn creates a seatServer bound to one existing UnixConn (for socketpair tests).
func newSeatServerFromConn(allowedDevice string, conn *net.UnixConn, ops seatDeviceOps) *seatServer {
	if ops.resolvePath == nil {
		ops = defaultSeatDeviceOps()
	}
	canonical := filepath.Clean(allowedDevice)
	if resolved, err := ops.resolvePath(allowedDevice); err == nil {
		canonical = resolved
	}
	ss := &seatServer{
		allowedDevice: canonical,
		ops:           ops,
		conns:         map[*net.UnixConn]struct{}{conn: {}},
	}
	ss.wg.Add(1)
	go func() {
		defer ss.wg.Done()
		ss.serveConn(conn)
	}()
	return ss
}

func (ss *seatServer) acceptLoop(ln net.Listener) {
	for {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		uc, ok := nc.(*net.UnixConn)
		if !ok {
			_ = nc.Close()
			continue
		}
		ss.mu.Lock()
		if ss.closed || len(ss.conns) >= seatMaxConns {
			ss.mu.Unlock()
			_ = uc.Close()
			continue
		}
		ss.conns[uc] = struct{}{}
		ss.wg.Add(1)
		ss.mu.Unlock()
		go ss.admitAndServe(uc)
	}
}

func (ss *seatServer) admitAndServe(uc *net.UnixConn) {
	defer ss.wg.Done()
	if ss.peerUID != nil {
		uid, err := ss.peerUID(uc)
		if err != nil || uid == 0 || uid != ss.uid || (ss.allowed != nil && !ss.allowed(uid)) {
			ss.mu.Lock()
			delete(ss.conns, uc)
			ss.mu.Unlock()
			_ = uc.Close()
			return
		}
	}
	ss.serveConn(uc)
}

func (ss *seatServer) serveConn(uc *net.UnixConn) {
	c := &seatClient{
		conn:      uc,
		state:     seatClientNew,
		devices:   map[int32]*seatDevice{},
		nextDevID: 1,
		gone:      make(chan struct{}),
	}
	defer func() {
		ss.cleanupClient(c)
		_ = uc.Close()
		close(c.gone)
	}()

	for {
		// An active compositor holding the seat may stay quiet indefinitely between events, while
		// connections that have not opened the seat (or already closed it) are bounded so idle
		// clients cannot hold FDs open.
		ss.mu.Lock()
		holdsSeat := ss.client == c
		ss.mu.Unlock()
		if holdsSeat {
			_ = uc.SetReadDeadline(time.Time{})
		} else {
			_ = uc.SetReadDeadline(time.Now().Add(seatIdleTimeout))
		}
		opcode, size, err := seatReadHeader(uc)
		if err != nil {
			return
		}
		// Bound payload size to what any supported client message can carry so a bad client cannot
		// force large allocations.
		if size > 2+seatMaxPathLen {
			return
		}
		var body []byte
		if size > 0 {
			// Bound mid-frame reads so a stalled header cannot wedge the goroutine.
			_ = uc.SetReadDeadline(time.Now().Add(seatIdleTimeout))
			body = make([]byte, size)
			if _, err := io.ReadFull(uc, body); err != nil {
				return
			}
			_ = uc.SetReadDeadline(time.Time{})
		}
		if err := ss.handleOp(c, opcode, body); err != nil {
			return
		}
	}
}

func (ss *seatServer) cleanupClient(c *seatClient) {
	ss.mu.Lock()
	delete(ss.conns, c.conn)
	var devs []*seatDevice
	for _, dev := range c.devices {
		devs = append(devs, dev)
	}
	clear(c.devices)
	c.state = seatClientClosed
	if ss.client == c {
		ss.client = nil
	}
	ack := c.disableAck
	c.disableAck = nil
	ss.mu.Unlock()

	if ack != nil {
		select {
		case ack <- errors.New("seat client disconnected"):
		default:
		}
	}
	for _, dev := range devs {
		if dev.active {
			_ = ss.ops.dropMaster(dev.fd)
			dev.active = false
		}
		_ = ss.ops.closeFD(dev.fd)
	}
}

func (ss *seatServer) handleOp(c *seatClient, opcode uint16, body []byte) error {
	switch opcode {
	case seatClientOpenSeat:
		if len(body) != 0 {
			return errors.New("seat: invalid open_seat payload")
		}
		return ss.handleOpenSeat(c)

	case seatClientCloseSeat:
		if len(body) != 0 {
			return errors.New("seat: invalid close_seat payload")
		}
		return ss.handleCloseSeat(c)

	case seatClientOpenDevice:
		if len(body) < 2 {
			return errors.New("seat: invalid open_device payload")
		}
		pathLen := int(binary.LittleEndian.Uint16(body[0:2]))
		if pathLen != len(body)-2 || pathLen == 0 || pathLen > seatMaxPathLen {
			return errors.New("seat: invalid open_device path length")
		}
		rawPath := body[2:]
		if rawPath[pathLen-1] != 0 || bytes.IndexByte(rawPath[:pathLen-1], 0) != -1 {
			return errors.New("seat: device path not NUL-terminated")
		}
		return ss.handleOpenDevice(c, string(rawPath[:pathLen-1]))

	case seatClientCloseDevice:
		if len(body) != 4 {
			return errors.New("seat: invalid close_device payload")
		}
		devID := int32(binary.LittleEndian.Uint32(body[0:4]))
		return ss.handleCloseDevice(c, devID)

	case seatClientDisableSeat:
		if len(body) != 0 {
			return errors.New("seat: invalid disable_seat payload")
		}
		return ss.handleDisableSeatAck(c)

	case seatClientSwitchSession:
		if len(body) != 4 {
			return errors.New("seat: invalid switch_session payload")
		}
		ss.mu.Lock()
		attached := ss.client == c
		ss.mu.Unlock()
		if !attached {
			return errors.New("seat: switch_session without open seat")
		}
		return seatWriteError(c, int32(syscall.ENOSYS))

	case seatClientPing:
		if len(body) != 0 {
			return errors.New("seat: invalid ping payload")
		}
		return seatWriteMsg(c, seatServerPong, nil, -1)

	default:
		return fmt.Errorf("seat: unknown opcode %d", opcode)
	}
}

func (ss *seatServer) handleOpenSeat(c *seatClient) error {
	ss.mu.Lock()
	if ss.closed {
		ss.mu.Unlock()
		return errors.New("seat: server closed")
	}
	if ss.client != nil {
		ss.mu.Unlock()
		return seatWriteError(c, int32(syscall.EBUSY))
	}
	// Hold the seat in seatClientOpening while writing SERVER_SEAT_OPENED and (when not disabled)
	// SERVER_ENABLE_SEAT so a concurrent Disable cannot write SERVER_DISABLE_SEAT ahead of them.
	ss.client = c
	c.state = seatClientOpening
	ss.mu.Unlock()

	// Encode SERVER_SEAT_OPENED: uint16 seat_name_len + NUL-terminated "seat0\x00".
	nameBytes := append([]byte(seatName), 0)
	payload := make([]byte, 2+len(nameBytes))
	binary.LittleEndian.PutUint16(payload[0:2], uint16(len(nameBytes)))
	copy(payload[2:], nameBytes)
	if err := seatWriteMsg(c, seatServerSeatOpened, payload, -1); err != nil {
		return err
	}

	ss.mu.Lock()
	if ss.closed || ss.client != c {
		ss.mu.Unlock()
		return errors.New("seat: server closed")
	}
	if ss.disabled {
		c.state = seatClientDisabled
		ss.mu.Unlock()
		return nil
	}
	ss.mu.Unlock()

	// Match reference seatd (client.c:handle_open_seat -> seat_open_client): emit
	// SERVER_ENABLE_SEAT right after SERVER_SEAT_OPENED so libseat invokes enable_seat.
	if err := seatWriteMsg(c, seatServerEnableSeat, nil, -1); err != nil {
		return err
	}
	ss.mu.Lock()
	if ss.closed || ss.client != c {
		ss.mu.Unlock()
		return errors.New("seat: server closed")
	}
	c.state = seatClientActive
	ss.mu.Unlock()
	return nil
}

func (ss *seatServer) handleCloseSeat(c *seatClient) error {
	ss.mu.Lock()
	if ss.client != c {
		ss.mu.Unlock()
		return errors.New("seat: close_seat without open seat")
	}
	var devs []*seatDevice
	for _, dev := range c.devices {
		devs = append(devs, dev)
	}
	clear(c.devices)
	c.state = seatClientClosed
	ss.client = nil
	ack := c.disableAck
	c.disableAck = nil
	ss.mu.Unlock()

	if ack != nil {
		select {
		case ack <- errors.New("seat closed by client"):
		default:
		}
	}
	for _, dev := range devs {
		if dev.active {
			_ = ss.ops.dropMaster(dev.fd)
			dev.active = false
		}
		_ = ss.ops.closeFD(dev.fd)
	}
	return seatWriteMsg(c, seatServerSeatClosed, nil, -1)
}

func (ss *seatServer) handleOpenDevice(c *seatClient, reqPath string) error {
	ss.mu.Lock()
	if ss.client != c {
		ss.mu.Unlock()
		return errors.New("seat: open_device without open seat")
	}
	if c.state != seatClientActive && c.state != seatClientEnabling {
		ss.mu.Unlock()
		return seatWriteError(c, int32(syscall.EPERM))
	}
	ss.mu.Unlock()

	// Pre-check /dev/dri/ before resolving symlinks as root, and refuse every mismatch or
	// resolution error uniformly with EACCES so an unprivileged add-on cannot probe root-only paths.
	cleaned := filepath.Clean(reqPath)
	if !strings.HasPrefix(cleaned, "/dev/dri/") {
		return seatWriteError(c, int32(syscall.EACCES))
	}
	canonical, err := ss.ops.resolvePath(cleaned)
	if err != nil || canonical != ss.allowedDevice {
		return seatWriteError(c, int32(syscall.EACCES))
	}

	ss.mu.Lock()
	if ss.client != c || (c.state != seatClientActive && c.state != seatClientEnabling) {
		ss.mu.Unlock()
		return seatWriteError(c, int32(syscall.EPERM))
	}
	for _, dev := range c.devices {
		if dev.path == canonical {
			dev.refCnt++
			id, fd := dev.id, dev.fd
			ss.mu.Unlock()
			return sendDeviceOpened(c, id, fd)
		}
	}
	if len(c.devices) >= seatMaxDevices {
		ss.mu.Unlock()
		return seatWriteError(c, int32(syscall.EMFILE))
	}
	ss.mu.Unlock()

	fd, err := ss.ops.openDevice(canonical)
	if err != nil {
		return seatWriteError(c, seatErrno(err))
	}
	if err := ss.ops.setMaster(fd); err != nil {
		// Match seatd/seat.c:392-394: log and continue, as opening a DRM card without an existing
		// master already grants master and the fd may still be usable.
		slog.Warn("seat: could not set DRM master on opened device", "addon", ss.addonID, "path", canonical, "err", err)
	}

	ss.mu.Lock()
	if ss.closed || ss.client != c || (c.state != seatClientActive && c.state != seatClientEnabling) {
		ss.mu.Unlock()
		_ = ss.ops.dropMaster(fd)
		_ = ss.ops.closeFD(fd)
		return seatWriteError(c, int32(syscall.EPERM))
	}
	id := c.nextDevID
	c.nextDevID++
	dev := &seatDevice{id: id, path: canonical, fd: fd, refCnt: 1, active: true}
	c.devices[id] = dev
	ss.mu.Unlock()

	if err := sendDeviceOpened(c, id, fd); err != nil {
		return err
	}
	return nil
}

func sendDeviceOpened(c *seatClient, id int32, fd int) error {
	var payload [4]byte
	binary.LittleEndian.PutUint32(payload[:], uint32(id))
	return seatWriteMsg(c, seatServerDeviceOpened, payload[:], fd)
}

func (ss *seatServer) handleCloseDevice(c *seatClient, devID int32) error {
	ss.mu.Lock()
	if ss.client != c {
		ss.mu.Unlock()
		return errors.New("seat: close_device without open seat")
	}
	dev, ok := c.devices[devID]
	if !ok {
		ss.mu.Unlock()
		return seatWriteError(c, int32(syscall.EBADF))
	}
	dev.refCnt--
	var closeDev *seatDevice
	if dev.refCnt <= 0 {
		delete(c.devices, devID)
		closeDev = dev
	}
	ss.mu.Unlock()

	if closeDev != nil {
		if closeDev.active {
			_ = ss.ops.dropMaster(closeDev.fd)
			closeDev.active = false
		}
		_ = ss.ops.closeFD(closeDev.fd)
	}
	return seatWriteMsg(c, seatServerDeviceClosed, nil, -1)
}

func (ss *seatServer) handleDisableSeatAck(c *seatClient) error {
	ss.mu.Lock()
	if ss.client != c {
		ss.mu.Unlock()
		return errors.New("seat: disable_seat without open seat")
	}
	if c.state != seatClientPendingDisable {
		ss.mu.Unlock()
		return seatWriteError(c, int32(syscall.EBUSY))
	}
	// The compositor has paused KMS commits and acknowledged disable; drop DRM master on all
	// retained device fds before confirming SERVER_SEAT_DISABLED and releasing the waiter.
	var dropErr error
	for _, dev := range c.devices {
		if dev.active {
			if err := ss.ops.dropMaster(dev.fd); err != nil {
				if dropErr == nil {
					dropErr = err
				}
			} else {
				dev.active = false
			}
		}
	}
	ack := c.disableAck
	c.disableAck = nil
	if dropErr != nil {
		// Re-grant master on any fd we already dropped so the client stays coherent.
		for _, dev := range c.devices {
			if !dev.active {
				if err := ss.ops.setMaster(dev.fd); err == nil {
					dev.active = true
				}
			}
		}
		c.state = seatClientActive
		ss.mu.Unlock()
		if ack != nil {
			select {
			case ack <- fmt.Errorf("drop DRM master: %w", dropErr):
			default:
			}
		}
		return seatWriteError(c, seatErrno(dropErr))
	}
	// Keep ss.disabled false until SERVER_SEAT_DISABLED is written: if the write fails and drops
	// the client, a restarted compositor must still be enabled on reconnect rather than stuck paused.
	c.state = seatClientDisabling
	ss.mu.Unlock()

	writeErr := seatWriteMsg(c, seatServerSeatDisabled, nil, -1)
	ss.mu.Lock()
	var resErr error
	if writeErr != nil {
		resErr = writeErr
	} else if ss.closed || ss.client != c {
		resErr = errors.New("seat: server closed")
	} else {
		c.state = seatClientDisabled
		ss.disabled = true
	}
	ss.mu.Unlock()

	if ack != nil {
		select {
		case ack <- resErr:
		default:
		}
	}
	return resErr
}

// Disable asks the compositor to pause KMS commits (SERVER_DISABLE_SEAT), waits up to timeout for
// CLIENT_DISABLE_SEAT, drops DRM master on the client's retained device fds, and replies
// SERVER_SEAT_DISABLED. Returns an error on timeout or if no active seat client is connected.
func (ss *seatServer) Disable(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = seatDisableTimeout
	}
	ss.mu.Lock()
	if ss.closed {
		ss.mu.Unlock()
		return errors.New("seat socket is closed")
	}
	if ss.disabled {
		ss.mu.Unlock()
		return nil
	}
	c := ss.client
	if c == nil || c.state != seatClientActive {
		ss.mu.Unlock()
		return errors.New("no active compositor on seat socket")
	}
	ack := make(chan error, 1)
	c.state = seatClientPendingDisable
	c.disableAck = ack
	gone := c.gone
	ss.mu.Unlock()

	if err := seatWriteMsg(c, seatServerDisableSeat, nil, -1); err != nil {
		ss.mu.Lock()
		if ss.client == c && c.state == seatClientPendingDisable {
			c.state = seatClientActive
			c.disableAck = nil
		}
		ss.mu.Unlock()
		return fmt.Errorf("sending disable-seat: %w", err)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-ack:
		return err
	case <-gone:
		// handleDisableSeatAck sends on ack before serveConn exits and closes gone; prefer a
		// ready ack so a disconnect right after SERVER_SEAT_DISABLED cannot return an error while
		// leaving ss.disabled stuck true.
		select {
		case err := <-ack:
			return err
		default:
		}
		ss.mu.Lock()
		if ss.client == nil {
			ss.disabled = false
		}
		ss.mu.Unlock()
		return errors.New("seat client disconnected before acknowledging disable")
	case <-timer.C:
		ss.mu.Lock()
		// Re-check ack in case it raced with the timer.
		select {
		case err := <-ack:
			ss.mu.Unlock()
			return err
		default:
		}
		reEnable := false
		waitAck := false
		if ss.client == c {
			switch c.state {
			case seatClientPendingDisable:
				c.state = seatClientEnabling
				c.disableAck = nil
				reEnable = true
			case seatClientDisabling, seatClientDisabled:
				// handleDisableSeatAck already dropped DRM master and is finishing the reply; wait
				// for its ack instead of reporting timeout with master dropped and cage paused.
				waitAck = true
			}
		}
		ss.mu.Unlock()
		if waitAck {
			select {
			case err := <-ack:
				return err
			case <-gone:
				select {
				case err := <-ack:
					return err
				default:
				}
				ss.mu.Lock()
				if ss.client == nil {
					ss.disabled = false
				}
				ss.mu.Unlock()
				return errors.New("seat client disconnected during disable")
			}
		}
		if reEnable {
			// Wake a slow compositor that may have acted on SERVER_DISABLE_SEAT right after our
			// deadline so it does not stay stuck paused; hold seatClientEnabling across the write
			// so a subsequent Disable cannot write ahead of this SERVER_ENABLE_SEAT.
			writeErr := seatWriteMsg(c, seatServerEnableSeat, nil, -1)
			ss.mu.Lock()
			if !ss.closed && ss.client == c && c.state == seatClientEnabling {
				c.state = seatClientActive
			}
			ss.mu.Unlock()
			if writeErr != nil {
				_ = c.conn.Close()
			}
		}
		return fmt.Errorf("compositor did not acknowledge disable-seat within %v", timeout)
	}
}

// Enable restores DRM master on the client's retained device fds and sends SERVER_ENABLE_SEAT.
// Caller must stop techo5-gpu (releasing DRM master) before calling Enable.
func (ss *seatServer) Enable() error {
	ss.mu.Lock()
	if ss.closed || !ss.disabled {
		ss.mu.Unlock()
		return nil
	}
	c := ss.client
	if c == nil || c.state != seatClientDisabled {
		ss.disabled = false
		ss.mu.Unlock()
		return nil
	}
	var activated []*seatDevice
	for _, dev := range c.devices {
		if !dev.active {
			if err := ss.ops.setMaster(dev.fd); err != nil {
				slog.Warn("seat: could not restore DRM master on device", "addon", ss.addonID, "path", dev.path, "err", err)
				// Roll back any fds activated so far and keep the seat disabled instead of waking
				// the compositor without DRM master (which would fail KMS commits with EACCES).
				for _, prev := range activated {
					_ = ss.ops.dropMaster(prev.fd)
					prev.active = false
				}
				ss.mu.Unlock()
				return fmt.Errorf("restore DRM master: %w", err)
			}
			dev.active = true
			activated = append(activated, dev)
		}
	}
	ss.disabled = false
	// Keep c in seatClientEnabling until SERVER_ENABLE_SEAT is written so a concurrent Disable
	// cannot race ahead of it on the wire.
	c.state = seatClientEnabling
	ss.mu.Unlock()

	if err := seatWriteMsg(c, seatServerEnableSeat, nil, -1); err != nil {
		// Close the broken socket so cleanupClient drops DRM master on the dead client's fds.
		_ = c.conn.Close()
		return err
	}
	ss.mu.Lock()
	if !ss.closed && ss.client == c && c.state == seatClientEnabling {
		c.state = seatClientActive
	}
	ss.mu.Unlock()
	return nil
}

// Close shuts down the seat socket, disconnects all clients, drops DRM master on active fds, closes
// all retained device fds, and removes seat.sock.
func (ss *seatServer) Close() {
	ss.mu.Lock()
	if ss.closed {
		ss.mu.Unlock()
		return
	}
	ss.closed = true
	ln := ss.ln
	ss.ln = nil
	path := ss.path
	conns := make([]*net.UnixConn, 0, len(ss.conns))
	for uc := range ss.conns {
		conns = append(conns, uc)
	}
	ss.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	if path != "" {
		_ = os.Remove(path)
	}
	for _, uc := range conns {
		_ = uc.Close()
	}
	ss.wg.Wait()
}

func seatReadHeader(r io.Reader) (opcode, size uint16, err error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, 0, err
	}
	return binary.LittleEndian.Uint16(hdr[0:2]), binary.LittleEndian.Uint16(hdr[2:4]), nil
}

func seatWriteError(c *seatClient, code int32) error {
	var payload [4]byte
	binary.LittleEndian.PutUint32(payload[:], uint32(code))
	return seatWriteMsg(c, seatServerError, payload[:], -1)
}

func seatWriteMsg(c *seatClient, opcode uint16, payload []byte, fd int) error {
	buf := make([]byte, 4+len(payload))
	binary.LittleEndian.PutUint16(buf[0:2], opcode)
	binary.LittleEndian.PutUint16(buf[2:4], uint16(len(payload)))
	copy(buf[4:], payload)

	var oob []byte
	if fd >= 0 {
		oob = seatUnixRights(fd)
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(seatWriteWithin))
	for len(buf) > 0 {
		n, _, err := c.conn.WriteMsgUnix(buf, oob, nil)
		if err != nil {
			// Perhaps cut off mid-message: nothing more can go on this connection.
			_ = c.conn.Close()
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		buf = buf[n:]
		oob = nil // ancillary data goes with the first write only
	}
	return nil
}
