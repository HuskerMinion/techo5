package libraries

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type dialCall struct {
	done chan struct{}
	err  error
}

type poolEntry struct {
	libID     string
	share     Share
	inFlight  int
	openFiles int
	dead      bool
	timer     *time.Timer
}

// connPool keeps at most one open Share connection per library, closing idle connections after
// idleTimeout and retrying a failed operation once on a fresh connection.
type connPool struct {
	// current is a library's settings now (Manager), for dialing; nil dials with what callers give.
	current     func(id string) (Library, bool)
	look        func(id string) // asks an unreachable library's share again (Manager)
	connector   Connector
	idleTimeout time.Duration
	onState     func(libID, state string)

	mu      sync.Mutex
	conns   map[string]*poolEntry
	dialing map[string]*dialCall
	gens    map[string]uint64 // bumped by drop: a dial started before it is not pooled
	looks   map[string]*lookAgain
	closed  bool
}

// errLibraryChanged is what a dial answers when its library was edited or removed while it was
// connecting: the connection used the old settings and is closed, and the request is asked again.
var errLibraryChanged = addonapi.Errorf(addonapi.CodeUnavailable, "the library's settings changed; try again")

func newConnPool(conn Connector, idleTimeout time.Duration, onState func(libID, state string)) *connPool {
	return &connPool{
		connector:   conn,
		idleTimeout: idleTimeout,
		onState:     onState,
		conns:       map[string]*poolEntry{},
		dialing:     map[string]*dialCall{},
		gens:        map[string]uint64{},
		looks:       map[string]*lookAgain{},
	}
}

func (p *connPool) setState(libID, state string) {
	if p.onState != nil {
		p.onState(libID, state)
	}
}

// How long after a failure an unreachable library is looked at again. The wait doubles each time the
// share answers the look but fails within a minute again (a file that can't be read): an add-on that
// starts over at every "ok" would otherwise do so every minute for good.
const (
	lookAgainAfter = time.Minute
	lookAgainMost  = 10 * time.Minute
)

type lookAgain struct {
	timer  *time.Timer // nil when no look is waiting
	turn   int         // of the look waiting now; a timer that fired for an earlier one is late
	wait   time.Duration
	away   bool
	back   time.Time // when it last answered after being away
	failed error     // what it last failed with; a refused sign-in stays until it answers
}

// refused reports whether err is the share turning the sign-in or the access down.
func refused(err error) bool { return isAuthError(err) || isAccessDenied(err) }

// stop calls off a waiting look.
func (l *lookAgain) stop() {
	l.turn++
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
}

func (p *connPool) reachable(libID string) {
	p.mu.Lock()
	if l := p.looks[libID]; l != nil && l.away {
		l.away, l.back, l.failed = false, time.Now(), nil
		l.stop()
	}
	p.mu.Unlock()
	p.report(libID)
}

// report tells libID's state, and again when it changed meanwhile: of a failure and a success at the
// same time, the one told last must be the one the looks go by.
func (p *connPool) report(libID string) {
	for told := ""; ; {
		state := addonapi.LibraryOK
		p.mu.Lock()
		if l := p.looks[libID]; l != nil && l.away {
			state = addonapi.LibraryUnreachable
		}
		p.mu.Unlock()
		if state == told {
			return
		}
		p.setState(libID, state)
		told = state
	}
}

// unreachable records that a library's share failed with err, and looks at it again in a while: an
// add-on told "unreachable" waits for the event that it is back and asks nothing itself until then.
// A refused sign-in is not repeated: a NAS locks the account or the device out after a few.
func (p *connPool) unreachable(libID string, err error) {
	p.mu.Lock()
	l := p.looks[libID]
	if l == nil {
		l = &lookAgain{}
		p.looks[libID] = l
	}
	if l.timer == nil {
		if !l.away && time.Since(l.back) < lookAgainAfter {
			l.wait = min(2*l.wait, lookAgainMost)
		} else {
			l.wait = lookAgainAfter
		}
	}
	l.away = true
	if !isAuthError(l.failed) {
		l.failed = err
	}
	if refused(l.failed) {
		l.stop()
	} else if p.look != nil && !p.closed && l.timer == nil {
		l.turn++
		turn := l.turn
		l.timer = time.AfterFunc(l.wait, func() { p.lookDue(libID, l, turn) })
	}
	p.mu.Unlock()
	p.report(libID)
}

