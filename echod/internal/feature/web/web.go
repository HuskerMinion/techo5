// Package web is the device's own web port: the camera's pictures, a screenshot of the panel, and
// the setup page, each behind its own switch and all of them off on a device nobody has told
// otherwise.
//
// The port is only served while at least one of those is switched on. With all of them off there is
// nothing on the network to find: the port stays held, so that nothing else can take it, but every
// connection to it is reset as it arrives, as one to a port nobody listens on is, which is how the
// camera's own server behaved before this became a place several features share (Run).
//
// It lives on its own rather than inside the camera feature because a Dot has no camera, so that
// server never started there — and the setup page is the only way to configure a device with no
// screen.
package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
)

func init() {
	component.Register(component.Network, Get(), component.Order(70))
}

// Port is where all of it is served: http://<device>:8181/.
const Port = 8181

// page is one path and the switch that decides whether it is there at all.
type page struct {
	path  string
	label string // what the index calls it, empty to leave it out
	open  func() bool
	h     http.HandlerFunc
	// closed answers in place of the plain 404 while the switch is off, for a page that has one (Closed).
	closed http.HandlerFunc
}

type Feature struct {
	mu    sync.Mutex
	pages []page
	poke  chan struct{}

	// The TLS port (https.go), kept by the run loop alone.
	tlsSrv    *http.Server
	tlsFailed bool
	// doorClosed is whether the firewall door is known shut, doorFailed whether the last opening failed.
	doorClosed, doorFailed bool
	// tlsDead is the TLS server that stopped by itself, for the next round to replace.
	tlsDead atomic.Pointer[http.Server]
	// guardInit and guardKey are the tailnet guard (tailnet_guard.go): looked at once, and for which addresses.
	guardInit bool
	guardKey  string
	// listenTLS binds the TLS port; nil is the real one. A field, for the tests.
	listenTLS func() (net.Listener, error)
}

var (
	once   sync.Once
	shared *Feature
)

func Get() *Feature {
	once.Do(func() { shared = &Feature{poke: make(chan struct{}, 1)} })
	return shared
}

func (f *Feature) Name() string { return "web" }

// Handle adds a path, served while open reports true and answered as not found while it does not.
// Features call this as they are built, before anything runs.
func Handle(path, label string, open func() bool, h http.HandlerFunc) {
	f := Get()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages = append(f.pages, page{path: path, label: label, open: open, h: h})
}

// Closed hands in what a path answers with while its switch is off, in place of the plain 404: the
// setup page's, which closes itself under a browser that was using it and has something better to
// tell that browser than "page not found". The handler answers before anything of the request's body
// is read, so it ends the read as Refuse does (EndRead), and it is its own business to give a
// stranger no more than the 404 the port gives for a page that was never there.
func Closed(path string, h http.HandlerFunc) {
	f := Get()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.pages {
		if f.pages[i].path == path {
			f.pages[i].closed = h
		}
	}
}

// letIn answers whether a request carries a session the setup page has let in, which is the only
// authorization this port has: a press on the device, made by somebody standing at it.
//
// The setup page hands the check in rather than being imported here, because it is the page that
// imports this package. It is handed in while the features are being built, before anything is
// served, and never changed after that. A build without a setup page leaves it nil, and then
// nothing on this port is authorized, which is the answer that refuses rather than allows.
var letIn func(*http.Request) bool

// Guard is how the setup page hands its session check in. Called once, as that feature is built.
func Guard(check func(*http.Request) bool) { letIn = check }

// LetIn reports whether this request comes from a browser the setup page has let in. Pages on this
// port use it for anything that changes what the device is doing; reading needs only the switch.
func LetIn(r *http.Request) bool { return letIn != nil && letIn(r) }

// Wake has the port looked at again, for a switch that is not one of Home Assistant's — the setup
// page closing itself after its idle time, say.
func Wake() {
	select {
	case Get().poke <- struct{}{}:
	default:
	}
}

// anyOpen is whether anything is switched on, which is whether the port should be listening.
func (f *Feature) anyOpen() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pages {
		if p.open() {
			return true
		}
	}
	return false
}

// mux is built once everything has registered: the pages, each behind its switch, and an index that
// lists the ones that are on.
func (f *Feature) mux() *http.ServeMux {
	f.mu.Lock()
	pages := append([]page(nil), f.pages...)
	f.mu.Unlock()

	m := http.NewServeMux()
	for _, p := range pages {
		m.HandleFunc(p.path, allowed(p.open, p.h, p.closed))
	}
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			notFound(w)
			return
		}
		// The index is only ever read: anything else asked of it is answered without reading what came with it.
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			Refuse(w, "405 method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var on []page
		for _, p := range pages {
			if p.label != "" && p.open() {
				on = append(on, p)
			}
		}
		if len(on) == 0 {
			notFound(w)
			return
		}
		// Whoever typed the address wanted the one thing this port is open for. A Dot's setup page is
		// always that: an index of one is a list somebody has to read and then type the rest of.
		if len(on) == 1 {
			http.Redirect(w, r, on[0].path, http.StatusSeeOther)
			return
		}
		sort.Slice(on, func(i, j int) bool { return on[i].label < on[j].label })
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html><meta name=viewport content=\"width=device-width,initial-scale=1\">"+
			"<title>TECHO5</title><h1>TECHO5</h1><ul>")
		for _, p := range on {
			fmt.Fprintf(w, `<li><a href="%s">%s</a></li>`, p.path, html.EscapeString(p.label))
		}
		fmt.Fprint(w, "</ul>")
	})
	return m
}

