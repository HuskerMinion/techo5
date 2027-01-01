// Package camera serves the Show's own camera over HTTP, for Home Assistant and anything else
// on the network: a JPEG snapshot and an MJPEG stream. Home Assistant's "Generic Camera" takes the
// snapshot URL, "MJPEG IP Camera" the stream; either makes the Show a camera entity there.
//
// Both pages are off unless switched on (feature/security), and take the camera stream's login or a
// browser the setup page has let in (feature/camstream webpages.go). While either sends the camera, the
// screen shows it is being watched, as it does for the stream.
//
// The sensor runs only while a request holds it, and stops a few seconds after the last one, so
// a device nobody is watching has its camera off — and the mute button keeps it off entirely.
package camera

import (
	"context"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/camstream"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/jpegenc"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

func init() {
	component.Register(component.Network, Get(), component.Order(70))
	Get().register()
}

const (
	// quality is the JPEG quality for both, on every board but those that send full-size pages.
	quality = 85
	// qualityFull is the full-size pages' (fullPages: the 2nd gen Show 5 on a mainline kernel, and the
	// 2nd gen Show 8 with its JPEG encoder) where the cores encode them: every picture sent is the
	// sensor's full size (encodeFrame), so the stream is as sharp as a still.
	qualityFull = 90

	// qualityEncoder and encoderFPS are the full-size pages' quality and most pictures a second where the
	// JPEG encoder makes them (hwEncode). The encoder frees the cores of the encode, not of developing
	// the frame, so uncapped a viewer took 14 to 23 pictures a second (a dark room, a lit one), 60 to
	// 140 Mbit/s and two and a half to nearly four cores. At these a viewer of the armv7 daemon takes
	// about one and a half times the CPU of the half-size page on the cores (a little more than it on
	// arm64), at twice the resolution and some 10 Mbit/s in a lit room.
	qualityEncoder = 80
	encoderFPS     = 7

	// snapshotWait bounds a snapshot request: sensor start plus a frame or two.
	snapshotWait = 8 * time.Second
)

type Feature struct{}

var shared = &Feature{}

func Get() *Feature { return shared }

func (f *Feature) Name() string { return "camera" }

// register puts the camera's pages on the device's web port (feature/web), which is open while any
// of its pages is switched on and shut when none is. A device with no camera registers nothing here
// and still has the port for the pages it does have.
func (f *Feature) register() {
	web.Handle("/camera.jpg", "Camera", cameraOpen, guarded(f.snapshot))
	web.Handle("/camera.mjpeg", "", cameraOpen, guarded(f.stream))
	f.registerScreen()
}

// cameraOpen is the switch and the hardware together, asked at the moment of the request: the device
// nodes are looked for then rather than when the daemon starts, since this runs before the rest of
// the daemon has touched anything.
func cameraOpen() bool { return config.Get().Security.Camera && camera.Available() }

// guarded asks for the camera's login. The handlers mark the camera watched themselves, once there is
// a picture to send: a request refused for the mute or the lens cover lights nothing.
func guarded(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The generation before the login: a login saved while this one is checked ends it too.
		gen := camstream.PageGen()
		if !camstream.PageAllowed(w, r) {
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), pageGenKey{}, gen)))
	}
}

// pageGenKey carries the page generation guarded read into the handler.
type pageGenKey struct{}

// fullPages is whether the camera pages send full-size pictures (encodeFrame): the 2nd gen Show 5 on
// a mainline kernel, where it was tried and its cores keep up, and the 2nd gen Show 8 where its kernel
// has the JPEG encoder (hwEncode). Every other board sends the half-size picture and the full-size still
// at quality, as before; a Show 8 without the encoder too, whose 2112x1568 frame would be about four
// times the work on the cores per viewer.
var fullPages = fullPagesOn(layout.CronosMainline(), hwEncode)

func fullPagesOn(cronosMainline, hwEncode bool) bool { return cronosMainline || hwEncode }

// hwEncode is whether the pages' JPEGs are encoded on the 2nd gen Show 8's JPEG encoder: its mainline
// kernel, with the encoder there (mtk-jpeg-enc). No other board looks for it.
var hwEncode = layout.AthenaMainline() && jpegenc.Available()

// hwSameSize is whether the JPEG encoder makes the pages' and Home Assistant's pictures at the sizes and the
// quality the cores make them: the 1st gen Show 5 on its mainline kernel, with the encoder there. It is the
// cores' time that is saved, so nothing is made bigger or more often for it.
var hwSameSize = layout.CheckersMainline() && jpegenc.Available()

