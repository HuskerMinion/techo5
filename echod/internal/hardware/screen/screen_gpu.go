//go:build !dot && !panel

package screen

import (
	"errors"
	"image"
	"log/slog"
	"time"
	"unsafe"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu"
)

// The GPU path (the mainline 2nd gen Show 8 and Show 5, with techo5-gpu in the root filesystem): the
// canvas lives in memory the helper shares, and Present has the GPU draw it turned onto the panel and
// show it with a page flip at vblank, where the framebuffer path turns it on the cores and writes it
// row by row. A video frame goes the same way, the controls blended over it on the GPU.
//
// Should the helper fail, the screen goes back to the framebuffer it still holds: the helper is
// stopped, which gives the panel back to the kernel's console framebuffer, and every page is written
// afresh. The canvas stays where it is, so whatever draws on it goes on as before, and after
// gpuRetryFirst the GPU is tried again with it; each failure after a short run doubles the wait, up
// to gpuRetryMax.

var (
	// gpuRetryFirst is how long the cores draw after the GPU failed before it is tried again: the
	// helper's own wait (gpu.RetryAfter). Variables for tests.
	gpuRetryFirst = time.Minute
	gpuRetryMax   = 30 * time.Minute
	// gpuSteady is how long the GPU has to draw for its next failure to be waited out from
	// gpuRetryFirst again.
	gpuSteady = 10 * time.Minute
)

// gpuState is the GPU path's: the display (kept while the cores draw, for the retry), whether it is
// drawing, and when to try it again.
type gpuState struct {
	disp    *gpu.Display
	since   time.Time     // when it last took the panel
	retryAt time.Time     // when to try it again, while the cores draw; zero: never
	wait    time.Duration // the wait after the last failure
	ahead   bool          // the last frame was presented ahead, and may not be on the panel yet
}

// useGPU moves the canvas into the helper's shared memory, and has the helper drive the panel when it
// can. Where the root filesystem carries a helper the canvas is the shared one even when the helper
// does not answer now, so a later retry can take the panel with it.
func (d *Device) useGPU() {
	// The helper does not turn a panel over (turnedOver): such a panel is drawn on the cores.
	if !gpu.Installed() || turnedOver {
		return
	}
	w, h := d.canvas.Rect.Dx(), d.canvas.Rect.Dy()
	disp, canvas, err := gpu.NewDisplay(w, h, rotated)
	if err != nil {
		slog.Warn("screen: no canvas for the GPU; drawing on the cores", "err", err)
		return
	}
	copy(canvas.Pix, d.canvas.Pix)
	d.canvas = canvas
	d.gpuPath.disp = disp
	if err := d.enterGPU(); err != nil {
		if errors.Is(err, errPanelMode) {
			// Nothing a retry would change: the helper is stopped and the panel is the cores' for good.
			slog.Warn("screen: drawing on the cores", "err", err)
			return
		}
		slog.Warn("screen: the GPU cannot drive the panel now; drawing on the cores", "err", err)
		d.gpuPath.wait = gpuRetryFirst
		d.gpuPath.retryAt = time.Now().Add(gpuRetryFirst)
	}
}

// ErrNoGPU is a decoder's frame (PresentMM21) given to a screen the GPU is not drawing.
var ErrNoGPU = errors.New("screen: the GPU is not drawing the panel")

var errPanelMode = errors.New("screen: the GPU's panel mode differs from the framebuffer's")

// enterGPU has the helper take the panel with the canvas. On failure it is stopped, so the panel stays
// the framebuffer's.
func (d *Device) enterGPU() error {
	disp := d.gpuPath.disp
	if err := disp.Open(); err != nil {
		disp.Release(err)
		return err
	}
	if p := disp.Panel(); p.X != d.panelW || p.Y != d.panelH {
		slog.Warn("screen: the GPU's panel mode differs from the framebuffer's",
			"gpu", p, "fb", image.Pt(d.panelW, d.panelH))
		disp.Release(errPanelMode)
		return errPanelMode
	}
	d.gpu = disp
	d.gpuPath.since = time.Now()
	d.gpuPath.retryAt = time.Time{}
	d.tintTable = nil // the pipeline tints from now, with the tint as it is now
	d.tintGPU()
	useLift(disp)
	slog.Info("screen: drawn by the GPU", "gpu", gpu.Name(), "canvas", d.canvas.Rect.Size(), "panel", disp.Panel())
	return nil
}