// lookDue looks at libID's share when l's wait is over, unless that look was called off meanwhile: the
// timer may already have fired when it is stopped.
func (p *connPool) lookDue(libID string, l *lookAgain, turn int) {
	p.mu.Lock()
	due := !p.closed && p.looks[libID] == l && l.turn == turn
	if due {
		l.timer = nil
	}
	p.mu.Unlock()
	if due {
		p.look(libID)
	}
}

// acquire returns the pooled connection for lib, dialing one when none is open. Concurrent callers
// waiting for the same library share a single dial attempt.
func (p *connPool) acquire(ctx context.Context, lib Library) (*poolEntry, error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, errors.New("libraries: connection pool is closed")
		}
		if e, ok := p.conns[lib.ID]; ok && !e.dead {
			if e.timer != nil {
				e.timer.Stop()
				e.timer = nil
			}
			e.inFlight++
			p.mu.Unlock()
			return e, nil
		}
		if dc, ok := p.dialing[lib.ID]; ok {
			p.mu.Unlock()
			select {
			case <-dc.done:
				if dc.err != nil {
					if errors.Is(dc.err, context.Canceled) && ctx.Err() == nil {
						continue
					}
					return nil, dc.err
				}
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		dc := &dialCall{done: make(chan struct{})}
		p.dialing[lib.ID] = dc
		gen := p.gens[lib.ID]
		p.mu.Unlock()

		dialLib := lib
		var err error
		if p.current != nil {
			// Dial with the library as it is now, not as the caller read it, read only after gen: an
			// edit that lands after this read bumps gen (drop), so what this dial makes is not pooled.
			cur, ok := p.current(lib.ID)
			if ok {
				dialLib = cur
			} else {
				err = errLibraryChanged
			}
		}
		var sh Share
		if err == nil {
			sh, err = p.connector.Connect(ctx, dialLib)
		}

		p.mu.Lock()
		delete(p.dialing, lib.ID)
		if err != nil {
			if p.gens[lib.ID] != gen {
				err = errLibraryChanged // it failed with the old settings
			}
			dc.err = err
			close(dc.done)
			p.mu.Unlock()
			return nil, err
		}
		if p.closed || p.gens[lib.ID] != gen {
			dc.err = errLibraryChanged
			if p.closed {
				dc.err = errors.New("libraries: connection pool is closed")
			}
			close(dc.done)
			p.mu.Unlock()
			_ = sh.Close()
			return nil, dc.err
		}
		e := &poolEntry{libID: lib.ID, share: sh, inFlight: 1}
		p.conns[lib.ID] = e
		close(dc.done)
		p.mu.Unlock()
		return e, nil
	}
}

func (p *connPool) release(e *poolEntry, broken bool) {
	var toClose Share
	p.mu.Lock()
	e.inFlight--
	if broken {
		e.dead = true
		if p.conns[e.libID] == e {
			delete(p.conns, e.libID)
		}
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
	}
	toClose = p.afterReleaseLocked(e)
	p.mu.Unlock()
	if toClose != nil {
		// In the background: closing a connection to a share that stopped answering waits out its
		// goodbye, which must not hold the add-on's request.
		go toClose.Close()
	}
}

// holdFile pins e open for the lifetime of an uncached ShareFile. Callers must hold an inFlight
// reference on e when calling holdFile.
func (p *connPool) holdFile(e *poolEntry) {
	p.mu.Lock()
	e.openFiles++
	p.mu.Unlock()
}

func (p *connPool) releaseFile(e *poolEntry, broken bool) {
	var toClose Share
	p.mu.Lock()
	e.openFiles--
	if broken {
		e.dead = true
		if p.conns[e.libID] == e {
			delete(p.conns, e.libID)
		}
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
	}
	toClose = p.afterReleaseLocked(e)
	p.mu.Unlock()
	if toClose != nil {
		// In the background: closing a connection to a share that stopped answering waits out its
		// goodbye, which must not hold the add-on's request.
		go toClose.Close()
	}
}

func (p *connPool) afterReleaseLocked(e *poolEntry) Share {
	if e.inFlight != 0 || e.openFiles != 0 {
		return nil
	}
	if e.dead || p.closed {
		sh := e.share
		e.share = nil
		return sh
	}
	if p.idleTimeout > 0 && e.timer == nil {
		e.timer = time.AfterFunc(p.idleTimeout, func() { p.closeIdle(e) })
	}
	return nil
}

