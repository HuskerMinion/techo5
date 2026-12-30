// Package h264enc encodes the camera's pictures as H.264 in techo5-h264 (tools/h264), a small helper
// built on Cisco's openh264, for the camera stream (feature/camstream): recorders that take only H.264
// from an ONVIF camera, UniFi Protect among them, do not take the RTP/JPEG the stream sends without it.
//
// None of the boards' kernels this runs on offer their video encoder to Linux (the MT8163's is driven
// from Android's closed libraries), so the encode is on a core: openh264's NEON code, kept in its own
// process so the daemon stays pure Go and a fault in the encoder ends only the helper. Unlike
// techo5-jpeg it is started once per stream, not per picture: an H.264 stream is a run of pictures that
// each lean on the last.
package h264enc

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

// helperPath is where the root filesystem puts the helper (tools/linux/deploy-rootfs.sh); TECHO5_H264
// names another, for a test daemon or the tests.
var helperPath = "/usr/local/bin/techo5-h264"

func path() string {
	if p := os.Getenv("TECHO5_H264"); p != "" {
		return p
	}
	return helperPath
}

// Available is whether there is a helper to encode with.
func Available() bool {
	st, err := os.Stat(path())
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

// maxSide is the widest and tallest picture the helper takes.
const maxSide = 2048

// pictureWait bounds one picture's encode: a few milliseconds is usual, so this is a helper that has
// stopped answering.
var pictureWait = 5 * time.Second

// Settings are what the stream is encoded at.
type Settings struct {
	FPS      int // pictures a second the stream is meant to carry, for the rate control
	Kbps     int // the bitrate aimed at
	KeyEvery int // a keyframe every this many pictures, at most
	// Preprocess is openh264's preprocessing, a sum of 1 (denoise), 2 (background detection), 4
	// (adaptive quantization) and 8 (scene change detection).
	Preprocess int
}

// Encoder is one running helper.
type Encoder struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr *bytes.Buffer
	buf    []byte

	mu     sync.Mutex
	closed bool
}

var errClosed = errors.New("h264enc: the encoder is closed")

// Start starts the helper.
func Start(s Settings) (*Encoder, error) {
	cmd := exec.Command(path(), strconv.Itoa(s.FPS), strconv.Itoa(s.Kbps), strconv.Itoa(s.KeyEvery), strconv.Itoa(s.Preprocess))
	confine(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &limited{b: &stderr, max: 4096}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Encoder{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 256<<10), stderr: &stderr}, nil
}

// Encode is a picture as one access unit, Annex B, and whether it is a keyframe; key asks for one. An
// empty access unit with no error is a picture the rate control skipped. An error ends the encoder.
func (e *Encoder) Encode(img image.Image, key bool) ([]byte, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, false, errClosed
	}
	if err := e.send(img, key); err != nil {
		return nil, false, e.fail(err)
	}
	timer := time.AfterFunc(pictureWait, func() { _ = e.cmd.Process.Kill() })
	defer timer.Stop()
	var hdr [12]byte
	if _, err := io.ReadFull(e.out, hdr[:]); err != nil {
		return nil, false, e.fail(err)
	}
	n := binary.LittleEndian.Uint32(hdr[4:])
	if string(hdr[:4]) != "T5H1" || n > 16<<20 {
		return nil, false, e.fail(errors.New("not an access unit header"))
	}
	au := make([]byte, n)
	if _, err := io.ReadFull(e.out, au); err != nil {
		return nil, false, e.fail(err)
	}
	return au, hdr[8]&1 != 0, nil
}

// send writes one picture to the helper: RGBA as it is, a 4:2:0 YCbCr picture as its planes, anything
// else drawn into RGBA first. An odd width or height loses its last column or row.
func (e *Encoder) send(img image.Image, key bool) error {
	b := img.Bounds()
	w, h := b.Dx()&^1, b.Dy()&^1
	if w < 16 || h < 16 || w > maxSide || h > maxSide {
		return fmt.Errorf("a %dx%d picture", b.Dx(), b.Dy())
	}
	var format byte
	var flags byte
	if key {
		flags = 1
	}
	if y, ok := img.(*image.YCbCr); ok && y.SubsampleRatio == image.YCbCrSubsampleRatio420 {
		format = 2
		e.buf = e.buf[:0]
		for row := 0; row < h; row++ {
			off := y.YOffset(b.Min.X, b.Min.Y+row)
			e.buf = append(e.buf, y.Y[off:off+w]...)
		}
		for _, plane := range [][]byte{y.Cb, y.Cr} {
			for row := 0; row < h/2; row++ {
				off := y.COffset(b.Min.X, b.Min.Y+2*row)
				e.buf = append(e.buf, plane[off:off+w/2]...)
			}
		}
	} else {
		format = 1
		rgba, ok := img.(*image.RGBA)
		if !ok {
			rgba = image.NewRGBA(image.Rect(0, 0, w, h))
			draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
			b = rgba.Bounds()
		}
		e.buf = e.buf[:0]
		for row := 0; row < h; row++ {
			off := rgba.PixOffset(b.Min.X, b.Min.Y+row)
			e.buf = append(e.buf, rgba.Pix[off:off+4*w]...)
		}
	}
	var hdr [12]byte
	copy(hdr[:], "T5V1")
	hdr[4], hdr[5] = format, flags
	binary.LittleEndian.PutUint16(hdr[6:], uint16(w))
	binary.LittleEndian.PutUint16(hdr[8:], uint16(h))
	if _, err := e.in.Write(hdr[:]); err != nil {
		return err
	}
	_, err := e.in.Write(e.buf)
	return err
}

// fail ends the helper after an error, and says what it said.
func (e *Encoder) fail(err error) error {
	e.stop()
	if msg := bytes.TrimSpace(e.stderr.Bytes()); len(msg) > 0 {
		return fmt.Errorf("techo5-h264: %w: %s", err, msg)
	}
	return fmt.Errorf("techo5-h264: %w", err)
}

// Close ends the helper.
func (e *Encoder) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.closed {
		e.stop()
	}
}

// stop ends the helper; e.mu is held.
func (e *Encoder) stop() {
	e.closed = true
	_ = e.in.Close()
	timer := time.AfterFunc(time.Second, func() { _ = e.cmd.Process.Kill() })
	_ = e.cmd.Wait()
	timer.Stop()
}

// limited keeps the first max bytes written to it, so a helper that says too much costs nothing.
type limited struct {
	mu  sync.Mutex
	b   *bytes.Buffer
	max int
}

func (l *limited) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if room := l.max - l.b.Len(); room > 0 {
		l.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
