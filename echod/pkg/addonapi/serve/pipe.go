package serve

import (
	"io"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// ServePipe serves the API to one add-on over one stream instead of a socket: the Panel's wasm
// host bridges a module's standard input and output here, and the stream is served exactly as a
// socket connection is — the same framing, the same limits, the same check of every request
// against the grant. There is no socket to ask the kernel who is at the other end, and none is
// wanted: the add-on's identity is the grant itself, which the host chose when it started this
// very module, and a sandboxed module has no way to hand a stream to anyone else. The Linux path
// keeps its SO_PEERCRED check untouched.
//
// The grant is registered as Open registers one — an add-on already open is closed first — and
// taken away again when the stream ends, which is when the module exits: its host closes the
// pipes, the reader sees the end, and everything the connection held goes with it, as Close does.
// ServePipe blocks until then.
func (s *Server) ServePipe(g Grant, rw io.ReadWriter) error {
	if g.UID == 0 {
		return ErrRoot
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
