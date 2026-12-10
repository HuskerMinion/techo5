//go:build !dot

package display

import (
	"image"
	"image/color"
	"math"
	"time"
)

// The Jarvis turn screen: a heads-up display's ring in the manner of an arc reactor, thin cyan lines
// glowing on a near-black ground, alone on the page: no words, neither what was heard nor the answer
// (render_jarvis.go). The ring is the sign that the device listens, thinks and answers. From the middle out: a hot core, a ring that swells with the voice,
// a ring of coils, the main ring, a ring of short ticks that rise with the voice, and dashed segments
// around the outside, with a fixed scale and thin rules across the page beyond them.
//
// Listening, the main ring breathes and the inner ring and the ticks swell with the voice being
// heard; thinking, the segments turn, the coils turn against them, and a sweep scans around; answering,
// the rings pulse with the answer being spoken and the segments slow; and when it has said its piece
// the rings come to rest and a ripple goes out from the main ring, and the page that was up before
// comes back (jarvisAfter). A request that failed turns the ring amber, over the line that says why. Dim red at night, as the other turn screens are, and dark lines with no glow on a light
// skin's ground.
//
// One look eases into the next rather than jumping, so what it looked like is kept between frames
// (jarvisNow). The rings are worked out per pixel from the pixel's distance and angle from the middle,
// both kept for the size drawn (jarvisGridFor), so a frame is a few multiplications a pixel.

// The rings' radii, as shares of the main ring's scale R.
const (
	jarvisCore   = 0.30
	jarvisInner  = 0.44
	jarvisThin   = 0.56
	jarvisCoil   = 0.68
	jarvisMain   = 0.84
	jarvisTicks  = 0.885
	jarvisOuter  = 1.0
	jarvisArc    = 1.07
	jarvisScale  = 1.15
	jarvisGuide  = 1.21
	jarvisReach  = 1.24 // nothing is drawn further out than this
	jarvisBandOf = 0.40 // R as a share of the band's height: the guide ring just inside it
)

// jarvisLook is how the ring is moving: what each phase sets and the frames ease toward.
type jarvisLook struct {
	spin    float64 // turns a second of the outer segments; the coils turn against them
	sweep   float64 // the scanning sweep, 0 to 1
	breathe float64 // how deep the main ring's slow breath is
	voice   float64 // how far the rings follow the voice
	warn    float64 // 0 cyan, 1 amber
	bright  float64
}

// jarvisFor is the look for a turn's phase; failed only counts once the turn is over, as the line
// that says why does.
func jarvisFor(phase string, failed bool) jarvisLook {
	switch phase {
	case "listening":
		return jarvisLook{spin: 0.03, breathe: 1, voice: 1, bright: 0.9}
	case "thinking":
		return jarvisLook{spin: 0.12, sweep: 1, breathe: 0.4, bright: 1}
	case "replying":
		return jarvisLook{spin: 0.015, breathe: 0.3, voice: 1, bright: 1}
	}
	return jarvisLook{bright: 0.85, warn: bool01(failed)}
}

// jarvisState is the ring as last drawn, for the next frame to ease from.
var jarvisState struct {
	look       jarvisLook
	rotO, rotI float64 // the segments' and the coils' turn, 0 to 1
	flash      float64 // the ripple going out as a turn ends, 1 to 0
	phase      string
	at         time.Time
	set        bool
}

// jarvisEase is about how long the ring takes to take up a new look; the spin takes longer, so the
// segments run up and run down rather than start and stop.
const (
	jarvisEase     = 0.25
	jarvisSpinEase = 0.5
	jarvisFlash    = 0.3
)

// jarvisAfter is how long a finished turn stays up in the Jarvis style: it has no words to read, so
// only as long as the ring takes to come to rest, and then the page that was up before is back. A
// request that failed stays up as long as an answer would, for its line to be read.
const jarvisAfter = 1500 * time.Millisecond

