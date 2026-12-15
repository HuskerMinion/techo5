//go:build !dot

package display

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"log/slog"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dlna"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
)

// What the Show's video page (video.go) and the Spot's (video_spot.go) share: the timings, the
// controls a tap can land on, and the painting of the frames, which is the same on both panels.

// videoControls is how long the controls stay up after a tap.
const videoControls = 4 * time.Second

// videoRecheck is how often the frame loop looks again at everything else while a video plays: a
// call or a ring coming over it is noticed within this, or at once when it wakes the loop.
const videoRecheck = 500 * time.Millisecond

// videoHeldRecheck is how often the frame loop looks for a seek's restarted stream's first frame while
// it keeps the last picture up (scene.videoHeld).
const videoHeldRecheck = 50 * time.Millisecond

// videoFailShown is how long the page says a video could not be played.
const videoFailShown = 6 * time.Second

// videoTap is a tap on the video page's controls.
type videoTap int

const (
	videoTapNone videoTap = iota
	videoTapPlay
	videoTapStop
	videoTapQuieter
	videoTapLouder
	// The back and forward a DLNA video has while its controller listens (videoSkip), drawn after
	// the rest. The Spot's video screen has no skip buttons, so its build never names them.
	//lint:ignore U1000 used by the Show's video screen (video.go), not the Spot's
	videoTapBack
	//lint:ignore U1000 used by the Show's video screen (video.go), not the Spot's
	videoTapNext
	// The button that takes the picture round its ways of taking the screen (videoRefit), for a video
	// the player can start again where it is (video.Refittable).
	videoTapFit
	// The add-on's home screen, on an add-on's video whose add-on takes the controls
	// (video.State.Controls): the control strip's Home in the browser (video.StreamHome).
	videoTapHome
)

// videoZone is a control on the video page as last drawn, and what a tap on it is.
type videoZone struct {
	r   image.Rectangle
	tap videoTap
}

// videoZoneAt is the control a tap at at landed on, a finger reach (pixels) wider than its edges.
func videoZoneAt(zones []videoZone, at image.Point, reach int) videoTap {
	for _, z := range zones {
		if at.In(z.r.Inset(-reach)) {
			return z.tap
		}
	}
	return videoTapNone
}

// The player's say on the way the picture takes the screen; tests put their own in.
var (
	videoFittable = video.Refittable
	videoRefitTo  = video.Refit
)

// videoFittableNow is whether the video in st gets the button for its way of taking the screen: a
// video the player can start again where it is, once that is known.
func videoFittableNow(st video.State) bool {
	if !st.Active() || st.Phase == video.Asking {
		return false
	}
	ok, known := videoFittable(st.ID)
	return ok && known
}

// videoRefit takes the video on to its next way of taking the screen. It is not waited for: the
// player stops and starts the decoder.
func videoRefit(id uint64) {
	a, err := videoRefitTo(id)
	if err != nil {
		slog.Info("screen: the video's picture was not changed", "err", err)
		return
	}
	slog.Info("screen: the video's picture", "aspect", a)
}

// videoFitIcon is the button's icon: the way the picture takes the screen now, so a glance at it says
// which it is with no words to translate. Whole with bars is a screen with the picture fitted in it,
// filling is a crop, stretching is a picture pulled out to the page's edges.
func videoFitIcon(a video.Aspect) string {
	switch a {
	case video.AspectFill:
		return "crop"
	case video.AspectStretch:
		return "stretch-to-page-outline"
	}
	return "fit-to-screen-outline"
}

// videoBarUp is whether a finger on the video page may be its bar's (seekGesture): while the controls
// it is drawn with are up (as a tap on the page finds them, videoGesture), or while a finger that came
// down on it is still on it. With the controls away, the bar the last frame drew is not there to the
// eye, and a tap that brings the controls back must not move the video as well.
func (d *Display) videoBarUp(st video.State) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	up := time.Now().Before(d.videoUntil) || videoControlsStay(st)
	return up || d.seekF.landed || d.seekF.moving
}

