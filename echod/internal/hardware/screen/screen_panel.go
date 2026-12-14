//go:build panel

// Package screen owns the panel of a device with a screen. On a TECHO5 Panel that is the app's surface:
// the canvas is the size the app asked for (lib/panelscreen), at most a Skylight's width (1920 pixels)
// so layouts draw at native sharpness on 1080p panels, and Present sends the rectangle that changed
// since the last frame rather than the whole of it. The app scales the canvas to the tablet's own
// pixels.
//
// A tablet stood on end asks for a canvas taller than it is wide (portrait_panel.go): pages are then
// drawn on a band of the tablet's landscape shape across its middle, and the one page that has a tall
// layout on the whole of it.
package screen

import (
	"bytes"
	"fmt"
	"image"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu"
	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"
)

// BacklightMax is the top of the brightness the app is asked for.
const BacklightMax = 255

// SkylightUnderFloor is the Skylight's (screen.go); a panel is none.
var SkylightUnderFloor = func() bool { return false }

// Device is the app's surface, seen as a framebuffer.
type Device struct {
	// sent is the connection the last frame went down: a new one is an app whose surface starts
	// blank, so it gets the whole canvas.
	sent    *panelscreen.Conn
	density int
	// canvas is the app's surface, the size its hello asked for. Stood on end, pages are drawn on
	// portrait.band and Present copies that into it (portrait_panel.go).
	canvas   *image.RGBA
	portrait portrait

	// prev is what the app was last sent, so a frame sends only what differs: a clock that ticks
	// changes a few rows, and the whole canvas at Show 8 size is 4 MB a frame.
	prev []byte

	// filter is laid over every row on its way to the app (SetFilter, filter.go), as on an Echo's
	// panel: a skin's one color reaches the app's surface the same way.
	filter rowFilter

	// dialFailed is when Present last found no app to send to (nil for never), so Wants asks for a
	// frame to dial with only every wantRedial. Kept from time.Now with its monotonic reading: a step
	// back of the wall clock does not hold the redials off until the clock catches up again.
	dialFailed atomic.Pointer[time.Time]
}

// wantRedial is how often Wants asks for a frame while no app is connected: each Present then dials
// the app for up to panelscreen.DialWait holding its lock, too much to do every frame of a still clock.
const wantRedial = 5 * time.Second

// Open connects to the app and makes a canvas the size it asked for.
func Open() (*Device, error) {
	c, err := panelscreen.Get()
	if err != nil {
		return nil, fmt.Errorf("screen: %w", err)
	}
	d := &Device{density: c.Density}
	d.fit(c.W, c.H)
	return d, nil
}

// Size is the size of what is drawn on (Canvas): the canvas the app asked for, or on a tablet stood on
// end the band across it, unless the frame in hand is a tall page (SetTall).
func (d *Device) Size() (w, h int) {
	c := d.Canvas()
	return c.Rect.Dx(), c.Rect.Dy()
}

// Pages is one: the app shows a frame once it has all of it, so nothing tears.
func (d *Device) Pages() int { return 1 }

// Canvas is what to draw on. Present shows it. On a tablet stood on end it is the band, or for a tall
// page (SetTall) the whole surface.
func (d *Device) Canvas() *image.RGBA {
	if p := &d.portrait; p.band != nil && !p.tall {
		return p.band
	}
	return d.canvas
}

func (d *Device) String() string {
	s := fmt.Sprintf("panel app surface, %dx%d canvas, %d dpi", d.canvas.Rect.Dx(), d.canvas.Rect.Dy(), d.density)
	if b := d.portrait.band; b != nil {
		s += fmt.Sprintf(", pages on a %dx%d band", b.Rect.Dx(), b.Rect.Dy())
	}
	return s
}

// SetFilter lays f over every row of the canvas on its way to the app, as on an Echo's panel
// (screen.go); nil takes it off. The canvas itself is not touched.
func (d *Device) SetFilter(name string, f func(row []byte, y int)) { d.filter.set(name, f) }

// source is what Present sends: the canvas, or the canvas through the filter. On a tablet stood on end
// the filter is over what was drawn on, the band or the whole, made for that size; a band is then set
// into the surface between its two bands of color (compose).
func (d *Device) source() *image.RGBA {
	if p := &d.portrait; p.band != nil && !p.tall {
		return d.compose(d.filter.over(p.band), d.filter.f != nil)
	}
	return d.filter.over(d.canvas)
}

// Settle is for the same calls as on an Echo's panel (screen.go): Present here is done when it returns.
func (d *Device) Settle() error { return nil }

