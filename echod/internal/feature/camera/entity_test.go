//go:build !dot && !panel

package camera

import (
	"bytes"
	"image/jpeg"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
)

// viewer is Home Assistant with a browser in front of it: a picture the same as the last is not passed
// on, more is asked for only when one has come, and the browser shows the one before the newest.
type viewer struct {
	last   []byte
	shown  []byte
	until  time.Time
	passed int
}

func (v *viewer) take(jpg []byte) error {
	v.until = time.Now().Add(streamFor)
	if !bytes.Equal(jpg, v.last) {
		v.shown, v.last = v.last, jpg
		v.passed++
	}
	return nil
}

// A camera held off for longer than a stream runs by itself: the viewer sees black, and then the room.
func TestAHeldOffStreamGoesBlackAndComesBack(t *testing.T) {
	t.Parallel()
	real := []byte("a picture of the room")
	black, err := encodeWhole(camera.BlankFrame().Image(), quality)
	if err != nil {
		t.Fatal(err)
	}
	v := &viewer{until: time.Now().Add(streamFor)}
	frames := make(chan *camera.Frame)
	done := make(chan struct{})
	enc := func(f *camera.Frame) ([]byte, error) {
		if f.Blank() {
			return black, nil
		}
		return append(real, byte(v.passed)), nil
	}
	shown := make(chan []byte)
	leave := make(chan struct{})
	go func() {
		defer close(done)
		relay(frames, func() bool {
			select {
			case shown <- v.shown:
			case <-leave:
				return false
			default:
			}
			return time.Now().Before(v.until)
		}, enc, v.take)
	}()
	send := func(f *camera.Frame) {
		t.Helper()
		select {
		case frames <- f:
		case <-done:
			t.Fatal("the stream had ended")
		case <-time.After(3 * time.Second):
			t.Fatal("the stream took no frame")
		}
	}
	see := func() []byte {
		t.Helper()
		select {
		case b := <-shown:
			return b
		case <-done:
			t.Fatal("the stream had ended")
		case <-time.After(3 * time.Second):
			t.Fatal("the stream stood still")
		}
		return nil
	}
	send(&camera.Frame{})
	send(camera.BlankFrame())
	time.Sleep(2500 * time.Millisecond)
	got := see()
	if bytes.HasPrefix(got, real) {
		t.Error("the last picture still stands with the camera off")
	}
	if img, err := jpeg.Decode(bytes.NewReader(got)); err != nil {
		t.Error("the black frame does not decode:", err)
	} else if r, g, b, _ := img.At(10, 10).RGBA(); r|g|b != 0 {
		t.Error("not black")
	}
	time.Sleep(streamFor)
	for range 2 {
		time.Sleep(streamEvery)
		send(&camera.Frame{})
	}
	if got = see(); !bytes.HasPrefix(got, real) {
		t.Error("no picture after the camera came back")
	}
	close(leave)
	<-done
}

func TestNumberedPicturesDiffer(t *testing.T) {
	jpg, err := encodeWhole(camera.BlankFrame().Image(), quality)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := numbered(jpg, 1), numbered(jpg, 2); bytes.Equal(a, b) || bytes.Equal(a, jpg) {
		t.Error("the same")
	}
	if len(numbered(nil, 1)) != 0 {
		t.Error("something of nothing")
	}
}

// Home Assistant's stream goes faster only where the JPEG encoder makes its pictures.
func TestTheStreamToHomeAssistantIsPaced(t *testing.T) {
	if streamEvery != 500*time.Millisecond || streamEveryOn(false) != streamEvery {
		t.Errorf("a board without the encoder sends a picture every %v, want 500ms", streamEvery)
	}
	if got := streamEveryOn(true); got != 100*time.Millisecond {
		t.Errorf("with the encoder, a picture every %v, want 100ms", got)
	}
}