// onEncoder is a picture made by enc on the JPEG encoder; ok is false if it failed, for the cores.
func onEncoder(enc func() ([]byte, error)) (jpeg []byte, ok bool) {
	b, err := enc()
	if err != nil {
		hwFailure(err, time.Now())
		return nil, false
	}
	return b, true
}

// encode is a streamed frame: at the sensor's full size where fullPages, where viewers of the same
// frame share one encode (the last one is kept, and a second viewer asking for it while it is being
// made waits for it); elsewhere the half-size picture.
func encode(f *camera.Frame) ([]byte, error) {
	if raw, ok := any(f).(interface{ RawJPEG() []byte }); ok && len(raw.RawJPEG()) > 0 {
		return raw.RawJPEG(), nil
	}
	if !fullPages {
		return encodeHalf(f)
	}
	encoded.mu.Lock()
	defer encoded.mu.Unlock()
	if encoded.frame == f {
		return encoded.jpg, nil
	}
	b, err := encodeFrame(f)
	if err != nil {
		return nil, err
	}
	encoded.frame, encoded.jpg = f, b
	return b, nil
}

// encodeHalf is a streamed frame's half-size picture at quality. The Show 5 1st gen has it made by the JPEG
// encoder (hwSameSize), else encodes it in strips across its cores (encodeStripes) to keep the live picture
// fresh; every other board but the 2nd gen Show 5 sends it as one encode, as before.
func encodeHalf(f interface{ Image() *image.RGBA }) ([]byte, error) {
	img := f.Image()
	if hwSameSize && jpegenc.Fits(img.Bounds()) {
		if b, ok := onEncoder(func() ([]byte, error) { return jpegenc.Encode(img, quality) }); ok {
			return b, nil
		}
	}
	if layout.Checkers() {
		return encodeStripes(img, quality)
	}
	return encodeWhole(img, quality)
}

// Native Checkers mode is opt-in. The ordinary MJPEG URL remains the established
// fast half-size stream, including for Home Assistant and other existing clients.
// Only the first-generation Echo Show 5's /camera.mjpeg?size=full uses 1280x720.
const nativeFPS = 14

func wantsNativeFrames(r *http.Request) bool {
	return layout.Checkers() && r.URL.Query().Get("size") == "full"
}

func nativeInterval(enabled bool, fallback time.Duration) time.Duration {
	if enabled {
		return time.Second / nativeFPS
	}
	return fallback
}

// Cache each full-size JPEG by its source frame. Multiple viewers must not
// independently demosaic and compress the same Bayer frame.
var nativeEncoded struct {
	mu      sync.Mutex
	frame   *camera.Frame
	jpg     []byte
	viewers int // full-size streams open: the last to close lets go of the frame and its JPEG
}

// nativeViewer counts a full-size stream for as long as it is open, and returns its close. The last to
// close drops the cached frame and JPEG, a few megabytes on a board with little memory.
func nativeViewer() func() {
	nativeEncoded.mu.Lock()
	nativeEncoded.viewers++
	nativeEncoded.mu.Unlock()
	return func() {
		nativeEncoded.mu.Lock()
		defer nativeEncoded.mu.Unlock()
		if nativeEncoded.viewers--; nativeEncoded.viewers == 0 {
			nativeEncoded.frame, nativeEncoded.jpg = nil, nil
		}
	}
}

func encodeNative(f *camera.Frame) ([]byte, error) {
	// Keep lookup and encode under one lock: different viewers asking for the
	// same frame share the cached JPEG, while concurrent new frames serialize.
	nativeEncoded.mu.Lock()
	defer nativeEncoded.mu.Unlock()
	if nativeEncoded.frame == f {
		return nativeEncoded.jpg, nil
	}
	jpg, ok := encodeSameSize(f)
	if !ok {
		var err error
		if jpg, err = encodeStripes(f.Full(), quality); err != nil {
			return nil, err
		}
	}
	nativeEncoded.frame, nativeEncoded.jpg = f, jpg
	return jpg, nil
}

// encodeSameSize is a frame at the sensor's size and at quality from the JPEG encoder; ok is false where
// hwSameSize is not, for the black frame of a stopped sensor, and where the encoder failed it.
func encodeSameSize(f *camera.Frame) (jpeg []byte, ok bool) {
	if !hwSameSize || f.Blank() {
		return nil, false
	}
	return onEncoder(func() ([]byte, error) { return encodeOnEncoder(f, quality) })
}

// stillFrame is a frame for a still: the next frame.
func stillFrame(ctx context.Context) (*camera.Frame, error) {
	return camera.Get().Snapshot(ctx)
}