// videoControlsStay is whether the video page keeps its controls up without a tap: while paused, and
// for TECHO5's own videos also while loading or before the first picture. An add-on's hardware video
// shows them only after a tap or while paused (videoScene), and a tap goes by the same rule.
func videoControlsStay(st video.State) bool {
	if st.Stream {
		// Waiting after a seek, the controls are the waiting view's (streamWaitLocked).
		return st.Phase == video.Paused || st.Waiting
	}
	return st.Phase == video.Paused || st.Phase == video.Loading || !st.Frames
}

// streamControlsUp is whether the video page, with its controls, is up over an add-on's hardware
// video whose add-on carries them out (video.State.Controls): then its fingers are the page's even
// while the add-on holds the panel.
func (d *Display) streamControlsUp() bool {
	if !d.panelVideoSuspended() || !video.Get().State().Controls {
		return false
	}
	// A finger that only woke a dark panel (it is still being swallowed) presses nothing under it.
	p := &d.addon.panel
	p.mu.Lock()
	swallowing := p.swallowing
	p.mu.Unlock()
	if swallowing {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.on && d.videoOnScreen
}

// videoSkippable is whether the video the player has is a DLNA video whose controller hears a next or
// a previous from the device (dlna.VideoSkippable): only then are they offered, never as buttons that
// do nothing.
func videoSkippable(st video.State) bool {
	return st.Origin == video.FromDLNA && st.Active() && dlna.Get().VideoSkippable(st.ID)
}

// videoSkip passes a back or a forward on the video page to the DLNA controller (dlna.Skip).
func videoSkip(t media.Transport) {
	if !dlna.Get().Skip(t) {
		slog.Info("screen: a skip on a video with nobody to hear it", "transport", t)
	}
}

// videoAsk is the question about a DLNA video, as drawn.
type videoAsk struct {
	id    uint64
	from  string
	title string
}

// videoStrip is the controls' shade: dark enough for white over any picture, light enough to see the
// picture through.
var videoStrip = color.RGBA{0x00, 0x00, 0x00, 0xb0}

// videoTrack is the bar to seek on where the video has not reached: white at a third, premultiplied as
// the canvas is, so the strip shows through it as the picture shows through the strip.
var videoTrack = color.RGBA{0x55, 0x55, 0x55, 0x55}

// videoTime is a place in a video as a player says it: 4:05, or 1:04:05 past an hour.
func videoTime(d time.Duration) string {
	sec := int(max(d, 0) / time.Second)
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

// askSettle is how long a DLNA video's question has to be on the screen before a tap answers it: a
// finger already on its way to whatever was there must not answer a question that has just come up.
const askSettle = 500 * time.Millisecond

// askLatch is the DLNA video question the screen last drew, and when it first drew it. A tap answers
// that question and no other: a request that changed it since is not what the finger saw.
type askLatch struct {
	mu sync.Mutex
	id uint64
	at time.Time
}

// drawn is the frame having drawn question id (0: none).
func (l *askLatch) drawn(id uint64, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id != l.id {
		l.id, l.at = id, now
	}
}

// answerable is the question a tap now answers: the one drawn, once it has been up askSettle.
func (l *askLatch) answerable(now time.Time) (uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.id, l.id != 0 && now.Sub(l.at) >= askSettle
}

// videoPainter is the frame loop's hold on a video's frames: the frame on the panel (kept until the
// next is up, so the controls can be put over it again), and whether the panel is dark, when the frames
// are taken as they fall due and not shown.
type videoPainter struct {
	last  *video.Frame
	dark  bool
	black []byte
	// keep is an add-on's stream whose panel may stay as it is (streamHeldLocked): with no frame to
	// hand, nothing is put up rather than black.
	keep bool
	// id is the video (video.State.ID) the frame loop paints now, and lastID the one last came from.
	id, lastID uint64
}

// forStream readies the painter for video id. While the panel is kept for it (keep: an add-on's
// stream before its first frame), a frame kept from the video before stays: it is the picture on the
// panel (a seek's restart, which a waiting view puts up again) until a frame of this one replaces it.
// Otherwise one of another video goes, never to be put up under this one; and whatever is kept goes
// when the panel is given back to the add-on (handBack). On the frame loop.
func (p *videoPainter) forStream(id uint64, keep bool) {
	if !keep && p.last != nil && p.lastID != id {
		p.drop()
	}
	p.id, p.keep = id, keep
}

// blackFrame is a frame of black for the panel, made once.
func (p *videoPainter) blackFrame(dev *screen.Device) []byte {
	w, h := dev.FrameSize()
	if len(p.black) != w*h*4 {
		p.black = make([]byte, w*h*4)
		for i := 3; i < len(p.black); i += 4 {
			p.black[i] = 0xff
		}
	}
	return p.black
}

// present puts a frame on the panel: the cores' by PresentFrame, a hardware decoder's by the GPU
// (PresentMM21). The screen failing to show a hardware frame is the video's to handle (it goes on on the
// cores), and what is shown meanwhile is the panel as it was.
func (p *videoPainter) present(dev *screen.Device, fr *video.Frame, over image.Rectangle) error {
	if fr.NV12 == nil {
		return dev.PresentFrame(fr.Pix, over)
	}
	err := dev.PresentMM21(fr.Pix, *fr.NV12, over)
	if err != nil {
		video.Get().HWPresentFailed(fr)
	}
	return err
}

// drop gives back the frame kept for the panel once the video page is gone.
func (p *videoPainter) drop() {
	if p.last != nil {
		video.Get().Done(p.last)
		p.last = nil
	}
}

// paintVideo shows the video's frames as they fall due, until wait has passed, something wakes the
// frame loop, or there is no picture any more. redraw is the controls having changed: the frame on
// the panel is put up again with the new ones over it.
func (p *videoPainter) paint(ctx context.Context, dev *screen.Device, poke <-chan struct{}, wait time.Duration, over image.Rectangle) {
	deadline := time.Now().Add(wait)
	redraw := true
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		fr, due, ok := video.Get().Next()
		if !ok {
			return
		}
		switch {
		case fr != nil && p.dark:
			video.Get().Done(fr)
			continue
		case fr != nil:
			if err := p.present(dev, fr, over); err != nil {
				// The panel is as it was, and so is the frame kept for it: the one that failed goes back
				// at once (a hardware buffer, not held for a redraw that would only fail on it again).
				slog.Warn("presenting a video frame failed", "err", err)
				video.Get().Done(fr)
				continue
			}
			video.Get().Done(p.last)
			p.last, p.lastID, redraw = fr, p.id, false
			continue
		case redraw && !p.dark && p.keep && (p.last == nil || p.lastID != p.id):
			// An add-on's stream before its first frame is due: what is on the panel stays.
			redraw = false
		case redraw && !p.dark:
			// The frame on the panel again, with the controls as they are now; black under them when
			// there is none to hand (the page has just been uncovered), never the page that was over it.
			var err error
			if p.last != nil {
				err = p.present(dev, p.last, over)
			} else {
				err = dev.PresentFrame(p.blackFrame(dev), over)
			}
			if err != nil {
				slog.Warn("presenting a video frame failed", "err", err)
			}
			redraw = false
		}
		due = max(due, 2*time.Millisecond)
		if left := time.Until(deadline); left < due {
			if left <= 0 {
				return
			}
			due = left
		}
		timer.Reset(due)
		select {
		case <-ctx.Done():
			return
		case <-poke:
			return
		case <-timer.C:
		}
	}
}

// videoShot is a screenshot of the video page: the frame on the panel turned back to the canvas's
// way up, with the canvas (the controls) over it.
func (p *videoPainter) shot(dev *screen.Device, canvas *image.RGBA) *image.RGBA {
	img := image.NewRGBA(canvas.Rect)
	if fr := p.last; fr != nil && fr.NV12 != nil {
		// Black round the picture, as the panel shows it; the controls go over it below like any frame's.
		for i := 0; i+3 < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 0, 0, 0, 255
		}
		video.PaintNV12(img, fr)
	} else if fr != nil && dev != nil {
		pw, ph := dev.FrameSize()
		bgra := dev.PixFmt() == "bgra"
		w, h := img.Rect.Dx(), img.Rect.Dy()
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				px, py := x, y
				if dev.Rotated() {
					px, py = pw-1-y, x
				}
				if px < 0 || py < 0 || px >= pw || py >= ph {
					continue
				}
				i := (py*pw + px) * 4
				o := img.PixOffset(x, y)
				p := fr.Pix[i : i+4 : i+4]
				if bgra {
					img.Pix[o], img.Pix[o+1], img.Pix[o+2] = p[2], p[1], p[0]
				} else {
					img.Pix[o], img.Pix[o+1], img.Pix[o+2] = p[0], p[1], p[2]
				}
				img.Pix[o+3] = 255
			}
		}
	}
	// The controls, as the panel blends them.
	src := canvas
	for i := 0; i+3 < len(img.Pix); i += 4 {
		a := uint32(src.Pix[i+3])
		if a == 0 {
			continue
		}
		for k := 0; k < 3; k++ {
			img.Pix[i+k] = uint8(uint32(src.Pix[i+k]) + uint32(img.Pix[i+k])*(255-a)/255)
		}
	}
	return img
}

