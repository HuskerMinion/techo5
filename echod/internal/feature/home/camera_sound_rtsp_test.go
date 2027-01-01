package home

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// A camera that sends no sound unless its picture is asked for too is heard on the second try, well
// before the full wait, and on the first the next time.
func TestASoundThatNeedsThePicture(t *testing.T) {
	prev := soundAlone
	soundAlone = 50 * time.Millisecond
	const addr = "rtsp://198.51.100.7:554/stream2"
	t.Cleanup(func() { soundAlone = prev; needsPicture.Delete(addr) })
	var asked []bool
	open := func(_ context.Context, picture bool) (io.ReadCloser, error) {
		asked = append(asked, picture)
		mine, camera := net.Pipe()
		t.Cleanup(func() { camera.Close() })
		if picture {
			go camera.Write([]byte("sound"))
		}
		return mine, nil
	}
	hear := func() int {
		for i, way := range rtspSounds(addr, open) {
			if src, _ := startSound(way, func() bool { return true }, time.Second); src != nil {
				src.Close()
				return i + 1
			}
		}
		return 0
	}
	began := time.Now()
	if way := hear(); way != 2 {
		t.Fatalf("heard by way %d, want 2", way)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("took %v: the first way was waited for in full", took)
	}
	if way := hear(); way != 1 {
		t.Errorf("the next view was heard by way %d, want 1", way)
	}
	if len(asked) != 3 || asked[0] || !asked[1] || !asked[2] {
		t.Errorf("asked with the picture: %v, want false, true, true", asked)
	}
}

// A camera that sends its sound alone is never asked for its picture for it.
func TestASoundThatComesAlone(t *testing.T) {
	const addr = "rtsp://198.51.100.8:554/stream2"
	ways := rtspSounds(addr, func(_ context.Context, picture bool) (io.ReadCloser, error) {
		mine, camera := net.Pipe()
		t.Cleanup(func() { camera.Close() })
		go camera.Write([]byte("sound"))
		return mine, nil
	})
	src, why := startSound(ways[0], func() bool { return true }, time.Second)
	if src == nil {
		t.Fatal(why)
	}
	src.Close()
	if _, ok := needsPicture.Load(addr); ok {
		t.Error("the camera is taken to need its picture asked for")
	}
}