// encodeStill is a still's JPEG: by encodeFrame where fullPages, else at full size and quality, by the JPEG
// encoder (encodeSameSize) or developed (Full) and encoded on the cores.
func encodeStill(f *camera.Frame) ([]byte, error) {
	if raw, ok := any(f).(interface{ RawJPEG() []byte }); ok && len(raw.RawJPEG()) > 0 {
		return raw.RawJPEG(), nil
	}
	if fullPages {
		return encodeFrame(f)
	}
	if b, ok := encodeSameSize(f); ok {
		return b, nil
	}
	return encodeFull(f)
}

// encodeFull is a still at the sensor's own size, at quality.
func encodeFull(f interface{ Full() *image.RGBA }) ([]byte, error) {
	return encodeWhole(f.Full(), quality)
}

var encoded struct {
	mu    sync.Mutex
	frame *camera.Frame
	jpg   []byte
}

// encodeFrame is a frame, streamed or still, as a JPEG where fullPages. On the 2nd gen Show 8 with its
// JPEG encoder (hwEncode), the GPU develops it at full size into a buffer of its own that the encoder
// reads in place (inPlaceEncoders, encodeOnGPU), so its pixels never pass through the cores. Where the
// GPU can't, the cores develop it straight into the encoder's YUYV buffer (FullYUYV), as before. Either
// way the encoder makes the JPEG at qualityEncoder: a fraction of the time, and of the power, the cores
// take to encode it. Elsewhere, or if the encoder fails a picture, it is developed on the cores (Full)
// and encoded in strips across them (encodeStripes) at qualityFull.
//
// The black frame of a stopped sensor has no size for the encoder, and goes the cores' way quietly. A
// failing encoder is logged once a minute at most, and left alone a minute by jpegenc (ErrBackingOff).
func encodeFrame(f *camera.Frame) ([]byte, error) {
	if hwEncode && !f.Blank() {
		for _, enc := range inPlaceEncoders {
			if b, ok := enc(f); ok {
				return b, nil
			}
		}
		b, err := encodeOnEncoder(f, qualityEncoder)
		if err == nil {
			return b, nil
		}
		hwFailure(err, time.Now())
	}
	return encodeStripes(f.Full(), qualityFull)
}

// inPlaceEncoders make a frame's JPEG on the encoder without the cores touching its pixels, tried in
// order before encodeOnEncoder; ok is false to go on to the next, and then to encodeOnEncoder.
var inPlaceEncoders = []func(f *camera.Frame) (jpeg []byte, ok bool){encodeOnGPU}

// gpuFrame is a frame the GPU can develop into a buffer the encoder reads in place: the Show's
// (camera.Frame.GPUYUYV).
type gpuFrame interface {
	GPUYUYV() (fd, stride, w, h int, ok bool)
}

// gpuPipe keeps a frame's development on the GPU and its encode together, one frame at a time: the
// GPU's buffer is reused by the next development. gpuRest is until when frames are left to the cores
// after the GPU or the encoder could not take one, so a path that fails costs a frame a minute at most.
var (
	gpuPipe sync.Mutex
	gpuRest time.Time
)

// gpuRestFor is how long frames go the cores' way after the GPU's path failed one.
const gpuRestFor = time.Minute

// encodeDMABuf is the encoder reading a picture from a dmabuf; tests replace it.
var encodeDMABuf = jpegenc.EncodeDMABuf

// encodeOnGPU is a frame developed by the GPU and encoded in place by the JPEG encoder at
// qualityEncoder. ok is false where the GPU does not develop it (no GPU helper, or it failed) or the
// encoder fails it (logged once a minute at most), and for gpuRestFor after either, for
// encodeOnEncoder.
func encodeOnGPU(f *camera.Frame) ([]byte, bool) {
	g, ok := any(f).(gpuFrame)
	if !ok {
		return nil, false
	}
	return encodeGPUFrame(g, time.Now)
}

func encodeGPUFrame(g gpuFrame, now func() time.Time) ([]byte, bool) {
	gpuPipe.Lock()
	defer gpuPipe.Unlock()
	if now().Before(gpuRest) {
		return nil, false
	}
	fd, stride, w, h, ok := g.GPUYUYV()
	if !ok {
		gpuRest = now().Add(gpuRestFor)
		return nil, false
	}
	b, err := encodeDMABuf(fd, w, h, stride, qualityEncoder)
	if err != nil {
		gpuRest = now().Add(gpuRestFor)
		warnOnceAMinute(&gpuWarned, err, now(), "camera: hardware jpeg of the GPU's picture failed, developing on the cores")
		return nil, false
	}
	return b, true
}