// jarvisOver is whether a turn that ended since ago, failed or not, is done with in the Jarvis style.
func jarvisOver(failed string, since time.Duration) bool {
	return failed == "" && since >= jarvisAfter && turnStyleValue() == "jarvis"
}

// jarvisNow moves the ring kept toward target, by how long it has been since the last frame, and
// turns it. A first frame, a frame at the same moment as the last (the previews), a clock going back
// or a long pause starts it at the target, turned to where t puts it.
func jarvisNow(target jarvisLook, phase string, now time.Time, t float64) {
	st := &jarvisState
	dt := now.Sub(st.at).Seconds()
	if !st.set || dt <= 0 || dt > 1.5 {
		st.look, st.flash, st.phase, st.at, st.set = target, 0, phase, now, true
		st.rotO, st.rotI = frac(t*0.05), frac(0.37-t*0.08)
		return
	}
	k, ks := 1-math.Exp(-dt/jarvisEase), 1-math.Exp(-dt/jarvisSpinEase)
	l := &st.look
	l.spin += (target.spin - l.spin) * ks
	for _, p := range [][2]*float64{
		{&l.sweep, &target.sweep}, {&l.breathe, &target.breathe}, {&l.voice, &target.voice},
		{&l.warn, &target.warn}, {&l.bright, &target.bright},
	} {
		*p[0] += (*p[1] - *p[0]) * k
	}
	st.rotO = frac(st.rotO + l.spin*dt)
	st.rotI = frac(st.rotI - 1.8*l.spin*dt)
	st.flash *= math.Exp(-dt / jarvisFlash)
	if phase == "lingering" && st.phase != "lingering" {
		st.flash = 1 // said its piece: a ripple goes out as the rings come to rest
	}
	st.phase, st.at = phase, now
}

// jarvisSettled is whether the ring has come to rest in a turn that is over, so no more frames are
// needed. Any other turn screen is settled.
func jarvisSettled(v *eqView, failed bool) bool {
	if v == nil || v.style != "jarvis" || !jarvisState.set {
		return true
	}
	target, l := jarvisFor(v.phase, failed), jarvisState.look
	return math.Abs(l.spin-target.spin) < 0.002 && math.Abs(l.sweep-target.sweep) < 0.01 &&
		math.Abs(l.voice-target.voice) < 0.01 && math.Abs(l.warn-target.warn) < 0.01 &&
		math.Abs(l.bright-target.bright) < 0.01 && math.Abs(l.breathe-target.breathe) < 0.01 &&
		jarvisState.flash < 0.01
}

func frac(x float64) float64 { return x - math.Floor(x) }

// The ring's colors: a light cyan line with a white-hot core, amber for a request that failed, and
// at night dim reds as the other turn screens have.
var (
	jarvisCyan     = color.RGBA{0x4f, 0xd8, 0xff, 255}
	jarvisCyanHot  = color.RGBA{215, 247, 255, 255}
	jarvisAmber    = color.RGBA{0xff, 0xb3, 0x47, 255}
	jarvisAmberHot = color.RGBA{255, 234, 200, 255}
	jarvisRed      = color.RGBA{230, 60, 40, 255}
	jarvisRedHot   = color.RGBA{255, 120, 90, 255}
)

// jarvisColors are the line and the core's colors for warn (0 cyan, 1 amber), at night or by day,
// whether they glow (not on a light ground, where the lines are dark ink), and how strong the light is.
func jarvisColors(night bool, warn float64, ground color.RGBA) (line, hot color.RGBA, glows bool, gain float64) {
	switch {
	case night:
		return jarvisRed, jarvisRedHot, true, 0.5
	case luma(ground.R, ground.G, ground.B) > 128:
		ink := mix(ground, color.RGBA{0, 0, 0, 255}, 0.85)
		return ink, ink, false, 1
	}
	return mix(jarvisCyan, jarvisAmber, warn), mix(jarvisCyanHot, jarvisAmberHot, warn), true, 1
}