func (p *connPool) closeIdle(e *poolEntry) {
	var toClose Share
	p.mu.Lock()
	if !e.dead && e.inFlight == 0 && e.openFiles == 0 && p.conns[e.libID] == e {
		e.dead = true
		e.timer = nil
		delete(p.conns, e.libID)
		toClose = e.share
		e.share = nil
	}
	p.mu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
}

// do runs fn against lib's pooled connection. When fn fails with a connection error rather than an
// application error, the broken connection is dropped and fn is retried once on a fresh connection.
func (p *connPool) do(ctx context.Context, lib Library, fn func(e *poolEntry) error) error {
	for attempt := range 2 {
		e, err := p.acquire(ctx, lib)
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, errLibraryChanged) {
				p.unreachable(lib.ID, err)
			}
			return err
		}
		err = fn(e)
		if err == nil {
			p.release(e, false)
			p.reachable(lib.ID)
			return nil
		}
		if isAppError(err) {
			p.release(e, false)
			if !errors.Is(err, context.Canceled) {
				p.reachable(lib.ID)
			}
			return err
		}
		p.release(e, true)
		if attempt == 1 {
			p.unreachable(lib.ID, err)
			return err
		}
	}
	return nil
}

// drop detaches and closes any pooled connection for libID, called when a library is edited or
// removed. If an operation or open file is still using it, it closes as soon as the last one ends.
// A dial for libID still connecting is not pooled: it used the old settings.
// It returns what the share last failed with, for a caller that puts the old settings back.
func (p *connPool) drop(libID string) (failed error) {
	var toClose Share
	p.mu.Lock()
	p.gens[libID]++
	if l := p.looks[libID]; l != nil {
		failed = l.failed
		l.stop()
		delete(p.looks, libID)
	}
	if e, ok := p.conns[libID]; ok {
		delete(p.conns, libID)
		e.dead = true
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
		if e.inFlight == 0 && e.openFiles == 0 {
			toClose = e.share
			e.share = nil
		}
	}
	p.mu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
	return failed
}

// closeAll closes all idle connections and prevents new ones from being pooled.
func (p *connPool) closeAll() error {
	var toClose []Share
	p.mu.Lock()
	p.closed = true
	for _, l := range p.looks {
		l.stop()
	}
	for id, e := range p.conns {
		delete(p.conns, id)
		e.dead = true
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
		if e.inFlight == 0 && e.openFiles == 0 && e.share != nil {
			toClose = append(toClose, e.share)
			e.share = nil
		}
	}
	p.mu.Unlock()
	var errs []error
	for _, sh := range toClose {
		if err := sh.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// pooledFile is an uncached serve.LibraryFile backed by a ShareFile on a pooled connection.
type pooledFile struct {
	pool   *connPool
	entry  *poolEntry
	file   ShareFile
	size   int64
	cancel context.CancelFunc // ends the context file was opened with
	broken atomic.Bool
	once   sync.Once
}

// fileReadTimeout bounds one read of an open file: a share that stops answering mid-read fails the
// read (ending the file's context, so later reads fail too and the connection is dropped as broken)
// instead of holding it forever.
var fileReadTimeout = 20 * time.Second

func (f *pooledFile) ReadAt(b []byte, off int64) (int, error) {
	if f.cancel != nil {
		t := time.AfterFunc(fileReadTimeout, f.cancel)
		defer t.Stop()
	}
	n, err := f.file.ReadAt(b, off)
	if err != nil && !errors.Is(err, io.EOF) && !isAppError(err) {
		f.broken.Store(true)
		f.pool.unreachable(f.entry.libID, err)
	}
	return n, err
}

func (f *pooledFile) Size() int64 { return f.size }

func (f *pooledFile) ViewPath() string { return "" }

func (f *pooledFile) Close() error {
	var err error
	f.once.Do(func() {
		if f.cancel != nil {
			t := time.AfterFunc(closeGrace, f.cancel)
			err = f.file.Close()
			t.Stop()
			f.cancel()
		} else {
			err = f.file.Close()
		}
		if err != nil && !isAppError(err) {
			f.broken.Store(true) // a close the share did not answer: do not pool the connection
		}
		f.pool.releaseFile(f.entry, f.broken.Load())
	})
	return err
}
