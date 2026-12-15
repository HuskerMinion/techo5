package serve

import (
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// ErrStreamCaps is a grant for ServePipe that asks for a capability a stream cannot carry: it needs
// a second socket made in the add-on's folder, and a stream-served add-on has no folder — the socket
// would be made in the daemon's working directory instead.
var ErrStreamCaps = errors.New("serve: a capability of this grant rides a socket of its own, which a stream-served add-on has none")

// capsNeedFolder are the capabilities whose paths join a second socket onto the add-on's folder —
// the panel's seat and audio sockets (panel.go), the video stream's (videostream.go), the mic's
// (mic.go) and the library's (library.go) — so Open makes those listeners for. A stream carries the
// API frames and nothing else, so ServePipe refuses a grant that has one of these until the wasm
// host offers those paths.
var capsNeedFolder = []string{addonapi.CapPanel, addonapi.CapAudioPlay, addonapi.CapVideoStream, addonapi.CapMicListen, addonapi.CapLibraryRead}

// streamGrantErr is what ServePipe answers a grant it cannot carry over a stream, or nil.
func streamGrantErr(g Grant) error {
	for _, c := range g.Caps {
		if slices.Contains(capsNeedFolder, c) {
			return fmt.Errorf("%w: %s", ErrStreamCaps, c)
		}
	}
	return nil
}

// ServePipe serves the API to one add-on over one stream instead of a socket: the Panel's wasm
// host bridges a module's standard input and output here, and the stream is served exactly as a
// socket connection is — the same framing, the same limits, the same check of every request
// against the grant. There is no socket to ask the kernel who is at the other end, and none is
// wanted: the add-on's identity is the grant itself, which the host chose when it started this
// very module, and a sandboxed module has no way to hand a stream to anyone else. The Linux path
// keeps its SO_PEERCRED check untouched.
//
// A grant that asks for a capability needing a socket or a folder of its own is refused before
// anything is registered: see ErrStreamCaps.
//
// The grant is registered as Open registers one — an add-on already open is closed first — and
// taken away again when the stream ends, which is when the module exits: its host closes the
// pipes, the reader sees the end, and everything the connection held goes with it, as Close does.
// ServePipe blocks until then.
func (s *Server) ServePipe(g Grant, rw io.ReadWriter) error {
	if g.UID == 0 {
		return ErrRoot
	}
	if err := streamGrantErr(g); err != nil {
		return err
	}
	s.Close(g.ID)
	a := s.newAddon(g)
	s.mu.Lock()
	if s.addons == nil {
		s.addons = map[string]*addon{}
	}
	s.addons[g.ID] = a
	c := s.newConn(a, addonapi.PipeConn(rw))
	a.conns[c] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		mine := s.addons[g.ID] == a
		if mine {
			delete(s.addons, g.ID)
		}
		s.mu.Unlock()
		if mine {
			s.closeAddon(a)
		}
	}()
	go c.writer()
	go c.worker()
	c.reader() // until the stream ends; it closes the connection on its way out
	return nil
}