// jarvisGrid is each pixel within reach of the middle of a ring of one size: where it is from the
// middle, and its distance (in R) and angle (in turns, from the top, clockwise).
type jarvisGrid struct {
	dx, dy []int16
	r, a   []float32
}

// jarvisGrids keeps the grids for the sizes drawn lately: the turn screen's, and the Spot's.
var jarvisGrids = map[int]*jarvisGrid{}

// jarvisGridFor is the grid for a ring of scale R pixels, worked out the first time it is asked for.
func jarvisGridFor(R int) *jarvisGrid {
	if g := jarvisGrids[R]; g != nil {
		return g
	}
	if len(jarvisGrids) >= 3 {
		clear(jarvisGrids)
	}
	g := &jarvisGrid{}
	half := int(float64(R)*jarvisReach) + 1
	for y := -half; y < half; y++ {
		for x := -half; x < half; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			rr := math.Hypot(px, py) / float64(R)
			if rr > jarvisReach {
				continue
			}
			g.dx, g.dy = append(g.dx, int16(x)), append(g.dy, int16(y))
			g.r, g.a = append(g.r, float32(rr)), append(g.a, float32(jarvisAngle(px, py)))
		}
	}
	jarvisGrids[R] = g
	return g
}

// jarvisAngle is the angle of x, y from the middle in turns, 0 at the top and going clockwise.
func jarvisAngle(x, y float64) float64 {
	return frac(math.Atan2(y, x)/(2*math.Pi) + 0.25)
}

// jarvisGlowReach is how far a ring's glow goes, in its own reach: to nothing there, so a pixel past it
// has none to work out.
const jarvisGlowReach = 3.0

// jarvisRing is one moment of the ring: everything a pixel's light is worked out from.
type jarvisRing struct {
	px         float64 // one pixel, in R
	rotO, rotI float64
	sweepAt    float64 // where the sweep's edge is, in turns
	sweep      float64
	breath     float64 // -1 to 1, times the depth
	e          float64 // the voice, 0 to 1, times how far the rings follow it
	bright     float64
	flash      float64
	voice      float64
	level      []float64
	scale      bool // the fixed scale and the guide ring, outside the segments

	// The light of the rings by distance alone, jarvisSub steps to a pixel (prepare): what every pixel
	// at that distance has, and the dashed rings' before their dashes.
	base, coil, outer, arc []jarvisLight
}

// jarvisLight is light at a point: solid is the lines, glow the light around them, and hot the
// white-hot core.
type jarvisLight struct{ solid, glow, hot float32 }

// jarvisSub is how many steps a pixel the rings' light by distance is kept in.
const jarvisSub = 4

// jarvisTables are the frames' tables by distance, kept from one frame to the next.
var jarvisTables struct{ base, coil, outer, arc []jarvisLight }

// ringLight is a ring at rc, hw either side of it, at rr, all in R with px to a pixel: how much of the
// pixel it covers, and its glow falling away over gw, to nothing jarvisGlowReach times gw out.
func ringLight(rr, rc, hw, gw, px float64) (cov, glow float64) {
	if hw < 0.6*px {
		hw = 0.6 * px
	}
	d := (math.Abs(rr-rc) - hw) / px
	cov = clamp01(0.5 - d)
	if gw > 0 {
		q := 0.0
		if d > 0 {
			q = d * px / gw
		}
		if q < jarvisGlowReach {
			fall := 1 - q/jarvisGlowReach
			glow = fall * fall / (1 + q*q)
		}
	}
	return cov, glow
}

