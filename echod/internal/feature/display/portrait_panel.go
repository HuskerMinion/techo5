//go:build panel

package display

import (
	"fmt"
	"image/color"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"
)

// Portrait on a TECHO5 Panel: a tablet stood on end (docs/panel-portrait-plan.md, stages 0 and 1).
//
// The app decides which way the tablet stands and says so only by the canvas it asks for: one taller
// than it is wide is portrait. When the tablet is turned the app ends the screen connection, and the
// next one's hello carries the other shape; portraitBegin finds that at the start of a frame and sizes
// the display again (resized).
//
// Stage 0, the band. Every page is laid out for a screen wider than it is tall, so on a portrait
// canvas pages are drawn on a band: as wide as the canvas, the tablet's landscape shape, in the middle
// (hardware/screen portrait_panel.go, whose Canvas and Size are the band). The renderer is made for
// the band, so a page is drawn by the same code and at the same scale as on the tablet lying on its
// side. Above and below is the skin's background color; the touchscreen treats those two bands as an
// Echo's bezel (hardware/touch bezel_panel.go).
//
// Stage 1, the tall pages. The streamed dashboard and the Tessera page are drawn on the whole canvas,
// by a second renderer made for it, and only while nothing is over them but what has been checked
// there (tallClear). portraitAim chooses between the two before each frame is drawn.
//
// Every other build has portrait.go in this file's place, where each of these is a constant.

// port is the portrait state of the one display a process has.
var port struct {
	mu  sync.Mutex
	dev *screen.Device // the device the listeners below were set up for

	// dropped is the screen connection having ended since the last frame: the next frame connects
	// again at once, to see whether the tablet was turned, rather than when it next presents.
	dropped atomic.Bool

	// swap keeps what a finger does apart from the renderer being changed for another. d.r is written
	// only on the frame's goroutine, under swap's write lock (setRenderer), and only there read without
	// it; the touchscreen's reader, its hold timer and a Bluetooth keyboard's reader, which read d.r for
	// sizes and places to tap, hold the read lock for as long as one event takes (touchHeld, rendererHold). Each
	// renderer's own size never changes, so an event sees one renderer throughout.
	swap sync.RWMutex

	// band and tall are the renderer of the band's pages and the renderer of the whole canvas; tall
	// is made when the first tall page is drawn. d.r is one of the two. On a tablet lying on its side
	// band is the only one.
	band, tall *renderer
}

// portLook is the band's size and the landscape size its calendar look goes by (lookSize); nil on a
// tablet lying on its side.
var portLook atomic.Pointer[[4]int]

// portraitBegin is the start of a frame: the listeners are set up the first time, a tablet turned
// since the last frame is sized again, and the bands get their color for a frame that is presented
// before portraitAim is reached (the splash, first run, the dot on a dark screen).
func (d *Display) portraitBegin() {
	dev := d.dev
	if dev == nil {
		return
	}
	port.mu.Lock()
	first := port.dev != dev
	if first {
		port.dev, port.band, port.tall = dev, d.r, nil
	}
	port.mu.Unlock()
	if first {
		// The touchscreen's reader is what sees the app end the connection.
		panelscreen.OnDrop(func() {
			port.dropped.Store(true)
			d.wake()
		})
		dev.OnStale(d.wake)
		touch.BandTap.Listen(touchHeld(d.bandTapped))
		d.portraitSized()
	}
	if dev.Refit(port.dropped.Swap(false)) {
		d.resized()
	}
	if !dev.Portrait() {
		return
	}
	if dev.Tall() && d.firstRunActive() {
		// First run is drawn before the frame says what page it is: on the band, as every page but one.
		d.portraitTarget(false)
	}
	d.mu.Lock()
	dark := !d.on || d.booting
	d.mu.Unlock()
	d.bandColor(dark)
}

// portraitSized tells the touchscreen and the calendar's look where the page is on the canvas there
// is now.
func (d *Display) portraitSized() {
	dev := d.dev
	touch.SetFrame(dev.Frame())
	if !dev.Portrait() {
		portLook.Store(nil)
		return
	}
	sw, sh := dev.Surface()
	b := screen.Band(sw, sh)
	portLook.Store(&[4]int{b.Dx(), b.Dy(), sh, sw})
}

