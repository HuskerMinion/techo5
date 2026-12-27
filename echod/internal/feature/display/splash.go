//go:build !dot && !spot

package display

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log/slog"
	"math"
	"time"

	xdraw "golang.org/x/image/draw"

	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// The TECHO5 mark, drawn while the device comes up: the same picture the bootloader paints, so
// the screen does not change identity between power-on and the clock, with the signal arcs
// pulsing outward both ways until Home Assistant is listening.
//
//go:embed assets/techo5.png
var logoPNG []byte

// startPNG is the mark as the Shows' bootloaders paint it at power-on, pixel for pixel: the middle of
// tools/boot-logo/cronos-wordmark.bin, on black.
//
//go:embed assets/techo5-start.png
var startPNG []byte

const (
	// logoScale is how much larger than the file the mark is drawn; the file is 330×276.
	logoScale = 1.25

	// startScale is startPNG's size to that file's: 170 of its 276 rows.
	startScale = 170.0 / 276

	// arcCenter is where the signal radiates from, in the file's own pixels: the middle of the
	// arcs drawn on the mark.
	arcCenterX, arcCenterY = 164, 105

	// The pulse: arcs leave the mark at arcFrom pixels from the center and fade out by arcTo,
	// arcCount of them in flight, one full sweep every arcPeriod.
	arcFrom   = 100.0
	arcTo     = 380.0
	arcCount  = 3
	arcPeriod = 2400 * time.Millisecond
	arcWidth  = 5.0
	// arcSpread is how far above and below the horizontal the arcs reach, in radians.
	arcSpread = 38 * math.Pi / 180

	// waitingAfter is when the splash starts saying what it is waiting for: long enough that a
	// device which is already adopted is up and gone before it shows, short enough that nobody
	// sits watching a screen that looks stuck.
	waitingAfter = 12 * time.Second

	// splashMin is the least the splash is shown, so a fast connection still shows the mark.
	splashMin = 4 * time.Second

	// noAddressWait is how long after the start a device with no network address waits before the Wi-Fi
	// page opens by itself, ending the splash: long enough for a lease on a slow network, short enough
	// that a fresh unit, or one in a house it has no network for, is not left on the splash.
	noAddressWait = 45 * time.Second

	// noHomeAssistantWait is how long a device with no Home Assistant access waits on the splash for
	// Home Assistant to add it before showing the clock. Short, since a device used without Home
	// Assistant waits it on every start (#896); one already in a Home Assistant is often listening
	// inside it, and if not, the clock shows first and Home Assistant joins it a moment later.
	noHomeAssistantWait = 15 * time.Second

	// unreachableWait is how long a device with Home Assistant access waits on the splash for a Home
	// Assistant that does not come (#695): one that moved to a new address, or is down. Well past a
	// Home Assistant restarting, which a device already in it rides out; then the clock, the alarms
	// and the settings, the way to the setup page among them, which the splash had kept from reach.
	unreachableWait = 3 * time.Minute
)

// onIPv6 is whether the Wi-Fi is on an IPv6 network with no IPv4 (wifi.OnIPv6); a variable, for tests.
var onIPv6 = wifi.OnIPv6

// noAddress is whether a device joined to its Wi-Fi with status st has no address to be reached at,
// which opens the Wi-Fi page by itself noAddressWait after the start. A network that gives no IPv4
// lease but where the device has its own IPv6 address and route is not that (#1063): the device is on
// its network, and Home Assistant can reach it over IPv6. Only while joined, as the network keeper asks
// it (boot.sh): an IPv6 address can outlast the link it came on. Only asked when there is no IPv4 address.
func noAddress(st wifi.Status) bool {
	return st.Address == "" && !(st.Connected && onIPv6())
}

