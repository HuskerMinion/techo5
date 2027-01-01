package zigbee

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hapeers"
	"github.com/HuskerMinion/techo5/echod/internal/lib/spinel"
)

// Who gets the radio. One client has it at a time: two programs talking to one radio would undo each other's
// work. The rules, the same for every address that may connect at all, the client's own included:
//
//   - nobody has it: the new client gets it;
//   - the client that has it is on its way out: the new one waits for that and gets it;
//   - somebody has it: the new client waits while the other's machine is asked whether it is still there
//     (alive). It answers, and the new client is closed. It does not, and the new client gets the radio.
//
// So a Home Assistant whose machine lost power gets its radio back within seconds of being up again, and two
// add-ons on one machine, which have one address, do not take the radio from each other by turns. One
// client waits at a time; the rest are closed.

// How long a program that stops by itself soon after it starts (within quickly), or having said nothing, is
// left alone: firstWait, twice as long each time, up to mostWait. Variables, for tests.
var (
	quickly   = 10 * time.Second
	firstWait = 5 * time.Second
	mostWait  = 5 * time.Minute
)

type server struct {
	used *spinel.Counters // which frame counters Thread's keys have been used with, over all clients

	path      string
	relayConn func(context.Context, net.Conn, *spinel.Counters) ending

	// allowed is whether an address may use the radio, and away whether a connection came over the
	// tailnet, which never may.
	allowed func(netip.Addr) bool
	away    func(remote, local string) bool

	// alive is whether a client's machine is still there; watch has the kernel find out by itself.
	alive func(context.Context, *net.TCPConn) bool
	watch func(*net.TCPConn) error

	// changed is told when status has changed. It must not block.
	changed func()

	refusals, visits budget

	mu      sync.Mutex
	now     *session
	waiting bool
	stuck   bool      // a program that could not be stopped is still there
	quick   int       // how many times in a row the program stopped at once
	until   time.Time // nobody is served before this
	problem string    // what went wrong last, until a client is served again
}

// session is one client's turn.
type session struct {
	conn *net.TCPConn
	from netip.Addr
	end  context.CancelFunc
	done chan struct{}
}

func newServer(path string) *server {
	return &server{
		path: path, alive: alive, watch: watch, used: spinel.NewCounters(),
		relayConn: func(ctx context.Context, conn net.Conn, used *spinel.Counters) ending {
			return relay(ctx, conn, path, used)
		},
		allowed: func(netip.Addr) bool { return false }, away: func(string, string) bool { return false },
		changed:  func() {},
		refusals: budget{most: 3, window: 10 * time.Minute},
		visits:   budget{most: 10, window: 10 * time.Minute},
	}
}

// status is whether a client has the radio, and what is wrong, if anything is.
func (s *server) status() (busy bool, problem string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stuck {
		return false, sayStuck
	}
	return s.now != nil, s.problem
}