// prepare works out the rings' light by distance for this moment, for a ring of scale 1/px pixels.
func (j *jarvisRing) prepare() {
	n := int(jarvisReach/j.px*jarvisSub) + 2
	t := &jarvisTables
	for _, tb := range []*[]jarvisLight{&t.base, &t.coil, &t.outer, &t.arc} {
		if cap(*tb) < n {
			*tb = make([]jarvisLight, n)
		}
		*tb = (*tb)[:n]
		clear(*tb)
	}
	j.base, j.coil, j.outer, j.arc = t.base, t.coil, t.outer, t.arc
	px, b := j.px, j.bright
	add := func(l *jarvisLight, rr, rc, hw, gw, s, g float64) {
		if math.Abs(rr-rc) > hw+max(gw*jarvisGlowReach, 2*px) {
			return
		}
		cov, glow := ringLight(rr, rc, hw, gw, px)
		l.solid += float32(s * cov)
		l.glow += float32(g * glow)
	}
	inner := jarvisInner + 0.08*j.e + 0.01*j.breath
	main := jarvisMain*(1+0.018*j.breath) + 0.02*j.e
	ripple := jarvisMain + 0.34*(1-j.flash)
	for k := range n {
		rr := (float64(k) + 0.5) * px / jarvisSub
		l := &j.base[k]
		// The core: white-hot in the middle, swelling with the voice.
		if q := rr / (jarvisCore * (1 + 0.2*j.e)); q < 1 {
			f := 1 - q
			l.hot += float32(f * f * (0.55 + 0.45*j.e) * b)
			l.glow += float32(f * 0.4 * b)
		}
		add(l, rr, jarvisCore, 0.006, 0.03, 0.55*b, 0.2*b)
		// The inner ring, swelling and brightening with the voice.
		add(l, rr, inner, 0.012+0.028*j.e, 0.06, (0.5+0.5*j.e)*b, (0.25+0.5*j.e)*b)
		add(l, rr, jarvisThin, 0, 0, 0.45*b, 0)
		// The coils' two thin rings; the coils between them are dashed (shade).
		add(l, rr, jarvisCoil-0.058, 0, 0, 0.3*b, 0)
		add(l, rr, jarvisCoil+0.058, 0, 0, 0.3*b, 0)
		add(&j.coil[k], rr, jarvisCoil, 0.04, 0.025, 0.5*b, 0.15*b)
		// The main ring, breathing, and pulsing with the voice.
		add(l, rr, main, 0.02+0.01*j.e, 0.07, b, 0.6*(0.6+0.4*j.e)*b)
		// The ripple going out as a turn ends.
		if j.flash > 0.01 {
			add(l, rr, ripple, 0.008, 0.05, 0.6*j.flash, 0.5*j.flash)
		}
		// The outer segments and the thin arcs outside them, dashed (shade).
		add(&j.outer[k], rr, jarvisOuter, 0.016, 0.025, 0.85*b, 0.3*b)
		add(&j.arc[k], rr, jarvisArc, 0.005, 0, 0.6*b, 0)
		if j.scale {
			add(l, rr, jarvisGuide, 0, 0, 0.25, 0)
		}
	}
}

// jarvisOuterDashes are the outer ring's segments, in turns: long and short, as a heads-up display's.
var jarvisOuterDashes = [][2]float64{
	{0, 0.17}, {0.2, 0.25}, {0.28, 0.45}, {0.5, 0.53}, {0.56, 0.74}, {0.78, 0.92}, {0.95, 0.97},
}

// jarvisArcs are the two thin arcs just outside the segments, turning slowly the other way.
var jarvisArcs = [][2]float64{{0.05, 0.2}, {0.55, 0.7}}

// inDashes is how far into the nearest of dashes, turned by rot, angle a lies, in turns (both in
// turns): positive inside a dash, negative outside. Times the pixels to a whole turn, plus a half, it
// is how much of a pixel there the dash covers.
func inDashes(a, rot float64, dashes [][2]float64) float64 {
	u := frac(a - rot)
	best := -1.0
	for _, d := range dashes {
		if in := min(u-d[0], d[1]-u); in > best {
			best = in
		}
	}
	return best
}

// inRepeat is inDashes for n equal dashes, each duty of its share of the turn.
func inRepeat(a, rot float64, n int, duty float64) float64 {
	u := frac((a - rot) * float64(n))
	in := min(u, duty-u)
	if u > duty {
		in = -min(u-duty, 1-u)
	}
	return in / float64(n)
}

