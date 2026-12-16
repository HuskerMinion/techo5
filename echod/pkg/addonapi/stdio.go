package addonapi

import (
	"context"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// EnvStdio names the environment variable that tells an add-on its stream is its standard input and
// output rather than the socket named in TECHO5_ADDON_API. The Panel has no socket to name: its host
// runs the add-on as a wasm module inside echod and bridges the module's stdin and stdout to the
// API, carrying the very frames the socket carries (docs/addons-panel.md). Dial rides them when this
// is set to "1" and no socket was named; the frames do not change.
const EnvStdio = "TECHO5_ADDON_STDIO"

// NewRW says hello over rw and returns the Client riding it, exactly as Dial does over a socket:
// the same frames, the same strict reading, the same hello first. rw is any stream — the two ends of
// a pipe, a wasm module's standard input and output — wrapped as a net.Conn; its Close must end the
// stream for later transfers, as a pipe's and a socket's do, which is what makes a write deadline
// terminal: see PipeConn. On a blocking stream a close wakes no transfer already in progress: the
// frame a write timeout abandoned may still be delivered late, once the other end drains — by then
// the client has ended its own state and reads no answer to it.
func NewRW(ctx context.Context, rw io.ReadWriteCloser) (*Client, error) {
	return newClient(ctx, PipeConn(rw))
}

// Stdio is the process's own standard input and output as one stream: what an add-on started with
// TECHO5_ADDON_STDIO=1 talks the API over. Closing it closes both, so the daemon sees the add-on
// hang up at once rather than when the process is gone.
func Stdio() io.ReadWriteCloser { return stdioRW{os.Stdin, os.Stdout} }

type stdioRW struct {
	io.Reader
	io.Writer
}

func (s stdioRW) Close() error {
	for _, c := range []any{s.Reader, s.Writer} {
		if cl, ok := c.(io.Closer); ok {
			_ = cl.Close()
		}
	}
	return nil
}

// PipeConn wraps a stream that is not a socket — a pipe, a module's standard input and output — as a
// net.Conn, so the client and the server ride it unchanged. Each read and each write carries the
// deadline last set and ends with os.ErrDeadlineExceeded when it passes, as a socket's do: a module
// that stops reading, or stops mid-frame, must not leave its session open for good. A write timeout
// is terminal: the write left waiting still owns its frame, and a later write must not ride the
// stream beside it and land after it, so the timeout closes the stream before it returns — later
// writes fail on the close, and where the stream's close wakes what is blocked on it, the abandoned
// write ends there and then. A blocking pipe wakes nothing already in progress: its abandoned write
// may wait until the other end drains or goes away, and its frame can still land late — the client
// ends its own state at the timeout (see Client.Call) and the server drops the session as it
// already did, so a late frame reaches no one. A read that times out is abandoned and the close
// that follows a failed read, which both ends do the moment a transfer fails, is what ends it. The
// stream's Close must end it for later transfers, as a pipe's and a socket's do: that is what makes
// a timeout terminal, and what NewRW and ServePipe ask of their stream. Close closes rw.
func PipeConn(rw io.ReadWriteCloser) net.Conn {
	return &pipeConn{rw: rw}
}

// pipeConn is a net.Conn over any stream: each read and each write carries the deadline last set.
type pipeConn struct {
	rw io.ReadWriteCloser

	// onWriteTimeout, when set, is called as a write deadline passes, before the stream closes:
	// the close can wake a read already in progress, and whoever rides the conn must have ended
	// its own state before that happens. Set once before any transfer rides it: see newClient.
	onWriteTimeout func()

	mu      sync.Mutex
	readAt  time.Time // the deadline the next read carries; zero for none
	writeAt time.Time // the deadline the next write carries; zero for none
}

// Read takes bytes, ending with os.ErrDeadlineExceeded if its deadline passes before the stream
// gives any. A read that times out is abandoned: its bytes, whenever they come, are taken by the
// read left waiting and seen by no one — the close that follows a failed read is what ends it.
func (c *pipeConn) Read(b []byte) (int, error) {
	c.mu.Lock()
	at := c.readAt
	c.mu.Unlock()
	if at.IsZero() {
		return c.rw.Read(b)
	}
	left := time.Until(at)
	if left <= 0 {
		return 0, os.ErrDeadlineExceeded
	}
	type outcome struct {
		n   int
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		n, err := c.rw.Read(b)
		done <- outcome{n, err}
	}()
	timer := time.NewTimer(left)
	defer timer.Stop()
	select {
	case o := <-done:
		return o.n, o.err
	case <-timer.C:
		return 0, os.ErrDeadlineExceeded
	}
}

// Write sends b. If its deadline passes before the stream takes the bytes, the timeout is terminal:
// the stream is closed before Write returns, so the write left waiting unblocks and its frame can
// never land beside a later one.
func (c *pipeConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	at := c.writeAt
	c.mu.Unlock()
	if at.IsZero() {
		return c.rw.Write(b)
	}
	left := time.Until(at)
	if left <= 0 {
		if c.onWriteTimeout != nil {
			c.onWriteTimeout()
		}
		_ = c.rw.Close()
		return 0, os.ErrDeadlineExceeded
	}
	type outcome struct {
		n   int
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		n, err := c.rw.Write(b)
		done <- outcome{n, err}
	}()
	timer := time.NewTimer(left)
	defer timer.Stop()
	select {
	case o := <-done:
		return o.n, o.err
	case <-timer.C:
		// The abandoned write still owns the frame: no later write may ride the stream beside it
		// and land after it, so the stream ends here, before this returns and the next write is
		// allowed — the close ends the connection on both ends, each failing its next transfer
		// the way a closed socket's does. A client riding this conn ends its own state first:
		// the close can wake a read already in progress, and what that read loop wakes to find
		// must already be ErrClosed. On a blocking stream the abandoned write may wait on the
		// pipe all the same until the other end drains; nothing waits on that frame either way.
		if c.onWriteTimeout != nil {
			c.onWriteTimeout()
		}
		_ = c.rw.Close()
		return 0, os.ErrDeadlineExceeded
	}
}

func (c *pipeConn) Close() error { return c.rw.Close() }

func (c *pipeConn) LocalAddr() net.Addr  { return pipeAddr{} }
func (c *pipeConn) RemoteAddr() net.Addr { return pipeAddr{} }

// SetDeadline sets both, as a socket's does: a stream's reads and writes each carry the deadline
// last set.
func (c *pipeConn) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}
func (c *pipeConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readAt = t
	c.mu.Unlock()
	return nil
}
func (c *pipeConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeAt = t
	c.mu.Unlock()
	return nil
}

// pipeAddr is the "address" of a stream with none: a name, and nothing to dial it by.
type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "stdio" }