// splashGivesWay is whether the splash ends now, elapsed since the start, and why, for the log: Home
// Assistant listening (after splashMin), or, while it is not, something ringing, the Wi-Fi page, a
// browser asking to be let into the setup page, Home Assistant having refused the device's access, no
// Home Assistant access after noHomeAssistantWait, or access to one that has not come after
// unreachableWait.
//
// The setup page and a refused token are the way out of a splash that will not end on its own (#706):
// the setup page is where new access is given, and a browser asking to be let in waits for a tap on
// Allow, which the splash covered; and a Home Assistant that refuses the token it has will not come
// however long the splash waits for it.
func splashGivesWay(elapsed time.Duration, here, ringing, wifi, access, refused, asking bool) (bool, string) {
	switch {
	case here && elapsed >= splashMin:
		return true, "done"
	case ringing:
		return true, "something is ringing"
	case wifi:
		return true, "Wi-Fi setup"
	case asking:
		return true, "a browser is asking to be let in"
	case refused:
		return true, "Home Assistant refused this device's access"
	case !access && elapsed >= noHomeAssistantWait:
		return true, "no Home Assistant access"
	case access && elapsed >= unreachableWait:
		return true, "Home Assistant has not come"
	}
	return false, ""
}

// splashInProportion is whether the mark is drawn in proportion to the panel (splashScale): on the
// Skylight. A variable, which a board of this build sets.
var splashInProportion = layout.Skylight

var (
	// navy is the mark's own background, so it sits on the screen without a rectangle.
	navy = color.RGBA{28, 31, 36, 255}
	teal = color.RGBA{20, 147, 180, 255}
)

// splashSmall is whether the splash is the bootloader's small mark on black (startPNG), so the screen
// keeps one picture from power-on to the clock: on the Shows and the boards like them. A variable: the
// Panel app, which no bootloader comes before, keeps the large one.
var splashSmall = func() bool { return !splashInProportion() }

// splashScale is how large the large mark is drawn on a panel w wide. The Skylight's panel is twice the Show 5's width, and its kernel paints the mark scaled the same way
// (logoScale × 2, centered on navy), so there it is drawn in proportion, and so it is on a board that
// says so (splashInProportion): one where nothing paints the mark before the daemon.
func splashScale(w int) float64 {
	if splashInProportion() {
		return logoScale * float64(w) / drawnFor
	}
	return logoScale
}

// splash is the mark, scaled once, and where its arcs are centered on the canvas.
type splash struct {
	img    *image.RGBA
	at     image.Point // top-left on the canvas
	cx, cy float64     // arc center on the canvas
	k      float64     // how much larger than at logoScale the mark is drawn: the arcs grow with it
	ground color.RGBA  // what the mark stands on
}