// shade is the light at a pixel rr from the middle (in R) at angle a (in turns): the rings by
// distance (prepare), then what goes by the angle too.
func (j *jarvisRing) shade(rr, a float64) (solid, glow, hot float64) {
	px := j.px
	k := min(int(rr/px*jarvisSub), len(j.base)-1)
	l := j.base[k]
	solid, glow, hot = float64(l.solid), float64(l.glow), float64(l.hot)
	circ := 2 * math.Pi * rr / px // pixels to a whole turn here
	// The coils, turning against the segments.
	// Their glow, and the segments', ends softly past a dash's end rather than in a cut.
	soft := circ * px / 0.05
	if c := j.coil[k]; c.solid+c.glow > 0.002 {
		in := inRepeat(a, j.rotI, 10, 0.7)
		solid += float64(c.solid) * clamp01(0.5+in*circ)
		glow += float64(c.glow) * clamp01(0.5+in*soft)
	}
	// The ticks, rising with the voice: the low voices at the top, mirrored left and right.
	if rr > jarvisTicks-px && rr < jarvisTicks+0.11 {
		i := int(a*72) % 36
		if i >= 18 {
			i = 35 - i
		}
		lvl := 0.0
		if n := len(j.level); n > 0 {
			lvl = j.level[min(i*n/18, n-1)]
		}
		top := jarvisTicks + 0.012 + 0.085*lvl*j.voice
		if cov := clamp01(0.5-(jarvisTicks-rr)/px) * clamp01(0.5-(rr-top)/px); cov > 0 {
			cov *= clamp01(0.5 + inRepeat(a, 0, 72, 0.45)*circ)
			solid += 0.7 * cov * j.bright
			glow += 0.2 * cov * j.bright
		}
	}
	// The outer segments and the thin arcs outside them.
	if c := j.outer[k]; c.solid+c.glow > 0.002 {
		in := inDashes(a, j.rotO, jarvisOuterDashes)
		solid += float64(c.solid) * clamp01(0.5+in*circ)
		glow += float64(c.glow) * clamp01(0.5+in*soft)
	}
	if c := j.arc[k]; c.solid > 0.002 {
		solid += float64(c.solid) * clamp01(0.5+inDashes(a, -0.6*j.rotO, jarvisArcs)*circ)
	}
	// The fixed scale: a mark every 3 degrees and a long one every 30.
	if j.scale && rr > jarvisScale-0.05 && rr < jarvisScale+0.03 {
		in := jarvisScale - 0.02
		if int(math.Round(a*120))%10 == 0 {
			in = jarvisScale - 0.045
		}
		if cov := clamp01(0.5-(in-rr)/px) * clamp01(0.5-(rr-jarvisScale-0.02)/px); cov > 0 {
			solid += 0.35 * cov * clamp01(0.5+inRepeat(a, -0.175/120, 120, 0.35)*circ)
		}
	}
	// The sweep, scanning around while it thinks: a bright edge and a fading wake behind it.
	if j.sweep > 0.01 && rr > 0.3 && rr < 1.05 {
		if d := frac(j.sweepAt - a); d < 0.2 {
			f := 1 - d/0.2
			glow += j.sweep * 0.6 * f * f
			if dp := d * circ; dp < 1.5 {
				solid += j.sweep * 0.7 * (1.5 - dp) / 1.5
			}
		}
	}
	return solid, glow, hot
}

// paint lays the ring's light on dst around cx, cy, for each pixel of g, in line and hot: added to
// the ground where it glows, or as ink on a light ground.
func (j *jarvisRing) paint(dst *image.RGBA, g *jarvisGrid, cx, cy int, line, hot color.RGBA, glows bool, gain float64) {
	b := dst.Rect
	for i := range g.r {
		x, y := cx+int(g.dx[i]), cy+int(g.dy[i])
		if x < b.Min.X || y < b.Min.Y || x >= b.Max.X || y >= b.Max.Y {
			continue
		}
		s, gl, h := j.shade(float64(g.r[i]), float64(g.a[i]))
		jarvisPut(dst, x, y, s, gl, h, line, hot, glows, gain)
	}
}

