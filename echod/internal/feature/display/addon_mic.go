//go:build !dot

package display

import (
	"image"
	"image/color"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
)

// Add-on room audio listening mark (mic1, docs/mic1-plan.md): while any add-on is receiving room
// audio, the Show and Spot screens show a small listening mark everywhere room audio flows — in the
// device pill (including over the settings sheet) in amber, and dimmed in the night clock's own red
// on the red night clock so it stays visible without lighting a dark bedroom. Never shown while
// muted (no frames are sent while muted).

// colAddonListening is the listening mark's amber, matching the room-heard amber on both Show and
// Spot.
var colAddonListening = color.RGBA{0xE0, 0x8A, 0x10, 0xff}

// addonMicActive reports whether any add-on is actively receiving room audio; a variable for tests.
var addonMicActive = func() bool {
	if !addons.Here {
		return false
	}
	return addonhost.Get().MicListening()
}

func addonMicListening() bool { return addonMicActive() }

// drawAddonListeningMark draws a small, anti-aliased microphone mark centered at (cx, cy) with
// total height h, using only *paint's vector primitives so it renders cleanly at every screen size
// (Show 5, Show 8, Spot) without external icon fonts.
func (r *paint) drawAddonListeningMark(cx, cy, h int, ink color.RGBA) {
	if h < 8 {
		h = 8
	}
	cw := max(h*3/8, 4)
	ch := max(h*9/16, 6)
	top := cy - h/2
	bot := cy + h/2

	// Microphone capsule.
	capRect := image.Rect(cx-cw/2, top, cx-cw/2+cw, top+ch)
	r.roundFill(capRect, float64(cw)/2, ink, ink)

	// U-shaped cradle around the lower half of the capsule.
	cradleY := float64(top+ch) - float64(cw)/2
	cradleR := float64(cw)/2 + max(float64(h)/8, 1.5)
	sw := max(float64(h)/10, 1.4)
	const segs = 12
	px := float64(cx) + cradleR
	py := cradleY
	for i := 1; i <= segs; i++ {
		ang := math.Pi * float64(i) / segs
		nx := float64(cx) + cradleR*math.Cos(ang)
		ny := cradleY + cradleR*math.Sin(ang)
		r.aaLine(px, py, nx, ny, sw, ink)
		px, py = nx, ny
	}

	// Stand stem and base.
	stemTop := cradleY + cradleR
	stemBot := float64(bot)
	if stemBot > stemTop {
		r.aaLine(float64(cx), stemTop, float64(cx), stemBot, sw, ink)
	}
	baseHalf := float64(cw) / 2
	r.aaLine(float64(cx)-baseHalf, stemBot, float64(cx)+baseHalf, stemBot, sw, ink)
}