// serve takes clients from ln until ctx ends. It closes ln, and returns once the client and the program are
// gone (or the program is given up on, relay).
func (s *server) serve(ctx context.Context, ln net.Listener) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	wg.Go(func() {
		<-ctx.Done()
		_ = ln.Close()
	})
	for {
		c, err := ln.Accept()
		switch {
		case err == nil:
			s.arrived(ctx, &wg, c.(*net.TCPConn))
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, net.ErrClosed):
			return err
		default: // out of files, or the client gone already
			slog.Warn("zigbee: taking a connection failed", "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	}
}

// arrived decides on a new connection. It never waits: what has to be waited for is on a goroutine.
func (s *server) arrived(ctx context.Context, wg *sync.WaitGroup, c *net.TCPConn) {
	from := hapeers.Of(c.RemoteAddr())
	if s.away(c.RemoteAddr().String(), c.LocalAddr().String()) || !s.allowed(from) {
		s.refuse(c, from, "not Home Assistant's address")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.stuck:
		s.refuse(c, from, "the radio program does not stop")
	case s.waiting:
		s.refuse(c, from, "another client is waiting")
	case s.now != nil:
		s.waiting = true
		was := s.now
		wg.Go(func() { s.wait(ctx, wg, c, from, was) })
	default:
		s.start(ctx, wg, c, from)
	}
}

// refuse closes a connection that does not get the radio.
func (s *server) refuse(c *net.TCPConn, from netip.Addr, why string) {
	_ = c.Close()
	if ok, held := s.refusals.take(); ok {
		slog.Warn("zigbee: a connection was refused", "from", from, "why", why, "not_logged_before", held)
	}
}

// wait is a new client at the door while was has the radio.
func (s *server) wait(ctx context.Context, wg *sync.WaitGroup, c *net.TCPConn, from netip.Addr, was *session) {
	asking, stop := context.WithCancel(ctx)
	answer := make(chan bool, 1)
	go func() { answer <- s.alive(asking, was.conn) }()
	there := false
	select {
	case there = <-answer:
		if !there && !left(was.conn) {
			slog.Info("zigbee: the client that had the radio no longer answers", "from", was.from)
			was.end()
		}
		if !there {
			<-was.done // relay bounds it
		}
	case <-was.done:
	}
	stop()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting = false
	switch {
	case ctx.Err() != nil:
		_ = c.Close()
	case there:
		s.refuse(c, from, "another client has the radio")
	case s.stuck:
		s.refuse(c, from, "the radio program does not stop")
	case !s.allowed(from):
		s.refuse(c, from, "not Home Assistant's address")
	default:
		s.start(ctx, wg, c, from)
	}
}

// left is whether relay has closed c already: its program is ending, and is not to be hurried by the client
// that has come back, for it may still be copying the radio's files.
func left(c *net.TCPConn) bool {
	raw, err := c.SyscallConn()
	return err != nil || raw.Control(func(uintptr) {}) != nil
}

// start gives c the radio; s.mu is held and nobody has it.
func (s *server) start(ctx context.Context, wg *sync.WaitGroup, c *net.TCPConn, from netip.Addr) {
	if ctx.Err() != nil {
		_ = c.Close()
		return
	}
	if time.Now().Before(s.until) {
		s.refuse(c, from, "the radio program keeps stopping")
		return
	}
	if err := s.watch(c); err != nil {
		// Without it a client that vanished would keep the radio: not one to serve.
		s.refuse(c, from, "the connection could not be set up: "+err.Error())
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	n := &session{conn: c, from: from, end: cancel, done: make(chan struct{})}
	s.now = n
	s.changed()
	wg.Go(func() {
		defer cancel()
		if ok, held := s.visits.take(); ok {
			slog.Info("zigbee: a client has the radio", "from", from, "not_logged_before", held)
		}
		s.ended(n, s.relayConn(ctx, c, s.used))
	})
}

// ended takes a client's turn off, and says how it went.
func (s *server) ended(n *session, e ending) {
	log := slog.Info
	args := []any{"from", n.from, "after", e.ran.Round(time.Second)}
	s.mu.Lock()
	s.now, s.problem = nil, ""
	switch {
	case e.program && (e.silent || e.ran < quickly):
		s.quick++
		pause := mostWait
		if s.quick < 16 {
			pause = min(firstWait<<(s.quick-1), mostWait)
		}
		s.until = time.Now().Add(pause)
		if s.problem = e.problem; s.problem == "" {
			s.problem = sayQuick
		}
		args = append(args, "nobody_served_for", pause)
	default:
		// A client that hangs up at once says nothing about the program: only a good run clears the count.
		if e.ran >= quickly && !e.silent {
			s.quick = 0
		}
	}
	if t := e.thread; t.Secured+t.Refused > 0 { // how many frames, and nothing of them
		args = append(args, "frames_secured", t.Secured, "renumbered", t.Renewed, "refused", t.Refused, "had_a_send_time", t.Timed)
	}
	if e.program {
		log = slog.Warn
		args = append(args, "the_program_stopped", e.detail)
	}
	if e.stuck {
		log = slog.Error
		args = append(args, "stuck", true)
		s.stuck = true
		go func() {
			<-e.reaped
			s.mu.Lock()
			s.stuck = false
			s.mu.Unlock()
			slog.Info("zigbee: the radio program is gone after all")
			s.changed()
		}()
	}
	s.mu.Unlock()
	close(n.done)
	s.changed()
	if ok, held := s.visits.take(); ok || e.stuck {
		log("zigbee: a client's turn at the radio is over", append(args, "not_logged_before", held)...)
	}
}

// drop ends the turn of a client whose address is no longer one that may have the radio.
func (s *server) drop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.now != nil && !s.allowed(s.now.from) {
		s.now.end()
	}
}

// forgive has the next client served whatever went before: the radio was turned off and on.
func (s *server) forgive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quick, s.until, s.problem = 0, time.Time{}, ""
}