// jarvisPut lays solid, glow and hot light at x, y on dst.
func jarvisPut(dst *image.RGBA, x, y int, solid, glow, hot float64, line, hotC color.RGBA, glows bool, gain float64) {
	if !glows {
		turnPut(dst, x, y, line, clamp01(solid+hot))
		return
	}
	l := (solid + 0.55*glow) * gain
	h := hot * gain
	if l < 0.004 && h < 0.004 {
		return
	}
	o := dst.PixOffset(x, y)
	p := dst.Pix[o : o+4 : o+4]
	add := func(v uint8, c1, c2 uint8) uint8 {
		return uint8(min(255, float64(v)+float64(c1)*l+float64(c2)*h+0.5))
	}
	p[0], p[1], p[2], p[3] = add(p[0], line.R, hotC.R), add(p[1], line.G, hotC.G), add(p[2], line.B, hotC.B), 255
}

// jarvisRules are the thin rules either side of the ring across band, at its middle's height, with a
// mark every so often and a short upright one at each end: the page's heads-up display.
func jarvisRules(dst *image.RGBA, band image.Rectangle, cx, cy int, R float64, line color.RGBA, glows bool, gain float64) {
	pad := int(R * 0.12)
	gapR := int(R * 1.32)
	step := max(int(R*0.22), 6)
	mark := max(int(R*0.035), 2)
	end := max(int(R*0.07), 3)
	alpha := 0.32 * gain
	put := func(x, y int, a float64) {
		if glows {
			jarvisPut(dst, x, y, a, 0, 0, line, line, true, 1)
		} else {
			turnPut(dst, x, y, line, a)
		}
	}
	for _, side := range [][2]int{{band.Min.X + pad, cx - gapR}, {cx + gapR, band.Max.X - pad}} {
		if side[1]-side[0] < step {
			continue
		}
		for x := side[0]; x < side[1]; x++ {
			put(x, cy, alpha)
		}
		for x := side[0]; x <= side[1]; x += step {
			for y := cy - mark; y <= cy+mark; y++ {
				put(x, y, alpha*0.8)
			}
		}
		for _, x := range []int{side[0], side[1]} {
			for y := cy - end; y <= cy+end; y++ {
				put(x, y, alpha*1.3)
			}
		}
	}
}

// drawJarvis draws the ring in the middle of band, over ground, for the turn in v at now; failed is
// a request that came to nothing.
func drawJarvis(dst *image.RGBA, band image.Rectangle, v *eqView, failed bool, now time.Time, ground color.RGBA) {
	t := float64(now.UnixMilli()%(1<<40)) / 1000
	jarvisNow(jarvisFor(v.phase, failed), v.phase, now, t)
	st := &jarvisState
	R := max(math.Round(float64(keptBand(band).Dy())*jarvisBandOf), 8)
	cx, cy := (band.Min.X+band.Max.X)/2, (band.Min.Y+band.Max.Y)/2
	line, hot, glows, gain := jarvisColors(v.night, st.look.warn, ground)
	jarvisRules(dst, band, cx, cy, R, line, glows, gain)
	j := jarvisRing{
		px: 1 / R, rotO: st.rotO, rotI: st.rotI, sweepAt: frac(t * 0.3), sweep: st.look.sweep,
		breath: st.look.breathe * math.Sin(t*2.1), e: turnEnergy(v) * st.look.voice, bright: st.look.bright,
		flash: st.flash, voice: st.look.voice, level: v.level, scale: true,
	}
	j.prepare()
	j.paint(dst, jarvisGridFor(int(R)), cx, cy, line, hot, glows, gain)
}
