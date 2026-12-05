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
	"net"
	"time"

	xdraw "golang.org/x/image/draw"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Polar mark, drawn while the device comes up, over a bar that fills as each thing the screen
// waits for is there (splashProgress).
//
//go:embed assets/polar.png
var logoPNG []byte

const (
	// logoScale is how much larger than the file the mark is drawn; the file is 330×276.
	logoScale = 1.25

	// The bar under the mark, in pixels on a Show, and how much of the way to the real progress it
	// moves each frame, so a step done is seen to fill rather than jump.
	barWidth, barHeight, barGap = 320, 8, 40
	barEase                     = 0.25

	// splashFrame is how often the splash is looked at again.
	splashFrame = 80 * time.Millisecond

	// splashMin is the least the splash is shown, so a fast connection still shows the mark.
	splashMin = 4 * time.Second

	// noAddressWait is how long after the start a device with no network address waits before the Wi-Fi
	// page opens by itself, ending the splash: long enough for a lease on a slow network, short enough
	// that a fresh unit, or one in a house it has no network for, is not left on the splash.
	noAddressWait = 45 * time.Second

	// noHomeAssistantWait is how long a device with no Home Assistant access waits on the splash for
	// Home Assistant to add it before showing the clock: a device already in a Home Assistant is
	// usually listening well inside it.
	noHomeAssistantWait = 60 * time.Second

	// unreachableWait is how long a device with Home Assistant access waits on the splash for a Home
	// Assistant that does not come (#695): one that moved to a new address, or is down. Well past a
	// Home Assistant restarting, which a device already in it rides out; then the clock, the alarms
	// and the settings, the way to the setup page among them, which the splash had kept from reach.
	unreachableWait = 3 * time.Minute
)

// splashGivesWay is whether the splash ends now, elapsed since the start, and why, for the log: Home
// Assistant listening, or with no access to one everything else ready (both after splashMin), or, while it is not, something ringing, the Wi-Fi page, a
// browser asking to be let into the setup page, Home Assistant having refused the device's access, no
// Home Assistant access after noHomeAssistantWait, or access to one that has not come after
// unreachableWait.
//
// The setup page and a refused token are the way out of a splash that will not end on its own (#706):
// the setup page is where new access is given, and a browser asking to be let in waits for a tap on
// Allow, which the splash covered; and a Home Assistant that refuses the token it has will not come
// however long the splash waits for it.
func splashGivesWay(elapsed time.Duration, here, ready, ringing, wifi, access, refused, asking bool) (bool, string) {
	switch {
	case (here || ready && !access) && elapsed >= splashMin:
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
	// ground is what the mark is drawn on, black as the bootloader's picture is.
	ground = color.RGBA{0, 0, 0, 255}
	accent = color.RGBA{124, 196, 232, 255}
	track  = color.RGBA{42, 42, 42, 255}
)

// splashScale is how large the mark is drawn on a panel w wide. The Shows keep logoScale: their
// bootloaders paint the mark at that size, and the splash has to take over without a jump. The
// Skylight's panel is twice the Show 5's width, and its kernel paints the mark scaled the same way
// (logoScale × 2, centered on black), so there it is drawn in proportion, and so it is on a board that
// says so (splashInProportion): one where nothing paints the mark before the daemon.
func splashScale(w int) float64 {
	if splashInProportion() {
		return logoScale * float64(w) / drawnFor
	}
	return logoScale
}

// splash is the mark, scaled once, and how full its bar is drawn.
type splash struct {
	img  *image.RGBA
	at   image.Point // top-left on the canvas
	k    float64     // how much larger than on a Show the mark is drawn: the bar grows with it
	fill float64     // the bar as drawn, 0 to 1
}

func newSplash(w, h int) *splash {
	src, err := png.Decode(bytes.NewReader(logoPNG))
	if err != nil {
		slog.Error("decoding the logo failed", "err", err)
		return nil
	}
	scale := splashScale(w)
	sw := int(float64(src.Bounds().Dx()) * scale)
	sh := int(float64(src.Bounds().Dy()) * scale)
	img := image.NewRGBA(image.Rect(0, 0, sw, sh))
	xdraw.CatmullRom.Scale(img, img.Bounds(), src, src.Bounds(), draw.Src, nil)
	at := image.Pt((w-sw)/2, (h-sh)/2)
	return &splash{img: img, at: at, k: scale / logoScale}
}

// splashProgress is how much of what the screen waits for is there, 0 to 1: a network address, the
// clock set, and then Home Assistant listening where the device has access to one, or else the
// streamed dashboard's first picture where that stands in for the clock. With the Polar screen
// connected the dashboard is not what comes next, so nothing is waited for there.
func splashProgress(w, h int, access, polar bool) float64 {
	last := true
	switch {
	case access:
		last = homeAssistantHere()
	case polar:
	case dashboard.Get().Idle() && dashboard.Get().Mode() == config.DashboardStreamed:
		// Asking for the stream starts it, so its picture is there when the splash ends.
		last = dashboard.Get().Stream(w, h).Ready
	}
	done := 0
	for _, ok := range []bool{hasAddress(), time.Now().Year() >= 2025, last} {
		if ok {
			done++
		}
	}
	return float64(done) / 3
}

// hasAddress is whether the device has an IPv4 address on a network.
func hasAddress() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		slog.Debug("listing the addresses failed", "err", err)
		return false
	}
	for _, a := range addrs {
		if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil && ip.IP.IsGlobalUnicast() {
			return true
		}
	}
	return false
}

// drawSplash paints one frame of the splash, its bar moving towards progress.
func (r *renderer) drawSplash(s *splash, progress float64) {
	fillCanvas(r.dst, ground)
	if s == nil {
		r.text(r.title, "POLAR", (r.w-r.width(r.title, "POLAR"))/2, r.h/2, amber)
		return
	}
	draw.Draw(r.dst, s.img.Bounds().Add(s.at), s.img, image.Point{}, draw.Over)
	s.fill += (progress - s.fill) * barEase

	width, height := barWidth*s.k, barHeight*s.k
	left := (float64(r.w) - width) / 2
	top := min(float64(s.at.Y+s.img.Bounds().Dy())+barGap*s.k, float64(r.h)-2*height)
	r.capsule(left, top, width, height, track)
	if filled := width * s.fill; filled >= height {
		r.capsule(left, top, filled, height, accent)
	}
}

// capsule fills a bar with round ends, smooth at its edges.
func (r *renderer) capsule(x, y, w, h float64, c color.RGBA) {
	radius := h / 2
	for py := int(y); py <= int(y+h); py++ {
		for px := int(x); px <= int(x+w); px++ {
			// The distance from the line down the middle of the bar, from one end's center to the other's.
			fx, fy := float64(px)+0.5, float64(py)+0.5
			near := math.Max(x+radius, math.Min(fx, x+w-radius))
			cover := math.Min(1, radius+0.5-math.Hypot(fx-near, fy-(y+radius)))
			if cover <= 0 || !(image.Point{px, py}).In(r.dst.Bounds()) {
				continue
			}
			under := r.dst.RGBAAt(px, py)
			mix := func(a, b uint8) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*cover) }
			r.dst.SetRGBA(px, py, color.RGBA{mix(under.R, c.R), mix(under.G, c.G), mix(under.B, c.B), 255})
		}
	}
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