// resized is the display sized again for a canvas of another shape: what Start does with the size of
// the screen it opened, done for the one there is now. Keep it in step with Start. The renderers are
// made anew, so nothing kept for the old shape is drawn on the new one.
func (d *Display) resized() {
	dev := d.dev
	r := newRenderer(dev.Canvas())
	port.mu.Lock()
	port.band, port.tall = r, nil
	port.mu.Unlock()
	d.setRenderer(r)
	w, h := dev.Size()
	lw, lh := landscapeSize(dev, w, h)
	d.mu.Lock()
	d.wide = lw > 1000 || lh > 1000
	glowWide.Store(d.wide)
	d.mu.Unlock()
	hw, hh := surfaceSize(dev, w, h)
	tw, th := tesseraSize(dev, w, h)
	tellScreenSize(hw, hh, tw, th, w, h)
	d.tellAddonScreen()
	panelWide.Store(wideScreen(lw, lh))
	d.lookChanged()
	if d.glowLevel != nil {
		d.glowLevel.Set(float32(d.glowSetting()))
	}
	d.logo = newSplash(w, h)
	fw, fh := dev.FrameSize()
	video.Get().UseScreen(video.Screen{W: w, H: h, Rotated: dev.Rotated(), PixFmt: dev.PixFmt()}, fw, fh)
	// Nothing drawn for the old shape is kept as drawn.
	d.clockDrawn, d.deckDrawn, d.clockKeyAt = "", "", 0
	d.portraitSized()
	sw, sh := dev.Surface()
	slog.Info("screen turned", "canvas", fmt.Sprintf("%dx%d", sw, sh), "pages", fmt.Sprintf("%dx%d", w, h))
}

// tellScreenSize tells the rest of the daemon the size of the screen after a turn, as Start does when
// it opens: home the size its pictures are made for (hw by hh), Tessera the size its page fills (tw by
// th), and the add-ons the size of the band page (w by h). A variable, so a test of the turn does not
// move what other tests see.
var tellScreenSize = func(hw, hh, tw, th, w, h int) {
	home.SetPanelSize(hw, hh)
	tessera.SetPanelSize(tw, th)
	addonhost.SetScreenSize(w, h)
}

// portraitTarget has the frames from here on drawn on the whole canvas (tall) or on the band, and
// reports whether that is a change. Each has its renderer, so what one keeps between frames (the page
// under the drawer, a style's pictures, the places to tap) is never used at the other's size.
func (d *Display) portraitTarget(tall bool) bool {
	if !d.dev.SetTall(tall) {
		return false
	}
	port.mu.Lock()
	if tall && port.tall == nil {
		port.tall = newRenderer(d.dev.Canvas())
	}
	r := port.band
	if tall {
		r = port.tall
	}
	port.mu.Unlock()
	d.setRenderer(r)
	d.clockDrawn, d.deckDrawn, d.clockKeyAt = "", "", 0
	touch.SetFrame(d.dev.Frame())
	return true
}

// setRenderer makes r the renderer in use, between two events of the touchscreen and never during one
// (port.swap). Called on the frame's goroutine with no other lock held: an event in hand may take d.mu.
func (d *Display) setRenderer(r *renderer) {
	port.swap.Lock()
	d.r = r
	port.swap.Unlock()
}

// touchHeld is f as the touchscreen calls it, on its reader's goroutine or its hold timer's: with the
// renderer held as it is for as long as f runs (port.swap), so that a tablet turned, or a page going
// from the band to the whole canvas, under a finger does not change d.r while f reads its size and
// its places to tap. Listeners do not block (lib/hook), so the frame waits a moment at most.
func touchHeld[T any](f func(T)) func(T) {
	return func(v T) {
		port.swap.RLock()
		defer port.swap.RUnlock()
		f(v)
	}
}

// rendererHold and rendererLet are the same around a Bluetooth keyboard's key, which arrives on its
// own reader's goroutine.
func rendererHold() { port.swap.RLock() }

func rendererLet() { port.swap.RUnlock() }