// Refuse answers a request without reading the rest of its body, and closes the connection with it.
//
// The server has no read timeout (the intercom's streams cannot have one), and before it answers, and
// again when the handler returns, it reads whatever of the body is left: a client sending it a byte at a
// time would hold the connection and its goroutine for good. The read is ended now and the connection
// closed instead. For any answer given before the body has been read, by anything on this port.
func Refuse(w http.ResponseWriter, msg string, code int) {
	EndRead(w)
	http.Error(w, msg, code)
}

// EndRead is the half of Refuse that is not the answer: the read of the request ended now, and the
// connection closed once it has been answered. For a refusal that is a page rather than a line of text.
func EndRead(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now())
	w.Header().Set("Connection", "close")
}

// notFound is Refuse for a page that is not there, or not switched on.
func notFound(w http.ResponseWriter) { Refuse(w, "404 page not found", http.StatusNotFound) }

// allowed serves a page only while its switch is on; otherwise the page is not there, which a page
// with an answer of its own for that says in its own words (Closed).
func allowed(open func() bool, h, closed http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !open() {
			if closed != nil {
				closed(w, r)
				return
			}
			notFound(w)
			return
		}
		h(w, r)
	}
}

// Run holds the port for as long as the daemon runs, and serves it while anything is switched on.
//
// While nothing is, the port stays bound and every connection to it is dropped as it arrives, which is
// all a closed port gave before. It is not let go: the firewall lets the house and the tailnet in to
// 8181 whatever is switched on, and an add-on runs as a user that can bind any port above 1023, so a
// port given back while nothing is open would be one an add-on could take, and serve a setup page of
// its own there to whoever came to type the PIN.
func (f *Feature) Run(ctx context.Context) error {
	return f.run(ctx, func() (net.Listener, error) { return net.Listen("tcp", ":"+strconv.Itoa(Port)) })
}

func (f *Feature) run(ctx context.Context, listen func() (net.Listener, error)) error {
	mux := f.mux()

	changed := make(chan struct{}, 1)
	defer security.Get().Changed.Listen(func(struct{}) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})()

	var ln net.Listener
	var srv *http.Server
	var handed *handoff
	defer f.closeTLS()
	defer func() {
		if srv != nil {
			_ = srv.Close()
		}
		if ln != nil {
			_ = ln.Close()
		}
	}()
	for {
		if ln == nil {
			l, err := listen()
			if err != nil {
				slog.Error("web port", "port", Port, "err", err)
			} else {
				ln = l
				handed = newHandoff(ln.Addr())
				go handed.accept(ln)
			}
		}
		switch want := f.anyOpen(); {
		case ln == nil:
		case want && srv == nil:
			// No ReadTimeout: the intercom takes its connection over, and a deadline set here would
			// stay on it and end the call. Idle keep-alive connections are let go.
			srv = &http.Server{Handler: tailnetGate(httpsRedirect(mux)), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
			served := handed.open()
			go func(srv *http.Server) {
				if err := srv.Serve(served); err != nil && !errors.Is(err, http.ErrServerClosed) {
					slog.Error("web port", "err", err)
				}
			}(srv)
			slog.Info("web port open", "port", Port)
		case !want && srv != nil:
			handed.shut()
			_ = srv.Close() // streams in progress end here too
			srv = nil
			slog.Info("web port closed", "port", Port)
		}
		f.serveTLS(f.anyOpen(), mux, f.tlsListener)
		f.guardTailnet()
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		case <-f.poke:
		case <-time.After(time.Minute): // a port that failed to open is tried again
		}
	}
}

// handoff takes every connection the bound port accepts and gives it to the server while the port is
// open, or drops it while it is not.
type handoff struct {
	addr net.Addr
	mu   sync.Mutex
	to   *served // nil while the port is closed
}

func newHandoff(addr net.Addr) *handoff { return &handoff{addr: addr} }

// accept runs until the port is let go, which is the daemon stopping.
func (h *handoff) accept(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// Out of descriptors, say: whatever it is, it is not the port being let go, and trying again
			// at once would only spin.
			slog.Warn("web port: accept", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		h.mu.Lock()
		to := h.to
		h.mu.Unlock()
		if to == nil || !to.give(c) {
			drop(c)
		}
	}
}

// open starts handing connections to a new server and returns the listener it serves.
func (h *handoff) open() net.Listener {
	s := &served{addr: h.addr, conns: make(chan net.Conn), done: make(chan struct{})}
	h.mu.Lock()
	h.to = s
	h.mu.Unlock()
	return s
}

// shut has connections dropped again from now on.
func (h *handoff) shut() {
	h.mu.Lock()
	h.to = nil
	h.mu.Unlock()
}

// drop ends a connection the port is not serving with a reset, which is what a client of a port
// nobody listens on is answered with too: nothing of it is read, and nothing is written to it.
func drop(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetLinger(0)
	}
	_ = c.Close()
}

// served is the listener one server is given while the port is open. Closing it is the server being
// closed, and ends that server's share of the port, not the port.
type served struct {
	addr  net.Addr
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

// give hands c to the server, and reports false if the server has closed meanwhile.
func (s *served) give(c net.Conn) bool {
	select {
	case s.conns <- c:
		return true
	case <-s.done:
		return false
	}
}

func (s *served) Accept() (net.Conn, error) {
	select {
	case c := <-s.conns:
		return c, nil
	case <-s.done:
		return nil, net.ErrClosed
	}
}

func (s *served) Close() error {
	s.once.Do(func() { close(s.done) })
	return nil
}

func (s *served) Addr() net.Addr { return s.addr }

// tlsListener binds the TLS port.
func (f *Feature) tlsListener() (net.Listener, error) {
	if f.listenTLS != nil {
		return f.listenTLS()
	}
	return net.Listen("tcp", ":"+strconv.Itoa(TLSPort))
}