// streamHeldLocked is, for an add-on's stream on the panel (panelStream: up and shown over the
// suspended panel lease), whether the frame loop leaves the panel as it is (held: no picture yet), and
// whether the painter may leave it so (keep: no black put up while it has no frame of this stream to
// show; the stream counts as playing from its first frame queued, before that frame is due). What was
// there stays until the first frame rather than the loading page or black: at a stream's start the
// add-on's own page (techo5-gpu sets the panel only at its first present), after a seek the last
// picture of the stream before. Both last streamHeldMax from when the stream (id) was first on the
// panel; after that the loading page and black are drawn as before, rather than a still picture that
// looks like a video playing. Under d.mu.
func (d *Display) streamHeldLocked(id uint64, panelStream, live bool, now time.Time) (held, keep bool) {
	if !panelStream {
		return false, false
	}
	if id != d.streamHeldID || d.streamHeldSince.IsZero() {
		d.streamHeldID, d.streamHeldSince = id, now
	}
	keep = now.Sub(d.streamHeldSince) < streamHeldMax
	return keep && !live, keep
}

// streamHeldMax is how long the panel waits as it is for a stream's first frame.
const streamHeldMax = 6 * time.Second

// streamWaitLocked is, for an add-on's video waiting for the stream after a seek from the device's
// controls (video.State.Waiting, on the suspended panel: panelStream), whether the frame loop still
// leaves the panel as it is (held: the first streamWaitQuiet, which most seeks take), and after that
// whether it shows the waiting view (view: the video's last picture with its controls, saying it is
// loading, so a far seek that YouTube takes a while over never looks stuck, and Back and Home answer).
// Under d.mu.
func (d *Display) streamWaitLocked(st video.State, panelStream bool, now time.Time) (held, view bool) {
	if !st.Waiting || !panelStream {
		d.streamWaitID, d.streamWaitSince = 0, time.Time{}
		return false, false
	}
	if d.streamWaitID != st.ID || d.streamWaitSince.IsZero() {
		d.streamWaitID, d.streamWaitSince = st.ID, now
	}
	if now.Sub(d.streamWaitSince) < streamWaitQuiet {
		return true, false
	}
	return false, true
}

// streamWaitQuiet is how long a seek's wait leaves the panel as it is before the waiting view, and
// videoWaitRecheck how often the frame loop draws that view again.
const (
	streamWaitQuiet  = 1 * time.Second
	videoWaitRecheck = 250 * time.Millisecond
)

// still puts the kept frame up again with the canvas's over drawn on it, or black under it with none:
// the waiting view (streamWaitLocked). Its frame's decoder may be gone: a failure is only logged.
func (p *videoPainter) still(dev *screen.Device, over image.Rectangle) {
	var err error
	switch fr := p.last; {
	case fr != nil && fr.NV12 != nil:
		err = dev.PresentMM21(fr.Pix, *fr.NV12, over)
	case fr != nil:
		err = dev.PresentFrame(fr.Pix, over)
	default:
		err = dev.PresentFrame(p.blackFrame(dev), over)
	}
	if err != nil {
		slog.Warn("presenting the waiting video's picture failed", "err", err)
	}
}
