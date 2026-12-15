package serve

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Library is the device's side of libraries (library1): the folders the owner chose for each add-on's
// uses, and what is in them. The server checks the add-on's grant, its use ids and its paths' form
// (addonapi.LibraryPath) before it asks; the Library resolves a use to the owner's chosen folder and
// keeps every path inside it. Its methods are called outside the server's lock and may take a while
// (the network); ctx ends with the request or the connection.
type Library interface {
	// Status is each of the add-on's uses' state, in the order uses lists them.
	Status(id string, uses []addonapi.LibraryUse) []addonapi.LibraryStatus
	// List is up to max entries of a folder, from cursor, and the cursor for the rest ("" when done).
	List(ctx context.Context, id, use, path, cursor string, max int) ([]addonapi.LibraryEntry, string, error)
	// Stat is one file or folder.
	Stat(ctx context.Context, id, use, path string) (addonapi.LibraryEntry, error)
	// Open opens a file to read, kept in the cache first when keep is set. A kept file served from the
	// cache while the share does not answer is served as it is. List and Stat mark kept files (Kept).
	Open(ctx context.Context, id, use, path string, keep bool) (LibraryFile, error)
	// Forget lets a kept file go from the cache; a file not kept is not an error.
	Forget(id, use, path string) error
}

// LibraryViewer is a LibraryFile with a read-only path the add-on's user can open (library.open's
// Path), when it was kept and is served from the cache.
type LibraryViewer interface {
	ViewPath() string
}

// LibraryFolders is a Library that can name the folder the owner chose for an add-on's use, as an
// opaque string that changes when the choice does ("" when there is none). The server records it with
// each handle it opens and, when the add-on's libraries change, closes the handles of a use whose
// folder is no longer the one they were opened in.
type LibraryFolders interface {
	UseFolder(id, use string) string
}

// LibraryFile is an open file: read in ranges, from any goroutine, until Close.
type LibraryFile interface {
	io.ReaderAt
	Size() int64
	Close() error
}

// Errors a Library answers with, which the server passes on as the API's codes: a path that is not
// there (not_found), a folder the owner has not chosen or a share that does not answer (unavailable).
// Any other error is internal.
var (
	ErrLibraryNotFound    = addonapi.Errorf(addonapi.CodeNotFound, "there is no such file or folder")
	ErrLibraryNone        = addonapi.Errorf(addonapi.CodeUnavailable, "the owner has not chosen a folder for this use")
	ErrLibraryUnreachable = addonapi.Errorf(addonapi.CodeUnavailable, "the library's share does not answer")
)

// libraryState holds one add-on's data socket, active data connections, and open file handles,
// guarded by the server's mu. changed counts LibraryChanged calls, so an open that raced one checks
// its use again rather than keep a handle under a folder the owner has taken away.
type libraryState struct {
	ln      net.Listener
	conns   map[net.Conn]bool
	next    uint32
	handles map[uint32]libraryHandle
	changed uint64
}

// libraryHandle is an open file and the use (and that use's folder, from LibraryFolders) it was
// opened under.
type libraryHandle struct {
	f      LibraryFile
	use    string
	folder string
}

// SetLibrary gives the server the device's side of libraries; nil refuses library ops with
// unavailable.
func (s *Server) SetLibrary(l Library) {
	s.mu.Lock()
	s.library = l
	s.mu.Unlock()
}

func (s *Server) librarySink() Library {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.library
}

// LibraryChanged sends each connected session of id a library.state event for each use in its
// grant, carrying the Library's current Status. It first closes and forgets the add-on's open
// handles of every use the owner has taken away (state none) or pointed at another folder, so files
// opened there cannot be read on: later reads of those handles answer bad handle.
func (s *Server) LibraryChanged(id string) {
	// One at a time, reading the state inside: a slow earlier call cannot act on old answers after a
	// newer one has run (and revoke a handle opened under the newer folder).
	s.libChangeMu.Lock()
	defer s.libChangeMu.Unlock()
	s.mu.Lock()
	a := s.addons[id]
	lib := s.library
	var uses []addonapi.LibraryUse
	if a != nil {
		a.lib.changed++
		if a.grant.Has(addonapi.CapLibraryRead) {
			uses = slices.Clone(a.grant.Libraries)
		}
	}
	s.mu.Unlock()
	if lib == nil || len(uses) == 0 {
		return
	}
	statuses := lib.Status(id, uses)
	gone := map[string]bool{}
	folders := map[string]string{}
	lf, _ := lib.(LibraryFolders)
	for _, st := range statuses {
		if st.State == addonapi.LibraryNone {
			gone[st.Use] = true
		} else if lf != nil {
			folders[st.Use] = lf.UseFolder(id, st.Use)
		}
	}
	var revoked []LibraryFile
	s.mu.Lock()
	for h, lh := range a.lib.handles {
		folder, known := folders[lh.use]
		if gone[lh.use] || (known && folder != lh.folder) {
			delete(a.lib.handles, h)
			revoked = append(revoked, lh.f)
		}
	}
	s.mu.Unlock()
	for _, f := range revoked {
		_ = f.Close()
	}
	for _, st := range statuses {
		s.Emit(id, addonapi.EventLibraryState, st)
	}
}

