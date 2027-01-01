//go:build unix

package addonapi

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A Call whose write fails partway over a socket — here a daemon that takes a few bytes of the frame
// and then stops reading, so the write's deadline passes — leaves the connection's framing broken.
// The client ends there: Done closes, the next Call finds ErrClosed instead of writing a frame onto
// the half of one, and the socket is closed so the daemon sees the add-on go.
func TestASocketWriteFailureEndsTheClient(t *testing.T) {
	was := callWriteWithin
	callWriteWithin = 200 * time.Millisecond
	t.Cleanup(func() { callWriteWithin = was })

	dir, err := os.MkdirTemp("", "aapi")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	daemonSaw := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			daemonSaw <- err
			return
		}
		defer conn.Close()
		b, _, err := ReadFrame(conn, MaxMessage)
		if err != nil {
			daemonSaw <- err
			return
		}
		var req Request
		_ = Unmarshal(b, &req)
		raw, _ := Marshal(Welcome{API: Version, Addon: "sock", Device: Device{Family: "panel", Language: "en"}})
		b, _ = Marshal(Response{ID: req.ID, OK: true, Result: raw})
		if err := WriteFrame(conn, b); err != nil {
			daemonSaw <- err
			return
		}
		// Take the next frame's length and a few bytes, then stop reading until the client is
		// past its deadline; then read on to see how the connection ends.
		head := make([]byte, 16)
		if _, err := io.ReadFull(conn, head); err != nil {
			daemonSaw <- err
			return
		}
		time.Sleep(4 * callWriteWithin)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err = io.Copy(io.Discard, conn)
		daemonSaw <- err
	}()

	raw, err := net.Dial("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	uc := raw.(*net.UnixConn)
	_ = uc.SetWriteBuffer(4096) // so a big frame cannot all sit in the kernel's buffers
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := newClient(ctx, uc)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	big := map[string]string{"pad": strings.Repeat("x", MaxImageMessage-8<<10)}
	if err := c.Call(ctx, OpTimerList, big, nil); err == nil {
		t.Fatal("a Call whose frame the daemon stopped reading succeeded")
	}
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the client did not end after a write failed partway")
	}
	if err := c.Call(ctx, OpTimerList, nil, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("a Call after the failed write: %v, want ErrClosed", err)
	}
	select {
	case err := <-daemonSaw:
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			t.Errorf("the daemon was left waiting on the rest of the frame: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the daemon never saw the connection end")
	}
}