// retryGPU tries the GPU again once its wait is over.
func (d *Device) retryGPU() {
	g := &d.gpuPath
	if d.gpu != nil || d.closing || g.disp == nil || g.retryAt.IsZero() || time.Now().Before(g.retryAt) {
		return
	}
	if err := d.enterGPU(); err != nil {
		if errors.Is(err, errPanelMode) {
			g.retryAt = time.Time{}
			return
		}
		g.wait = min(2*g.wait, gpuRetryMax)
		g.retryAt = time.Now().Add(g.wait)
		slog.Warn("screen: the GPU is still failing; drawing on the cores", "err", err, "next_try", g.wait)
		return
	}
	// The pages were written by the cores meanwhile; the next fallback writes them afresh again.
	for i := range d.stale {
		d.stale[i] = true
	}
}

// gpuWants is whether the GPU path needs a Present for itself: the helper drawing the panel gone (the
// console's framebuffer may be up in its place until leaveGPU writes the pages), or the wait to try the
// GPU again over, which only a Present does.
func (d *Device) gpuWants() bool {
	if d.gpu != nil {
		return d.gpu.Lost()
	}
	g := &d.gpuPath
	return !d.closing && g.disp != nil && !g.retryAt.IsZero() && !time.Now().Before(g.retryAt)
}

// pageOnShow reads again which page of the framebuffer is on show. Where the helper draws on the
// framebuffer's own pages (the 1st gen Show 5, whose kernel has no DRM for it to take the panel with) it
// pans between them as Present does, so the page this last showed need not be the one showing now, and
// the cores' first frame would be painted in view.
func (d *Device) pageOnShow() {
	if d.f == nil || d.out != nil || d.pages <= 1 {
		return
	}
	var v varInfo
	if err := ioctl(d.f.Fd(), fbioGetVScreenInfo, unsafe.Pointer(&v)); err != nil {
		return
	}
	if page, ok := pageAt(v.Yoffset, d.panelH, d.pages); ok {
		d.page, d.v.Yoffset = page, v.Yoffset
	}
}

// pageAt is the page of pages, each panelH rows, that a pan to yoffset shows; false for none of them.
// Worked out unsigned: an offset left by whatever had the framebuffer last (an add-on) can be past
// what an int holds on 32-bit ARM, where it would turn negative and pass for a page.
func pageAt(yoffset uint32, panelH, pages int) (int, bool) {
	page := uint64(yoffset) / uint64(max(panelH, 1))
	if page >= uint64(max(pages, 0)) {
		return 0, false
	}
	return int(page), true
}

// gpuSource is what the GPU path shows: the canvas, or, with a filter on, the canvas through it into
// the display's staging picture, so the helper reads the filtered rows where they were written.
func (d *Device) gpuSource() *image.RGBA {
	if d.filter.f == nil {
		return d.canvas
	}
	// Where the staging picture cannot be had, the filter's own picture is copied into it by the display.
	if st, err := d.gpu.Staging(); err == nil && !samePix(d.filter.filtered, st) {
		d.filter.filtered, d.filter.prev = st, nil
	}
	return d.filter.over(d.canvas)
}

// samePix is whether a and b are pictures over the same memory.
func samePix(a, b *image.RGBA) bool {
	return a != nil && b != nil && len(a.Pix) > 0 && len(b.Pix) > 0 && &a.Pix[0] == &b.Pix[0]
}

// presentGPU is Present on the GPU; false when there is no GPU path, or it just failed and the
// framebuffer takes over from this frame.
func (d *Device) presentGPU() bool {
	d.retryGPU()
	if d.gpu == nil {
		return false
	}
	if lit.lost() {
		d.leaveGPU(errors.New("screen: the lift found the GPU helper gone"))
		return false
	}
	src := d.gpuSource()
	err := lit.present(true, func(measure bool) (int, error) {
		// Any call on the display waits for a frame given ahead before it, and fails if that frame
		// did: once this one is presented, only a frame given ahead now is left for settleGPU.
		d.gpuPath.ahead = false
		if measure {
			return d.gpu.PresentMeasured(src)
		}
		if lit.gain != 1 {
			// The lift is on its way out: each step's backlight is written once its frame is on the
			// panel (lit.present, whose lock this runs under).
			return -1, d.gpu.Present(src)
		}
		// Nothing waits for this frame: the next is drawn while it goes to the panel, as on the
		// cores, where the turn onto the page happens meanwhile.
		d.gpuPath.ahead = true
		return -1, d.gpu.PresentAhead(src)
	})
	if err != nil {
		d.leaveGPU(err)
		return false
	}
	return true
}

