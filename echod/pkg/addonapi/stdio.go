package addonapi

import (
	"context"
	"io"
	"net"
	"os"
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
// net.Conn, so the client and the server ride it unchanged. The deadlines it is given do nothing: a
// read on a pipe ends when the other end closes, and a write waits for whoever reads it rather than
// timing out on their clock. Close closes rw when it can be closed.
func PipeConn(rw io.ReadWriter) net.Conn {
	return &pipeConn{rw: rw}
}

// pipeConn is a net.Conn over any stream, with the deadlines noted and ignored.
type pipeConn struct {
	rw io.ReadWriter
}

func (c *pipeConn) Read(b []byte) (int, error)  { return c.rw.Read(b) }
func (c *pipeConn) Write(b []byte) (int, error) { return c.rw.Write(b) }

func (c *pipeConn) Close() error {
	if cl, ok := c.rw.(io.Closer); ok {
		return cl.Close()
	}
	return nil
}

func (c *pipeConn) LocalAddr() net.Addr                { return pipeAddr{} }
func (c *pipeConn) RemoteAddr() net.Addr               { return pipeAddr{} }
func (c *pipeConn) SetDeadline(t time.Time) error      { return nil }
func (c *pipeConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *pipeConn) SetWriteDeadline(t time.Time) error { return nil }

// pipeAddr is the "address" of a stream with none: a name, and nothing to dial it by.
type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "stdio" }