func hasLibraryUse(uses []addonapi.LibraryUse, id string) bool {
	for _, u := range uses {
		if u.ID == id {
			return true
		}
	}
	return false
}

// connContext ends when either the add-on stops or c closes.
func connContext(c *conn) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(c.a.ctx)
	go func() {
		select {
		case <-c.gone:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// libraryOp answers library.status, library.list, library.stat, library.open and library.close.
func (s *Server) libraryOp(c *conn, req addonapi.Request) (any, error) {
	lib := s.librarySink()
	if lib == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no libraries for add-ons")
	}
	g := c.a.grant
	switch req.Op {
	case addonapi.OpLibraryStatus:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		uses := lib.Status(g.ID, slices.Clone(g.Libraries))
		if uses == nil {
			uses = []addonapi.LibraryStatus{}
		}
		return addonapi.LibraryStatuses{Uses: uses}, nil

	case addonapi.OpLibraryList:
		var l addonapi.LibraryListArgs
		if err := args(req, &l); err != nil {
			return nil, err
		}
		if !hasLibraryUse(g.Libraries, l.Use) {
			return nil, bad("the add-on declares no library use %q", l.Use)
		}
		if err := addonapi.ValidLibraryPath(l.Path); err != nil {
			return nil, err
		}
		ctx, cancel := connContext(c)
		defer cancel()
		entries, cursor, err := lib.List(ctx, g.ID, l.Use, l.Path, l.Cursor, addonapi.MaxLibraryList)
		if err != nil {
			return nil, err
		}
		if len(entries) > addonapi.MaxLibraryList {
			entries = entries[:addonapi.MaxLibraryList]
		}
		if entries == nil {
			entries = []addonapi.LibraryEntry{}
		}
		return addonapi.LibraryList{Entries: entries, Cursor: cursor}, nil

	case addonapi.OpLibraryStat:
		var p addonapi.LibraryPath
		if err := args(req, &p); err != nil {
			return nil, err
		}
		if !hasLibraryUse(g.Libraries, p.Use) {
			return nil, bad("the add-on declares no library use %q", p.Use)
		}
		if err := addonapi.ValidLibraryPath(p.Path); err != nil {
			return nil, err
		}
		ctx, cancel := connContext(c)
		defer cancel()
		return lib.Stat(ctx, g.ID, p.Use, p.Path)

	case addonapi.OpLibraryOpen:
		var o addonapi.LibraryOpenArgs
		if err := args(req, &o); err != nil {
			return nil, err
		}
		if !hasLibraryUse(g.Libraries, o.Use) {
			return nil, bad("the add-on declares no library use %q", o.Use)
		}
		if err := addonapi.ValidLibraryPath(o.Path); err != nil {
			return nil, err
		}
		if o.Path == "" {
			return nil, bad("library.open names a file, not the folder itself")
		}
		s.mu.Lock()
		full := len(c.a.lib.handles) >= addonapi.MaxLibraryHandles
		if full {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeBusy, "an add-on has at most %d library files open at once", addonapi.MaxLibraryHandles)
		}
		// The use's folder and the change count before the open: after a LibraryChanged between here
		// and keeping the handle, the use is checked again, so no handle outlives the folder it was
		// opened in.
		changed := c.a.lib.changed
		s.mu.Unlock()
		lf, _ := lib.(LibraryFolders)
		var folder string
		if lf != nil {
			folder = lf.UseFolder(g.ID, o.Use)
		}
		ctx, cancel := connContext(c)
		defer cancel()
		f, err := lib.Open(ctx, g.ID, o.Use, o.Path, o.Keep)
		if err != nil {
			return nil, err
		}
		size := f.Size()
		s.mu.Lock()
		for c.a.lib.changed != changed {
			changed = c.a.lib.changed
			s.mu.Unlock()
			st := lib.Status(g.ID, []addonapi.LibraryUse{{ID: o.Use}})
			if len(st) != 1 || st[0].State == addonapi.LibraryNone || (lf != nil && lf.UseFolder(g.ID, o.Use) != folder) {
				_ = f.Close()
				return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the owner changed this use's folder while the file was opening")
			}
			s.mu.Lock()
		}
		closed := s.addons[g.ID] != c.a || c.a.ctx.Err() != nil || len(c.a.conns) == 0
		if !closed {
			select {
			case <-c.gone:
				closed = true
			default:
			}
		}
		if closed {
			s.mu.Unlock()
			_ = f.Close()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the connection has closed")
		}
		if len(c.a.lib.handles) >= addonapi.MaxLibraryHandles {
			s.mu.Unlock()
			_ = f.Close()
			return nil, addonapi.Errorf(addonapi.CodeBusy, "an add-on has at most %d library files open at once", addonapi.MaxLibraryHandles)
		}
		if c.a.lib.handles == nil {
			c.a.lib.handles = map[uint32]libraryHandle{}
		}
		c.a.lib.next++
		if c.a.lib.next == 0 {
			c.a.lib.next = 1
		}
		h := c.a.lib.next
		c.a.lib.handles[h] = libraryHandle{f: f, use: o.Use, folder: folder}
		s.mu.Unlock()
		out := addonapi.LibraryHandle{Handle: h, Size: size}
		if v, ok := f.(LibraryViewer); ok {
			out.Path = v.ViewPath()
		}
		return out, nil

	case addonapi.OpLibraryForget:
		var p addonapi.LibraryPath
		if err := args(req, &p); err != nil {
			return nil, err
		}
		if !hasLibraryUse(g.Libraries, p.Use) {
			return nil, bad("the add-on declares no library use %q", p.Use)
		}
		if err := addonapi.ValidLibraryPath(p.Path); err != nil {
			return nil, err
		}
		if p.Path == "" {
			return nil, bad("library.forget names a file, not the folder itself")
		}
		return nil, lib.Forget(g.ID, p.Use, p.Path)

	case addonapi.OpLibraryClose:
		var cl addonapi.LibraryCloseArgs
		if err := args(req, &cl); err != nil {
			return nil, err
		}
		s.mu.Lock()
		lh, ok := c.a.lib.handles[cl.Handle]
		if ok {
			delete(c.a.lib.handles, cl.Handle)
		}
		s.mu.Unlock()
		if !ok {
			return nil, bad("the add-on has no open library handle %d", cl.Handle)
		}
		_ = lh.f.Close()
		return nil, nil
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q", req.Op)
}

func (s *Server) openLibrarySocket(dir string, uid uint32) (net.Listener, error) {
	path := filepath.Join(dir, addonapi.LibrarySocketName)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	err = os.Chmod(path, 0o600)
	if err == nil {
		err = s.Chown(path, int(uid))
	}
	if err != nil {
		ln.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return ln, nil
}

func (s *Server) acceptLibrary(a *addon, ln net.Listener) {
	for {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		go s.serveLibraryConn(a, nc)
	}
}

func (s *Server) serveLibraryConn(a *addon, nc net.Conn) {
	defer nc.Close()
	uid, err := s.PeerUID(nc)
	if err != nil || uid == 0 || uid != a.grant.UID || (s.Allowed != nil && !s.Allowed(uid)) {
		s.warn(a.grant.ID, "library refused", "addonapi: a library data connection was refused", "uid", uid, "err", err)
		return
	}
	s.mu.Lock()
	if s.addons[a.grant.ID] != a || s.Now().Before(a.banned) || len(a.lib.conns) >= addonapi.MaxConns {
		s.mu.Unlock()
		return
	}
	if a.lib.conns == nil {
		a.lib.conns = map[net.Conn]bool{}
	}
	a.lib.conns[nc] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(a.lib.conns, nc)
		s.mu.Unlock()
	}()

	// writeAnswer frees the request's in-flight slot (release) once it holds the write lock, just
	// before the answer goes out: a client that sends its next request as soon as an answer arrives
	// then always finds the slot free. Answers waiting for the lock still hold their slots, so at most
	// MaxLibraryInFlight+1 reads (and their buffers) are alive at once.
	var wmu sync.Mutex
	writeAnswer := func(tag, status uint32, data []byte, release func()) {
		var hdr [addonapi.LibraryAnswerSize]byte
		binary.BigEndian.PutUint32(hdr[0:4], tag)
		binary.BigEndian.PutUint32(hdr[4:8], status)
		binary.BigEndian.PutUint32(hdr[8:12], uint32(len(data)))
		wmu.Lock()
		release()
		_ = nc.SetWriteDeadline(time.Now().Add(writeWithin))
		_, err := nc.Write(hdr[:])
		if err == nil && len(data) > 0 {
			_, err = nc.Write(data)
		}
		wmu.Unlock()
		if err != nil {
			_ = nc.Close()
		}
	}

	var wg sync.WaitGroup
	// Every way out waits for the reads still running before the connection's slot is given back,
	// so an add-on that drops and redials cannot pile up reads beyond MaxConns × MaxLibraryInFlight.
	// The connection closes first, so their answers fail at once instead of waiting to be read.
	defer func() {
		_ = nc.Close()
		wg.Wait()
	}()
	sem := make(chan struct{}, addonapi.MaxLibraryInFlight)
	var req [addonapi.LibraryRequestSize]byte
	for {
		_ = nc.SetReadDeadline(time.Time{})
		if _, err := io.ReadFull(nc, req[:1]); err != nil {
			if errors.Is(err, io.EOF) {
				// The client is done asking: its last answers still go out.
				wg.Wait()
			}
			return
		}
		_ = nc.SetReadDeadline(time.Now().Add(bodyWithin))
		if _, err := io.ReadFull(nc, req[1:]); err != nil {
			return
		}
		_ = nc.SetReadDeadline(time.Time{})
		tag := binary.BigEndian.Uint32(req[0:4])
		handle := binary.BigEndian.Uint32(req[4:8])
		offset := binary.BigEndian.Uint64(req[8:16])
		length := binary.BigEndian.Uint32(req[16:20])
		if offset > math.MaxInt64 {
			return
		}
		select {
		case sem <- struct{}{}:
		default:
			return
		}
		wg.Add(1)
		go func(tag, handle uint32, offset uint64, length uint32) {
			defer wg.Done()
			var once sync.Once
			release := func() { once.Do(func() { <-sem }) }
			defer release()
			answer := func(status uint32, data []byte) {
				writeAnswer(tag, status, data, release)
				if hook := libraryAnswered.Load(); hook != nil {
					(*hook)()
				}
			}
			if length > addonapi.MaxLibraryRead {
				answer(addonapi.LibraryReadTooLong, nil)
				return
			}
			s.mu.Lock()
			f := a.lib.handles[handle].f
			s.mu.Unlock()
			if f == nil {
				answer(addonapi.LibraryReadBadHandle, nil)
				return
			}
			if length == 0 {
				answer(addonapi.LibraryReadOK, nil)
				return
			}
			buf := make([]byte, length)
			n, err := f.ReadAt(buf, int64(offset))
			switch {
			case n == int(length) && (err == nil || errors.Is(err, io.EOF)):
				answer(addonapi.LibraryReadOK, buf[:n])
			case errors.Is(err, io.EOF):
				answer(addonapi.LibraryReadEOF, buf[:n])
			case err != nil:
				answer(addonapi.LibraryReadFailed, nil)
			default:
				answer(addonapi.LibraryReadOK, buf[:n])
			}
		}(tag, handle, offset, length)
	}
}

// libraryAnswered, when set (tests), runs after each data answer is written, before its read ends.
var libraryAnswered atomic.Pointer[func()]

// libraryDrop closes and forgets every open library handle of the add-on when its last connection
// closes.
func (s *Server) libraryDrop(a *addon) {
	s.mu.Lock()
	handles := a.lib.handles
	a.lib.handles = nil
	s.mu.Unlock()
	for _, lh := range handles {
		_ = lh.f.Close()
	}
}

// libraryClose stops the add-on's data socket, closes active data connections, and closes every open
// library handle when the add-on stops.
func (s *Server) libraryClose(a *addon) {
	s.mu.Lock()
	ln := a.lib.ln
	a.lib.ln = nil
	conns := a.lib.conns
	a.lib.conns = nil
	handles := a.lib.handles
	a.lib.handles = nil
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	for nc := range conns {
		_ = nc.Close()
	}
	for _, lh := range handles {
		_ = lh.f.Close()
	}
	if a.dir != "" { // a stream-served add-on (ServePipe) has no folder of its own: the name joined
		// onto the empty one would be a library.sock in the daemon's working directory
		_ = os.Remove(filepath.Join(a.dir, addonapi.LibrarySocketName))
	}
}