// settleGPU waits for a frame the GPU was given ahead (presentGPU) to be on the panel. One that did not
// get there takes the screen back to the cores, and is the error.
func (d *Device) settleGPU() error {
	if d.gpu == nil || !d.gpuPath.ahead {
		return nil
	}
	d.gpuPath.ahead = false
	err := d.gpu.Sync()
	if err != nil {
		d.leaveGPU(err)
	}
	return err
}

// presentFrameGPU is PresentFrame on the GPU, frame being in the panel's orientation and laid out as
// PixFmt says (the framebuffer's order, which the GPU takes as it is).
func (d *Device) presentFrameGPU(frame []byte, over image.Rectangle) bool {
	d.retryGPU()
	if d.gpu == nil {
		return false
	}
	layout := gpu.FrameRGBA
	if pixFmt(d.shift) == "bgra" {
		layout = gpu.FrameBGRA
	}
	if err := lit.present(false, func(bool) (int, error) {
		d.gpuPath.ahead = false // this frame waits for one given ahead, as presentGPU's do
		if lit.gain != 1 {
			// The lift on its way out writes each step's backlight once its frame is on the panel.
			return -1, d.gpu.PresentFrame(frame, d.panelW, d.panelH, layout, over)
		}
		// The next frame is made while this one is drawn and waits for the panel's refresh, which on
		// a DRM panel took about half of a 30 frame/s video's time per frame, all of it the frame
		// loop's (the amber, 2026-12-25: 26 ms a frame, one in 25 dropped as overtaken).
		d.gpuPath.ahead = true
		return -1, d.gpu.PresentFrameAhead(frame, d.panelW, d.panelH, layout, over)
	}); err != nil {
		d.leaveGPU(err)
		return false
	}
	return true
}

// presentMM21GPU is PresentMM21 on the GPU. It reports an error when the GPU is not drawing the panel
// (a decoder's frame cannot be shown by the cores), and drops to the framebuffer when the helper fails.
func (d *Device) presentMM21GPU(frame []byte, f gpu.MM21, over image.Rectangle) error {
	d.retryGPU()
	if d.gpu == nil {
		return ErrNoGPU
	}
	err := lit.present(false, func(bool) (int, error) {
		d.gpuPath.ahead = false
		return -1, d.gpu.PresentMM21(frame, f, over)
	})
	if err != nil {
		d.leaveGPU(err)
	}
	return err
}

// UsingGPU is whether the GPU is drawing the panel now: a decoder's frames (PresentMM21) can only be
// shown by it.
func (d *Device) UsingGPU() bool {
	d.yieldMu.Lock()
	defer d.yieldMu.Unlock()
	return d.gpu != nil && (!d.yielded || d.videoSuspended)
}

// leaveGPU goes back to the framebuffer: the helper is stopped, which gives the panel back to the
// kernel, everything on the framebuffer is written afresh, and the GPU is tried again after a wait.
func (d *Device) leaveGPU(err error) {
	g := &d.gpuPath
	slog.Warn("screen: the GPU failed; drawing on the cores", "err", err)
	g.disp.Release(err)
	// The CRTC keeps the tint the helper set: put back to none, the cores tint from now (tintTable).
	if err := gpu.ResetColor(); err != nil {
		slog.Warn("screen: the panel's color could not be put back; a tint may show twice", "err", err)
	}
	d.gpu = nil
	g.ahead = false
	d.pageOnShow()
	useLift(nil)
	d.tintTable = tintTable(d.tint) // a tint the pipeline was showing is drawn on the cores now
	if st, err := g.disp.Staging(); err == nil && samePix(d.filter.filtered, st) {
		// The filter's rows go to a picture of the screen's own again.
		d.filter.filtered, d.filter.prev = nil, nil
	}
	if len(d.stale) < d.pages {
		d.stale = make([]bool, max(d.pages, 1))
	}
	for i := range d.stale {
		d.stale[i] = true
	}
	if g.wait == 0 || time.Since(g.since) >= gpuSteady {
		g.wait = gpuRetryFirst
	} else {
		g.wait = min(2*g.wait, gpuRetryMax)
	}
	g.retryAt = time.Now().Add(g.wait)
}
