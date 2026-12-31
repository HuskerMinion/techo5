package camera

import (
	"context"
	"encoding/binary"
	"log/slog"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/proto"

	"github.com/HuskerMinion/techo5/echod/internal/feature/camstream"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// The ESPHome camera entity. The library has no camera domain, so this feature describes the
// entity itself (component.Describer puts it ahead of the library's list) and answers the image
// requests: Home Assistant asks for a single picture for the entity's still, and for a stream
// while someone is watching, re-asking every few seconds for as long as they do.

const (
	// objectID is the entity's identifier: camera.<device>_camera in Home Assistant.
	objectID = "camera"

	// chunk is how much JPEG goes in one CameraImageResponse; ESPHome sends 1 KiB pieces.
	chunk = 1024

	// streamFor is how long one stream request keeps frames flowing; Home Assistant renews it
	// well inside that while the stream is open.
	streamFor = 5 * time.Second

	// streamEvery paces the stream: the API link also carries voice, and the receiver is a
	// browser thumbnail, not a monitor.
	streamEvery = 500 * time.Millisecond
)

// key is the entity key, the library's FNV-1 of the object id.
func key(s string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h *= 16777619
		h ^= uint32(s[i])
	}
	return h
}

// DescribesEntities marks the feature as a component.Describer.
func (f *Feature) DescribesEntities() {}

// Handle answers the entity list and the image requests.
func (f *Feature) Handle(ctx context.Context, c *esphome.Conn, msg proto.Message) error {
	switch m := msg.(type) {
	case *api.ListEntitiesRequest:
		if !camera.Available() {
			return nil
		}
		return c.Send(&api.ListEntitiesCameraResponse{
			ObjectId: objectID,
			Key:      key(objectID),
			Name:     "Camera",
			Icon:     "mdi:camera",
		})
	case *api.CameraImageRequest:
		if !camera.Available() {
			return nil
		}
		if m.GetStream() {
			f.streamTo(c)
		} else if m.GetSingle() {
			safe.Go("camera entity: still", func() { f.single(c) })
		}
	}
	return nil
}

// sender is where a picture goes: a connection (*esphome.Conn).
type sender interface{ Send(proto.Message) error }

// turns is the connections with a picture on its way, each with its lock and how many hold it or wait for it.
var turns = struct {
	mu sync.Mutex
	of map[sender]*turn
}{of: map[sender]*turn{}}

type turn struct {
	mu    sync.Mutex
	users int
}

// takeTurn waits until no other picture is on its way to c, and returns what ends this one's turn.
func takeTurn(c sender) (end func()) {
	turns.mu.Lock()
	t := turns.of[c]
	if t == nil {
		t = &turn{}
		turns.of[c] = t
	}
	t.users++
	turns.mu.Unlock()
	t.mu.Lock()
	return func() {
		t.mu.Unlock()
		turns.mu.Lock()
		defer turns.mu.Unlock()
		if t.users--; t.users == 0 {
			delete(turns.of, c)
		}
	}
}

// send ships one JPEG in chunks, the last marked done. One picture at a time goes to a connection: Home
// Assistant joins the chunks by the entity's key alone, so those of a still and of a streamed frame sent at
// the same time came out as one broken picture.
func send(c sender, jpg []byte) error {
	defer takeTurn(c)()
	k := key(objectID)
	for off := 0; off < len(jpg); off += chunk {
		end := off + chunk
		if end > len(jpg) {
			end = len(jpg)
		}
		if err := c.Send(&api.CameraImageResponse{Key: k, Data: jpg[off:end], Done: end == len(jpg)}); err != nil {
			return err
		}
	}
	return nil
}

// single answers one still.
func (f *Feature) single(c *esphome.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), snapshotWait)
	defer cancel()
	fr, err := stillFrame(ctx)
	if err != nil {
		slog.Warn("camera entity: still", "err", err)
		return
	}
	jpg, err := encodeStill(fr)
	if err != nil {
		return
	}
	defer camstream.HomeAssistantWatching()()
	if err := send(c, jpg); err != nil {
		slog.Debug("camera entity: send", "err", err)
	}
}

// streams is the connections being streamed to, each with its deadline.
type streamState struct {
	mu    sync.Mutex
	until map[*esphome.Conn]time.Time
}

var streams = streamState{until: map[*esphome.Conn]time.Time{}}

// streamTo starts, or extends, a stream to c.
func (f *Feature) streamTo(c *esphome.Conn) {
	streams.mu.Lock()
	_, running := streams.until[c]
	streams.until[c] = time.Now().Add(streamFor)
	streams.mu.Unlock()
	if running {
		return
	}
	safe.Go("camera entity: stream", func() { f.pump(c) })
}

// pump sends frames to c until its deadline passes or the connection is gone.
func (f *Feature) pump(c *esphome.Conn) {
	// Running out of time is checked and the entry removed in one step: done apart, a renewal landing
	// between the two saw the stream still running, started nothing, and was then wiped, and the
	// picture in Home Assistant froze.
	expired := false
	defer func() {
		if expired {
			return
		}
		streams.mu.Lock()
		delete(streams.until, c)
		streams.mu.Unlock()
	}()
	release, err := camera.Get().Acquire()
	if err != nil {
		slog.Warn("camera entity: stream", "err", err)
		return
	}
	defer release()
	defer camstream.HomeAssistantWatching()()
	frames := make(chan *camera.Frame, 1)
	cancel := camera.Get().ListenLatest(frames)
	defer cancel()
	relay(frames, func() bool {
		streams.mu.Lock()
		defer streams.mu.Unlock()
		if time.Now().After(streams.until[c]) {
			delete(streams.until, c)
			expired = true
		}
		return !expired
	}, encode, func(jpg []byte) error { return send(c, jpg) })
}

// relay sends frames for as long as they are wanted. While the camera is held off (the mute, the lens
// cover) its black frame goes again every second, a little different each time. Home Assistant asks for
// more only once it has had a picture, and passes on only one that differs from the last; a browser shows
// one only when the next arrives. Sent once, the black frame left the last real picture standing, and the
// stream ran out: nothing came back when the camera did.
func relay(frames <-chan *camera.Frame, wanted func() bool, encode func(*camera.Frame) ([]byte, error), send func([]byte) error) {
	last := time.Time{}
	var black []byte
	for n := uint32(0); wanted(); {
		select {
		case fr := <-frames:
			// The black frame of a sensor that stopped always goes: no other follows it.
			if time.Since(last) < streamEvery && !fr.Blank() {
				continue
			}
			jpg, err := encode(fr)
			if err != nil {
				return
			}
			if err := send(jpg); err != nil {
				return
			}
			last, black = time.Now(), nil
			if fr.Blank() {
				black = jpg
			}
		case <-time.After(blackEvery):
			if black == nil {
				continue
			}
			n++
			if err := send(numbered(black, n)); err != nil {
				return
			}
		}
	}
}

// blackEvery is how often the black frame goes again: inside streamFor, with room.
const blackEvery = time.Second

// numbered is a JPEG with n in a comment of its own: the same picture, another file.
func numbered(jpg []byte, n uint32) []byte {
	if len(jpg) < 2 {
		return jpg
	}
	out := append(make([]byte, 0, len(jpg)+8), jpg[:2]...)
	out = append(out, 0xFF, 0xFE, 0, 6)
	out = binary.BigEndian.AppendUint32(out, n)
	return append(out, jpg[2:]...)
}
