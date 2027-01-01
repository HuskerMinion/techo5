// Package panelfake plays the TECHO5 Panel app's side of the screen socket (lib/panelscreen) for
// tests: it says the hello of a canvas, takes the frames, sends touches, and ends the connection the
// way the app does when the tablet is turned.
package panelfake

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"
)

// Frame is one 'F' record: the rectangle that changed and its pixels.
type Frame struct {
	X, Y, W, H int
	Pix        []byte
}

// App is the app's side: one connection at a time, each greeted with the canvas set by Canvas.
type App struct {
	l net.Listener

	mu   sync.Mutex
	w, h int
	conn net.Conn

	// Frames is every frame echod sent, in order, across connections.
	Frames chan Frame
}

var serial atomic.Int64

// Start serves a socket of the test's own, has panelscreen dial it for as long as the test runs, and
// greets every connection with a canvas w by h until Canvas says another.
func Start(t testing.TB, w, h int) *App {
	t.Helper()
	name := fmt.Sprintf("@techo5.screen.test.%d.%d", os.Getpid(), serial.Add(1))
	l, err := net.Listen("unix", name)
	if err != nil {
		t.Fatalf("panelfake: %v", err)
	}
	a := &App{l: l, w: w, h: h, Frames: make(chan Frame, 64)}
	wait := panelscreen.DialWait
	panelscreen.DialWait = 2 * time.Second
	restore := panelscreen.DialAt(name)
	t.Cleanup(func() {
		restore()
		panelscreen.DialWait = wait
		_ = l.Close()
		a.mu.Lock()
		if a.conn != nil {
			_ = a.conn.Close()
		}
		a.mu.Unlock()
	})
	go a.serve()
	return a
}

func (a *App) serve() {
	for {
		c, err := a.l.Accept()
		if err != nil {
			return
		}
		a.mu.Lock()
		if a.conn != nil {
			_ = a.conn.Close()
		}
		a.conn = c
		var hello [12]byte
		copy(hello[:], "T5P1")
		binary.LittleEndian.PutUint16(hello[4:], uint16(a.w))
		binary.LittleEndian.PutUint16(hello[6:], uint16(a.h))
		binary.LittleEndian.PutUint16(hello[8:], 160)
		a.mu.Unlock()
		if _, err := c.Write(hello[:]); err != nil {
			continue
		}
		go a.read(c)
	}
}

// read takes echod's records off one connection until it ends.
func (a *App) read(c net.Conn) {
	r := bufio.NewReader(c)
	for {
		kind, err := r.ReadByte()
		if err != nil {
			return
		}
		switch kind {
		case 'F':
			var h [8]byte
			if _, err := io.ReadFull(r, h[:]); err != nil {
				return
			}
			f := Frame{
				X: int(binary.LittleEndian.Uint16(h[0:])), Y: int(binary.LittleEndian.Uint16(h[2:])),
				W: int(binary.LittleEndian.Uint16(h[4:])), H: int(binary.LittleEndian.Uint16(h[6:])),
			}
			f.Pix = make([]byte, f.W*f.H*4)
			if _, err := io.ReadFull(r, f.Pix); err != nil {
				return
			}
			select {
			case a.Frames <- f:
			default: // a test that does not read them
			}
		case 'B':
			var b [2]byte
			if _, err := io.ReadFull(r, b[:]); err != nil {
				return
			}
		default:
			return
		}
	}
}

// Turn ends the connection and greets the next one with a canvas w by h, as the app does when the
// tablet has been turned.
func (a *App) Turn(w, h int) {
	a.mu.Lock()
	a.w, a.h = w, h
	c := a.conn
	a.conn = nil
	a.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

// Touch sends one touch record: action is panelscreen.Down, Move or Up, in canvas pixels.
func (a *App) Touch(action, pointer, x, y int) error {
	a.mu.Lock()
	c := a.conn
	a.mu.Unlock()
	if c == nil {
		return fmt.Errorf("panelfake: nothing connected")
	}
	b := []byte{'T', byte(action), byte(pointer), byte(x), byte(x >> 8), byte(y), byte(y >> 8)}
	_, err := c.Write(b)
	return err
}

// Next waits for the next frame echod sends.
func (a *App) Next(t testing.TB) Frame {
	t.Helper()
	select {
	case f := <-a.Frames:
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("panelfake: no frame came")
		return Frame{}
	}
}
