package api

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hapeers"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// clients counts the connections open on the server now, for what wants to know whether anything it
// sends Home Assistant can arrive: an action called with no connection open goes nowhere, and says
// nothing (call). Counted where the connections are accepted, since the library keeps its own list to
// itself; one still shaking hands counts too, which is a moment, not a Home Assistant that is away.
type countListener struct {
	net.Listener
	n *atomic.Int32
}

func (l countListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.n.Add(1)
	return &countConn{Conn: c, n: l.n}, nil
}

// countConn takes itself off the count once, on whichever comes first: its first Close (the library
// may close a connection twice), or the first Read or Write that fails other than by running out of
// time. The library does not close every connection it is done with (one that hangs up while the
// adopting server looks at its hello is left as it is), and a scanner or a client gone without a word
// leaves a socket nobody closes until its next read fails; counted, any of those would keep an action
// called after it from ever being told it went unheard. A deadline that runs out is no such end: the
// connection is still there, and a read or a write after it can go on. Once, so the count goes down
// by one for each it went up by, and never below nothing.
type countConn struct {
	net.Conn
	n    *atomic.Int32
	once sync.Once

	// sent and saw: what has gone out on this connection, and the one time its address is passed to
	// hass.Saw. Only once a session's worth has gone (sawAfter): the entity list goes to a client that
	// has the key, while a host that only knocks, or fails the handshake, gets a few hundred bytes. So
	// the setup page's guess at Home Assistant's address is not any host on the network that connected.
	sent atomic.Int64
	saw  sync.Once

	// keyed is a link with a key of the device's own (keyedListener): once sawAfter has gone out on one,
	// the client has proven it holds the key, and its address is Home Assistant's until it goes
	// (lib/hapeers). peerMu guards ended and left: the write that proves it and the read that finds the
	// connection gone are on different goroutines.
	keyed  bool
	peerMu sync.Mutex
	ended  bool
	left   func()
}

// keyedListener marks the connections of a link served with a key of the device's own.
type keyedListener struct{ countListener }

func (l keyedListener) Accept() (net.Conn, error) {
	c, err := l.countListener.Accept()
	if cc, ok := c.(*countConn); ok {
		cc.keyed = true
	}
	return c, err
}

// sawAfter is how much a connection must have been sent before its address is taken as Home
// Assistant's: well over a hello and a handshake, well under any device's entity list. On a link with a
// key nothing past the handshake is sent before the client has sent something sealed with that key, and a
// failed handshake ends the connection, so on one this much sent is also proof of the key.
const sawAfter = 4 << 10

// sawAddr is hass.Saw unless a test listens.
var sawAddr = hass.Saw

// peers is hapeers.Default unless a test has its own.
var peers = hapeers.Default

func (c *countConn) gone() {
	c.once.Do(func() {
		c.n.Add(-1)
		c.peerMu.Lock()
		c.ended = true
		left := c.left
		c.peerMu.Unlock()
		if left != nil {
			left()
		}
	})
}

// proven is a client that has shown it is Home Assistant (sawAfter).
func (c *countConn) proven() {
	sawAddr(c.RemoteAddr()) // for the setup page to suggest Home Assistant's address
	if !c.keyed {
		return
	}
	c.peerMu.Lock()
	defer c.peerMu.Unlock()
	if !c.ended {
		c.left = peers.Joined(c.RemoteAddr())
	}
}

func (c *countConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil && !timedOut(err) {
		c.gone()
	}
	return n, err
}

func (c *countConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err != nil && !timedOut(err) {
		c.gone()
	}
	if c.sent.Add(int64(n)) >= sawAfter {
		c.saw.Do(c.proven)
	}
	return n, err
}

func (c *countConn) Close() error {
	c.gone()
	return c.Conn.Close()
}

// CloseWrite ends the sending side of the connection under it, for hintConn's Close to find through
// the count (plainhint.go); one that has no such side says so.
func (c *countConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errNoCloseWrite
}

var errNoCloseWrite = errors.New("api: the connection cannot end its sending side alone")

// timedOut is whether err is a deadline running out, which leaves the connection open.
func timedOut(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