// Wants is whether the app needs a frame though nothing on the canvas changed: one connected since the
// last frame went, whose surface starts blank, or none connected, which Present dials, at most every
// wantRedial. The display's frame loop, which skips the frames of a clock that has not changed,
// presents then all the same.
func (d *Device) Wants() bool {
	c := panelscreen.Current()
	if c == nil {
		failed := d.dialFailed.Load()
		return failed == nil || time.Since(*failed) >= wantRedial
	}
	return c != d.sent
}

// Present sends the smallest rectangle holding every pixel that changed, after the filter.
func (d *Device) Present() error {
	img := d.source()
	w, h, stride := img.Rect.Dx(), img.Rect.Dy(), img.Stride
	c, err := panelscreen.Get()
	if err != nil {
		now := time.Now()
		d.dialFailed.Store(&now)
		return fmt.Errorf("screen: %w", err)
	}
	if c.W != w || c.H != h {
		// The app connected again with another canvas, a tablet turned, since the display last looked
		// (Refit): this frame is the old shape and is not sent. The display is told, and its next frame
		// is drawn for the new one; Wants stays true until then.
		if f := d.portrait.stale; f != nil {
			f()
		}
		return nil
	}
	if c != d.sent {
		d.prev, d.sent = nil, c
	}
	if d.prev == nil {
		if err := d.send(img, 0, 0, w, h); err != nil {
			return err
		}
		d.prev = append(d.prev[:0], img.Pix...)
		return nil
	}

	top, bottom, left, right := -1, -1, w, -1
	for y := 0; y < h; y++ {
		row, was := img.Pix[y*stride:y*stride+w*4], d.prev[y*stride:y*stride+w*4]
		if bytes.Equal(row, was) {
			continue
		}
		if top < 0 {
			top = y
		}
		bottom = y
		// Columns only for rows that changed, from each end until they differ.
		l := 0
		for l < w && bytes.Equal(row[l*4:l*4+4], was[l*4:l*4+4]) {
			l++
		}
		r := w - 1
		for r > l && bytes.Equal(row[r*4:r*4+4], was[r*4:r*4+4]) {
			r--
		}
		left, right = min(left, l), max(right, r)
	}
	if top < 0 {
		return nil
	}
	if err := d.send(img, left, top, right-left+1, bottom-top+1); err != nil {
		return err
	}
	for y := top; y <= bottom; y++ {
		at := y*stride + left*4
		copy(d.prev[at:at+(right-left+1)*4], img.Pix[at:at+(right-left+1)*4])
	}
	return nil
}

// send sends the rectangle x, y, w, h of img, the canvas as it goes out.
func (d *Device) send(img *image.RGBA, x, y, w, h int) error {
	if err := d.sent.Frame(img.Pix, img.Stride, x, y, w, h); err != nil {
		panelscreen.Drop(d.sent)
		d.prev, d.sent = nil, nil
		return fmt.Errorf("screen: %w", err)
	}
	return nil
}

// FrameSize is the canvas: a video frame on a panel would be made in its shape, unturned.
func (d *Device) FrameSize() (w, h int) { return d.Size() }

// Rotated is false: the canvas is the way up the app shows it.
func (d *Device) Rotated() bool { return false }

// PixFmt is the canvas's own byte order.
func (d *Device) PixFmt() string { return "rgba" }

// PresentFrame is refused: a panel carries no video decoder (video.Installed is false), so nothing
// makes a frame for it.
func (d *Device) PresentFrame([]byte, image.Rectangle) error {
	return fmt.Errorf("screen: no video frames on a panel")
}

// PresentMM21 is refused as PresentFrame is, and UsingGPU says no: the app owns the surface.
func (d *Device) PresentMM21(frame []byte, f gpu.MM21, over image.Rectangle) error {
	return fmt.Errorf("screen: no video frames on a panel")
}

// UsingGPU is false: the app draws.
func (d *Device) UsingGPU() bool { return false }

// Close lets the app's surface go. The connection stays for the touchscreen until it fails.
// Blank does nothing here: the app owns the surface, and what it shows once the daemon goes is its own.
func (d *Device) Blank() {}

func (d *Device) Close() error { return nil }

var (
	lightMu sync.Mutex
	light   = BacklightMax
)

// SetBacklight asks the app for a brightness, 0 (screen off) to BacklightMax.
func SetBacklight(level int) error {
	level = min(max(level, 0), BacklightMax)
	c, err := panelscreen.Get()
	if err != nil {
		return fmt.Errorf("screen: backlight: %w", err)
	}
	if err := c.Backlight(level); err != nil {
		panelscreen.Drop(c)
		return fmt.Errorf("screen: backlight: %w", err)
	}
	lightMu.Lock()
	light = level
	lightMu.Unlock()
	return nil
}

// Backlight is the level last asked for; the app does not report one of its own.
func Backlight() (int, error) {
	lightMu.Lock()
	defer lightMu.Unlock()
	return light, nil
}