// tallDash is whether mode is a dashboard drawn on the whole canvas of a portrait Panel.
func tallDash(mode config.DashboardMode) bool {
	return mode == config.DashboardStreamed || mode == config.DashboardTessera
}

// portraitAim settles, with the frame's scene made, what it is drawn on: the whole canvas for a tall
// dashboard (streamed or Tessera) with nothing unchecked over it (tallClear), the band for everything
// else. When that is a change it reports true, and the frame is made again from the start: its scene
// was fitted to the size there was (photos, the music page's layout), and the next one is fitted to
// this one.
func (d *Display) portraitAim(s *scene) bool {
	dev := d.dev
	if dev == nil || !dev.Portrait() {
		return false
	}
	tall := tallClear(s)
	alarmAlert := s.dashAlarm != nil && s.dashAlarm.alert
	if s.showDash && tallDash(s.dashMode) && !tall && !s.dashKbd.up && !alarmAlert {
		// Something came over the dashboard after dashScene looked (dashPutBy): both the streamed
		// dashboard and a Tessera grid sized for the whole canvas belong to the tall surface, not the
		// band. The clock is under whatever it is. Not the streamed dashboard's keyboard, which is
		// drawn in the picture's place and is the band's, and not an alarm going off, whose red
		// keypad fills the whole band over Tessera so the user can disarm it even while a cue, call
		// bar, update dialog, or card is up.
		s.showDash = false
	}
	d.bandColor(s.redClockFace() && s.camtest == nil && s.qrscan == nil)
	return d.portraitTarget(tall)
}

// tallClear is whether the frame is a tall dashboard (streamed or Tessera) and nothing is drawn in its
// place or over it but what has been checked on its tall page (docs/panel-portrait-plan.md, stage 1;
// the goldens in portrait_panel_test.go): the handle, the volume bar, the header's pill, the drawer,
// the texts for a stream that is connecting, lost or stale, and the dashboard sheets drawn inside
// dashboardPage (dashColor, dashClimate, dashAlarm, dashMedia, dashFan, dashLibrary). The device's
// settings screen (showSheet) is a separate page listed under page below and stays on the band.
//
// The keyboard over a tapped field is not one of them. It is a page drawn in the picture's place, laid
// out from the top for a screen wider than it is tall: tall, it would be the top third of an empty
// page. It is drawn on the band, as the landscape keyboard page it is, with the dashboard still the
// page and its stream still asked for at the whole canvas's size (streamSize), so no other is loaded.
//
// It follows renderer.draw: first the pages draw puts before the dashboard, then what draw lays over
// the dashboard's page. A page or an overlay added to draw that can be up with the dashboard is added
// here, or it would be drawn tall without ever having been looked at there.
func tallClear(s *scene) bool {
	if !s.showDash || !tallDash(s.dashMode) || s.dashKbd.up {
		return false
	}
	page := s.showVideo || (s.redClockFace() && s.camtest == nil && s.qrscan == nil) || s.callPageUp() || s.ring.any() ||
		s.pin.open || s.setupAsking || s.showVideoAsk || s.portal != nil || s.bt.Pairing || s.qrscan != nil ||
		s.showWifi || s.camtest != nil || s.showSheet || s.showCamera || s.showAlert || s.showCalendar ||
		s.addonPage != nil || s.custom.name != "" || s.showCast || s.showDeck || s.showRadar || s.showWeather
	over := s.call.Phase != phone.Idle || s.announceRecording || s.showAnnouncement || s.showReminder ||
		s.showNotification || s.popup != nil || s.updateActive || s.appsPop || s.cue != "" || s.photoHide != nil
	return !page && !over
}

// dashPutBy is whether a tall dashboard (streamed or Tessera) of a tablet stood on end is put by for
// this frame, because something is over it that has not been checked on its tall page: a card, a
// call's bar, an announcement's strip, the update's dialog, the apps list, a turn shown as a cue. The
// clock is then the page, on the band, with that over it, and the dashboard comes back tall when it
// has gone. A stream is not asked for meanwhile, so it is never asked for at the band's size. It reads
// what overDashboard reads, since the scene's own fields for most of these are filled in after
// dashScene.
func (d *Display) dashPutBy(s *scene, tall bool) bool {
	if !tall || d.dev == nil || !d.dev.Portrait() {
		return false
	}
	return d.overDashboard(s) || s.call.Phase != phone.Idle || s.updateActive || s.appsPop || s.cue != ""
}

