package serve

import (
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// ServePipe is the Panel's shape of the API: the wasm host bridges a module's standard input and
// output to the server, and the identity that SO_PEERCRED gives on Linux is the grant the host
// chose when it started the module. The frames, the limits and the checks are the socket's.

// streamEnd is one end of a pair of pipes as one closable stream.
type streamEnd struct {
	io.Reader
	io.Writer
}

func (s streamEnd) Close() error {
	for _, c := range []any{s.Reader, s.Writer} {
		if cl, ok := c.(io.Closer); ok {
			_ = cl.Close()
		}
	}
	return nil
}

// pipePair is the two ends of the stream a module and the server share: the add-on reads from the
// host's writes and writes into the host's reads, as it does over its standard input and output.
func pipePair() (addon, host streamEnd) {
	inR, inW := io.Pipe()   // host → add-on
	outR, outW := io.Pipe() // add-on → host
	return streamEnd{inR, outW}, streamEnd{outR, inW}
}

func pipeGrant() Grant {
	return Grant{ID: "meals", UID: 1001, Caps: []string{addonapi.CapSettings, addonapi.CapTimers, addonapi.CapEvents}}
}

func TestServePipe(t *testing.T) {
	d := newFakeDevice()
	s := New(filepath.Join(t.TempDir(), "run"), d, func(uint32) bool { return true })
	s.Now = time.Now

	aEnd, hEnd := pipePair()
	served := make(chan error, 1)
	go func() { served <- s.ServePipe(pipeGrant(), hEnd) }()

	c := dialPipe(t, aEnd)
	defer c.Close()
	if w := c.Welcome(); w.Addon != "meals" || w.API != addonapi.Version {
		t.Fatalf("welcome: %+v", w)
	}
	eventually(t, "the connection to be counted", func() bool { return s.Connected("meals") == 1 })
	if g, ok := s.Grant("meals"); !ok || g.UID != 1001 {
		t.Fatalf("grant: %+v %v", g, ok)
	}

	// A request rides the stream and is answered as over a socket.
	settings, err := c.Settings(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if settings["token"] != "s3cret" {
		t.Errorf("settings: %v", settings)
	}
	// A capability the grant does not include is refused the same way too.
	if _, err := c.Speak(ctx(t), "hi"); code(err) != addonapi.CodeDenied {
		t.Errorf("speak without the capability: %v", err)
	}
	// And the device can speak first: an event reaches the add-on over the stream.
	s.Emit("meals", addonapi.EventTimer, addonapi.TimerEvent{ID: "t1", State: "done"})
	select {
	case ev := <-c.Events():
		if ev.Event != addonapi.EventTimer {
			t.Errorf("event: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the event never arrived")
	}

	// The module exits: its host closes the pipes, and the serving ends with the grant taken away.
	c.Close()
	if err := <-served; err != nil {
		t.Fatalf("ServePipe: %v", err)
	}
	if s.Connected("meals") != 0 {
		t.Error("the connection outlived the stream")
	}
	if _, ok := s.Grant("meals"); ok {
		t.Error("the grant outlived the stream")
	}
}

// A second stream for the same add-on — its next start — closes the first one's serving, as Open
// does with a socket.
func TestServePipeRestarts(t *testing.T) {
	d := newFakeDevice()
	s := New(filepath.Join(t.TempDir(), "run"), d, func(uint32) bool { return true })
	s.Now = time.Now

	a1, h1 := pipePair()
	first := make(chan error, 1)
	go func() { first <- s.ServePipe(pipeGrant(), h1) }()
	c1 := dialPipe(t, a1)
	defer c1.Close()

	a2, h2 := pipePair()
	second := make(chan error, 1)
	go func() { second <- s.ServePipe(pipeGrant(), h2) }()
	c2 := dialPipe(t, a2)
	defer c2.Close()

	select {
	case <-c1.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the first stream outlived the second's hello")
	}
	if err := <-first; err != nil {
		t.Fatalf("the first ServePipe: %v", err)
	}
	if w := c2.Welcome(); w.Addon != "meals" {
		t.Fatalf("the second stream's welcome: %+v", w)
	}
}

// An add-on that runs as root is never served, over a stream either: the same ErrRoot as Open.
func TestServePipeRoot(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "run"), newFakeDevice(), nil)
	aEnd, hEnd := pipePair()
	defer aEnd.Close()
	defer hEnd.Close()
	if err := s.ServePipe(Grant{ID: "meals", UID: 0}, hEnd); err != ErrRoot {
		t.Fatalf("a stream for root: %v", err)
	}
}

func dialPipe(t *testing.T, rw io.ReadWriter) *addonapi.Client {
	t.Helper()
	c, err := addonapi.NewRW(context.Background(), rw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