func newSplash(w, h int) *splash {
	file, scale, ground := logoPNG, splashScale(w), navy
	if splashSmall() {
		file, scale, ground = startPNG, startScale, color.RGBA{A: 255}
	}
	src, err := png.Decode(bytes.NewReader(file))
	if err != nil {
		slog.Error("decoding the logo failed", "err", err)
		return nil
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	if !splashSmall() {
		sw, sh = int(float64(sw)*scale), int(float64(sh)*scale)
	}
	img := image.NewRGBA(image.Rect(0, 0, sw, sh))
	if splashSmall() {
		draw.Draw(img, img.Rect, src, src.Bounds().Min, draw.Src)
	} else {
		xdraw.CatmullRom.Scale(img, img.Bounds(), src, src.Bounds(), draw.Src, nil)
	}
	at := image.Pt((w-sw)/2, (h-sh)/2)
	return &splash{
		img: img, at: at,
		cx: float64(at.X) + arcCenterX*scale,
		cy: float64(at.Y) + arcCenterY*scale,
		k:  scale / logoScale, ground: ground,
	}
}

// draw paints the splash for the moment t into the elapsed animation.
func (r *renderer) drawSplash(s *splash, elapsed time.Duration) {
	if s == nil {
		fillCanvas(r.dst, navy)
		r.text(r.title, "TECHO5", (r.w-r.width(r.title, "TECHO5"))/2, r.h/2, amber)
		return
	}
	fillCanvas(r.dst, s.ground)
	r.arcs(s, elapsed)
	draw.Draw(r.dst, s.img.Bounds().Add(s.at), s.img, image.Point{}, draw.Over)
	if elapsed >= waitingAfter {
		r.splashWaiting(s)
	}
}

// splashWaiting says what the splash is waiting for, once it has been up long enough that waiting is
// the explanation.
//
// The mark stays until Home Assistant subscribes, which does not happen until somebody accepts the
// device there. Between flashing a unit and adopting it that can be minutes, or as long as it takes
// to walk to a computer, and the screen said nothing at all - so it reads as a device that has hung
// on its first boot. Somebody sat in front of one for ten minutes before finding out that accepting
// the ESPHome prompt was what freed it (techo5-checkers issue #2). It costs two lines to say so.
//
// Not said from the first frame: a device that is adopted already reaches Home Assistant in a couple
// of seconds, and telling that owner to go and do something they did not need to do would be worse
// than saying nothing.
func (r *renderer) splashWaiting(s *splash) {
	// The path is Home Assistant's own menu, which follows Home Assistant's language, not the screen's.
	const where = "Settings > Devices & services > ESPHome"
	what := tr("ui_waiting_for_home_assistant")
	// Below the mark, which reaches within about seventy pixels of the bottom on this panel: the two
	// lines go in what is left rather than over the wordmark. If a panel ever leaves less room than
	// they need, they sit on the bottom edge instead of climbing onto the mark.
	gap, lead := r.s(26), r.s(32)
	y := s.at.Y + s.img.Bounds().Dy() + gap
	if bottom := r.h - r.s(6); y+lead > bottom {
		y = bottom - lead
	}
	r.text(r.tiny, what, (r.w-r.width(r.tiny, what))/2, y, teal)
	r.text(r.tiny, where, (r.w-r.width(r.tiny, where))/2, y+lead, dim)
}

// arcs draws arcCount rings expanding from the mark to both sides, each fading as it travels.
// Only the band the arcs can reach is scanned, and only pixels near a ring are touched.
func (r *renderer) arcs(s *splash, elapsed time.Duration) {
	phase := math.Mod(elapsed.Seconds()/arcPeriod.Seconds(), 1)
	var radii [arcCount]float64
	var fades [arcCount]float64
	for i := range arcCount {
		p := math.Mod(phase+float64(i)/arcCount, 1)
		radii[i] = (arcFrom + p*(arcTo-arcFrom)) * s.k
		fades[i] = (1 - p) * (1 - p) // brighter near the mark, gone at the edge
	}
	to, width := arcTo*s.k, arcWidth*s.k
	x0 := max(int(s.cx-to-width), 0)
	x1 := min(int(s.cx+to+width), r.w-1)
	y0 := max(int(s.cy-to*math.Sin(arcSpread)-width), 0)
	y1 := min(int(s.cy+to*math.Sin(arcSpread)+width), r.h-1)
	pix := r.dst.Pix
	for y := y0; y <= y1; y++ {
		dy := float64(y) - s.cy
		for x := x0; x <= x1; x++ {
			dx := float64(x) - s.cx
			if math.Abs(dy) > math.Abs(dx)*math.Tan(arcSpread) {
				continue // outside the two sideways cones
			}
			d := math.Hypot(dx, dy)
			for i := range arcCount {
				w := math.Abs(d - radii[i])
				if w > width {
					continue
				}
				a := (1 - w/width) * fades[i]
				// soften the cone edges
				edge := 1 - math.Abs(dy)/(math.Abs(dx)*math.Tan(arcSpread)+1e-9)
				a *= math.Min(edge*4, 1)
				o := r.dst.PixOffset(x, y)
				pix[o] = blend(pix[o], teal.R, a)
				pix[o+1] = blend(pix[o+1], teal.G, a)
				pix[o+2] = blend(pix[o+2], teal.B, a)
			}
		}
	}
}

func blend(under, over uint8, a float64) uint8 {
	return uint8(float64(under)*(1-a) + float64(over)*a + 0.5)
}

// homeAssistantHere is what ends the splash: Home Assistant's voice pipeline listening, or, on a
// screen without microphones that has no voice assistant for it to listen to, Home Assistant
// connected and following its entities. Waiting for the pipeline there kept the logo up for good.
func homeAssistantHere() bool {
	if !hasMicrophone() {
		return hastate.Get().Subscribed()
	}
	return voice.Get().Ready()
}