// hwWarned and gpuWarned are when a failing encoder was last logged, on its own and reading the
// GPU's picture.
var hwWarned, gpuWarned atomic.Int64

// hwFailure logs a picture the encoder failed, once a minute at most, and not the pictures refused while
// jpegenc backs off after it; it reports whether it logged.
func hwFailure(err error, now time.Time) bool {
	return warnOnceAMinute(&hwWarned, err, now, "camera: hardware jpeg failed, encoding on the cores")
}

// warnOnceAMinute logs msg with err, once a minute at most since last, and not for a picture refused
// while jpegenc backs off; it reports whether it logged.
func warnOnceAMinute(last *atomic.Int64, err error, now time.Time, msg string) bool {
	if errors.Is(err, jpegenc.ErrBackingOff) {
		return false
	}
	at := last.Load()
	if now.UnixNano()-at < int64(time.Minute) || !last.CompareAndSwap(at, now.UnixNano()) {
		return false
	}
	slog.Warn(msg, "err", err)
	return true
}

// yuyvFrame is a frame the cores can develop straight into YUYV: the Show's.
type yuyvFrame interface {
	Dims() (w, h int)
	FullYUYV(dst []byte) bool
}

// encodeOnEncoder is a frame as a JPEG at quality made by the JPEG encoder.
func encodeOnEncoder(f *camera.Frame, quality int) ([]byte, error) {
	y, ok := any(f).(yuyvFrame)
	if !ok {
		return jpegenc.Encode(f.Full(), quality)
	}
	w, h := y.Dims()
	developed := false
	b, err := jpegenc.EncodeYUYV(w, h, quality, func(dst []byte) { developed = y.FullYUYV(dst) })
	if err == nil && !developed {
		return nil, errors.New("the frame has no picture to develop")
	}
	return b, err
}

// pageInterval is the least time between two pictures of a page stream: 1/encoderFPS where the JPEG
// encoder makes them, none elsewhere, where the stream goes as fast as the encode and the viewer let it.
func pageInterval(hwEncode bool) time.Duration {
	if hwEncode {
		return time.Second / encoderFPS
	}
	return 0
}

// pageDue is whether a frame goes out on a page stream: once the interval has passed since the last
// one, and always the black frame of a sensor that stopped, which ends the stream.
func pageDue(last, now time.Time, interval time.Duration, blank bool) bool {
	return blank || now.Sub(last) >= interval
}

// snapshot answers with the next frame.
func (f *Feature) snapshot(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), snapshotWait)
	defer cancel()
	fr, err := stillFrame(ctx)
	if err != nil {
		slog.Warn("camera snapshot", "err", err)
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer camstream.PageWatching()() // only a picture that goes out lights the dot
	b, err := encodeStill(fr)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
}

// stream sends frames as they come until the client hangs up.
func (f *Feature) stream(w http.ResponseWriter, r *http.Request) {
	release, err := camera.Get().Acquire()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer release()
	defer camstream.PageWatching()()
	// A new login or the lens cover ends the stream (camstream.PageGen), counted from before the login.
	gen, ok := r.Context().Value(pageGenKey{}).(uint64)
	if !ok {
		gen = camstream.PageGen()
	}
	const boundary = "techo5frame"
	frames := make(chan *camera.Frame, 1)
	// The client is slower than the sensor: skip, never queue, but end on the newest frame.
	cancel := camera.Get().ListenLatest(frames)
	defer cancel()
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+boundary)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	check := time.NewTicker(time.Second)
	defer check.Stop()
	native := wantsNativeFrames(r)
	if native {
		defer nativeViewer()()
	}
	interval := nativeInterval(native, pageInterval(hwEncode))
	var last time.Time
	for {
		select {
		case <-r.Context().Done():
			return
		case <-check.C:
			if camstream.PageGen() != gen {
				return
			}
		case fr := <-frames:
			if camstream.PageGen() != gen {
				return
			}
			// Too soon: skipped, never held, as the sensor sends the next soon enough.
			if !pageDue(last, time.Now(), interval, fr.Blank()) {
				continue
			}
			last = time.Now()
			var b []byte
			var err error
			if native && !fr.Blank() {
				b, err = encodeNative(fr)
			} else {
				b, err = encode(fr)
			}
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "--%s\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", boundary, len(b)); err != nil {
				return
			}
			if _, err := w.Write(b); err != nil {
				return
			}
			if _, err := fmt.Fprint(w, "\r\n"); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
			// The sensor stopped (the mute): its black frame is shown, and the page is done, so
			// the dot goes out; a reconnect is refused while it stays off.
			if fr.Blank() {
				return
			}
		}
	}
}