// streamSize is the size the streamed dashboard is asked for at: the whole canvas of a tablet stood on
// end, whatever the renderer in use is drawing on, and the renderer's size on one lying on its side.
func (d *Display) streamSize() (w, h int) {
	if d.dev != nil && d.dev.Portrait() {
		return d.dev.Surface()
	}
	return d.r.w, d.r.h
}

// landscapeSize is the panel's size as what goes by size sees it (whether it is a wide screen, the
// calendar's switches and their defaults): the tablet's size lying on its side, whichever way it
// stands, so that none of it changes when the tablet is turned.
func landscapeSize(dev *screen.Device, w, h int) (int, int) {
	if dev != nil && dev.Portrait() {
		sw, sh := dev.Surface()
		return sh, sw
	}
	return w, h
}

// surfaceSize is the size home is told the screen has, which photos, the now-playing picture, the rain
// map and camera frames are made for: the band, where every page that shows one is drawn in stages 0
// and 1 (a camera frame is drawn as it comes, and one made for the whole canvas would not fit the
// band). Stage 2's tall clock wants its photo made for the whole canvas, and changes this here.
func surfaceSize(_ *screen.Device, w, h int) (int, int) { return w, h }

// tesseraSize is the size Tessera is told the screen has: the whole canvas of a tablet stood on end,
// since the Tessera page fills it, and w by h on one lying on its side.
func tesseraSize(dev *screen.Device, w, h int) (int, int) {
	if dev != nil && dev.Portrait() {
		return dev.Surface()
	}
	return w, h
}

// lookSize is the size a renderer's calendar look goes by: for the band's renderer the tablet's
// landscape size (landscapeSize), for any other its own.
func lookSize(w, h int) (int, int) {
	if p := portLook.Load(); p != nil && w == p[0] && h == p[1] {
		return p[2], p[3]
	}
	return w, h
}

// bandColor says the color above and below the band for the frames from here on: the skin's
// background (owner decision 5), and as the skin's filter shows it for a skin that has one (the
// one-color skins); black when dark is set, around a page that is dark on purpose (the splash, the red
// night clock, the dot on a dark screen), where a light theme's background would light the room.
func (d *Display) bandColor(dark bool) {
	if dark {
		black := color.RGBA{0, 0, 0, 0xff}
		d.dev.SetBands(black, black)
		return
	}
	ground := walnut
	ground.A = 0xff
	d.dev.SetBands(ground, skinnedGround(ground))
}

// skinnedGround is c as the skin's filter in force shows a page's background, c itself with no filter.
// The filter shades by place (a tube's dark corners, scanlines, a grid), so it is asked for the middle
// of a small panel, on a row and a column that are neither a scanline nor on the grid.
func skinnedGround(c color.RGBA) color.RGBA {
	const side, mid = 14, 7 // 7 is not every third row's 2, nor on a grid of 4
	f := skinFilterFor(side, side)
	if f == nil {
		return c
	}
	row := make([]byte, side*4)
	for i := 0; i < len(row); i += 4 {
		row[i], row[i+1], row[i+2], row[i+3] = c.R, c.G, c.B, 0xff
	}
	f(row, mid)
	return color.RGBA{row[mid*4], row[mid*4+1], row[mid*4+2], 0xff}
}

// bandTapped is a tap that stayed in one of the two bands, the page's bezel: it lights a dark screen,
// as a tap anywhere on it does, and does nothing on a lit one.
func (d *Display) bandTapped(struct{}) {
	d.mu.Lock()
	on := d.on
	d.mu.Unlock()
	if on || d.r == nil {
		return
	}
	// A dark screen takes a tap for what it is, not for where it is; the middle of the page, should
	// the screen have come on in the moment between.
	d.gesture(touch.Gesture{Kind: touch.Tap, X: d.r.w / 2, Y: d.r.h / 2})
}
