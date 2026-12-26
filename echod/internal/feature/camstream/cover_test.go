//go:build !dot

package camstream

import (
	"context"
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/lenscover"
)

// whole reads packets up to the end of a picture.
func (c *client) whole() {
	c.t.Helper()
	for {
		if _, p := c.packet(); p[1]&0x80 != 0 {
			return
		}
	}
}

// The mute sends one black picture and then nothing. The viewer stays, and has the pictures that come
// after it on the same connection.
func TestTheMuteKeepsAViewer(t *testing.T) {
	_, addr, pics, released := server(t)
	c := dial(t, addr, "viewer", "secret")
	if code := c.play(); code != 200 {
		t.Fatalf("PLAY: %d", code)
	}
	pics <- picture(64, 48)
	c.whole()
	pics <- image.NewRGBA(image.Rect(0, 0, 64, 48))
	c.whole()
	time.Sleep(time.Second)
	pics <- picture(64, 48)
	c.whole()
	select {
	case <-released:
		t.Fatal("the camera was let go")
	default:
	}
}

// Closing the lens cover ends the connection and lets the camera go; opening it ends nothing.
func TestTheLensCoverEndsTheStream(t *testing.T) {
	f, addr, pics, released := server(t)
	if err := config.Set().CamStream().On(true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = f.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	c := dial(t, addr, "viewer", "secret")
	if code := c.play(); code != 200 {
		t.Fatalf("PLAY: %d", code)
	}
	time.Sleep(100 * time.Millisecond) // Run is listening for the cover
	lenscover.Get().Changed.Emit(false)
	pics <- picture(64, 48)
	c.whole()
	lenscover.Get().Changed.Emit(true)
	if !c.closed(5 * time.Second) {
		t.Fatal("the stream went on with the lens covered")
	}
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("the camera was not let go")
	}
}
