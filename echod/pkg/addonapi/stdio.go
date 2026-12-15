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
// a pipe, a wasm module's standard input and output — wrapped as a net.Conn with no deadlines.
func NewRW(ctx context.Context, rw io.ReadWriter) (*Client, error) {
	return newClient(ctx, PipeConn(rw))
}

// Stdio is the process's own standard input and output as one stream: what an add-on started with
// TECHO5_ADDON_STDIO=1 talks the API over. Closing it closes both, so the daemon sees the add-on
// hang up at once rather than when the process is gone.
func Stdio() io.ReadWriter { return stdioRW{os.Stdin, os.Stdout} }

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
// net.Conn, so the client and the server ride it unchanged. A read cannot be timed out: it ends when
// the other end closes, whatever the clock says, and SetReadDeadline notes the deadline and does
// nothing else. A write gets a real one: a module that stops reading must not leave the writer
// waiting for good, where a socket's write deadline would have dropped it. A write that waits past
// its deadline returns os.ErrDeadlineExceeded and leaves the write in place — closing the stream,
// as both ends do when a write fails, is what ends it. Close closes rw when it can be closed.
func PipeConn(rw io.ReadWriter) net.Conn {
	return &pipeConn{rw: rw}
}

// pipeConn is a net.Conn over any stream: reads ride the stream's own clock, and each write carries
// the write deadline last set.
type pipeConn struct {
	rw io.ReadWriter

	mu      sync.Mutex
	writeAt time.Time // the deadline the next write carries; zero for none
}

func (c *pipeConn) Read(b []byte) (int, error) { return c.rw.Read(b) }

// Write sends b, ending with os.ErrDeadlineExceeded if its deadline passes before the stream takes
// the bytes.
func (c *pipeConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	at := c.writeAt
	c.mu.Unlock()
	if at.IsZero() {
		return c.rw.Write(b)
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
		n, err := c.rw.Write(b)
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

func (c *pipeConn) Close() error {
	if cl, ok := c.rw.(io.Closer); ok {
		return cl.Close()
	}
	return nil
}

func (c *pipeConn) LocalAddr() net.Addr  { return pipeAddr{} }
func (c *pipeConn) RemoteAddr() net.Addr { return pipeAddr{} }

// SetDeadline sets the write deadline: a read on a stream ends when the other end closes, not when
// the clock says.
func (c *pipeConn) SetDeadline(t time.Time) error     { return c.SetWriteDeadline(t) }
func (c *pipeConn) SetReadDeadline(t time.Time) error { return nil }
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
