package serve

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// ErrStreamCaps is a grant for ServePipe that asks for something a stream cannot carry: a second
// socket made in the add-on's folder, or sound files read from a folder the grant never names — and
// a stream-served add-on has no folder: the socket or the WAV would sit in the daemon's working
// directory instead, under whatever name the grant gives it.
var ErrStreamCaps = errors.New("serve: a capability of this grant needs a folder a stream-served add-on has none")

// capsNeedFolder are the capabilities whose paths join a second socket onto the add-on's folder —
// the panel's seat and audio sockets (panel.go), the video stream's (videostream.go), the mic's
// (mic.go), a live voice turn's (talk.go) and the library's (library.go) — so Open makes those listeners for. A stream carries the
// API frames and nothing else, so ServePipe refuses a grant that has one of these until the wasm
// host offers those paths.
var capsNeedFolder = []string{addonapi.CapPanel, addonapi.CapAudioPlay, addonapi.CapVideoStream, addonapi.CapMicListen, addonapi.CapTalk, addonapi.CapLibraryRead}

// streamGrantErr is what ServePipe answers a grant it cannot carry over a stream, or nil.
func streamGrantErr(g Grant) error {
	for _, c := range g.Caps {
		if slices.Contains(capsNeedFolder, c) {
			return fmt.Errorf("%w: %s", ErrStreamCaps, c)
		}
	}
	// A WAV among the grant's files is a sound it may play, and sound.play reads it from BinDir:
	// with no BinDir the name is relative, and the daemon would read whatever file wears that name
	// in its own working directory. A grant whose files ride no folder is refused like a socket
	// that would be made in one.
	if g.BinDir == "" {
		for _, f := range g.Files {
			if strings.HasSuffix(f, ".wav") {
				return fmt.Errorf("%w: sound file %s with no folder to read it from", ErrStreamCaps, f)
			}
		}
	}
	// Uploaded sounds are read from a folder the grant names; with none, there is nowhere to read them.
	if slices.Contains(g.Caps, addonapi.CapSoundUpload) && g.UploadsDir == "" {
		return fmt.Errorf("%w: %s with no folder for the sounds", ErrStreamCaps, addonapi.CapSoundUpload)
	}
	return nil
}

// ServePipe serves the API to one add-on over one stream instead of a socket: the Panel's wasm
// host bridges a module's standard input and output here, and the stream is served exactly as a
// socket connection is — the same framing, the same limits, the same check of every request
// against the grant. There is no socket to ask the kernel who is at the other end, and none is
// wanted: the add-on's identity is the grant itself, which the host chose when it started this
// very module, and a sandboxed module has no way to hand a stream to anyone else. The Linux path
// keeps its SO_PEERCRED check untouched. What admit asks of every socket connection — that the
// grant names an add-on and that its user is one that is installed and switched on — ServePipe
// asks of the grant at the door, since a stream is the one connection it will ever have.
//
// A grant that asks for a capability needing a socket or a folder of its own is refused before
// anything is registered: see ErrStreamCaps. A refusal closes the stream and says why in the
// daemon's log: a module handed a grant that will never be served would otherwise block on its
// first write forever, showing as running with an empty log.
//
// The grant is registered as Open registers one, under the same lock of the id's: an add-on already
// open is closed first, and a socket start and a stream start of one id queue rather than race —
// the last to finish is the one serving and the other is closed rather than left serving a replaced
// grant — and the registration is taken away again when the stream ends,
// which is when the module exits: its host closes the pipes, the reader sees the end, and everything
// the connection held goes with it, as Close does. ServePipe blocks until then.
// The stream's Close must end it for later transfers, as NewRW asks of its own: a write that passes
// its deadline closes the stream to end the connection, and that close is the stream's to make.
func (s *Server) ServePipe(g Grant, rw io.ReadWriteCloser) error {
	reject := func(err error) error {
		slog.Warn("addonapi: a stream grant was refused", "id", g.ID, "uid", g.UID, "err", err)
		_ = rw.Close() // nothing will ever answer on this stream: end it, do not leave it waiting
		return err
	}
	if g.UID == 0 {
		return reject(ErrRoot)
	}
	if g.ID == "" {
		return reject(ErrNoID)
	}
	if s.Allowed != nil && !s.Allowed(g.UID) {
		return reject(ErrNotAllowed)
	}
	if err := streamGrantErr(g); err != nil {
		return reject(err)
	}
	l := s.idLock(g.ID)
	l.Lock()
	a := s.newAddon(g)
	s.mu.Lock()
	if s.addons == nil {
		s.addons = map[string]*addon{}
	}
	if g.Has(addonapi.CapScreenFace) { // the face's state as it is now, as Open gives it
		a.face.status = s.faceStatusForLocked(g.ID)
	}
	old := s.addons[g.ID]
	s.addons[g.ID] = a
	c := s.newConn(a, addonapi.PipeConn(rw))
	a.conns[c] = true
	s.mu.Unlock()
	s.closeAddon(old) // a start that registered before this one took the id
	l.Unlock()
	defer func() {
		// The id's lock again: the cleanup's socket and folder go cannot pass between another
		// start of the id and its registration, and the check below says, once and for all,
		// whether this stream is still the one serving.
		l.Lock()
		defer l.Unlock()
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
