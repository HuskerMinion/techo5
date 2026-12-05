//go:build !dot

package display

import (
	"image"
	"image/color"
	"math"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// Gentle motion and twilight color for calm skies on the weather page: a slow cloud drift for cloudy
// and partly cloudy conditions, a small flock of chevron birds crossing rarely on clear days,
// twinkling stars and a rare shooting star on clear nights, and a warm tint around sunrise and sunset.
// Every position and brightness is computed directly from time with zero per-frame allocations so
// calm frames stay light on CPU and deterministic for tests.

const (
	// A flock crosses at most once in birdPeriod seconds, gliding slowly across the panel so 250 ms
	// frames read as smooth flight.
	birdPeriod = 240.0
	birdMinDur = 15.0
	birdMaxDur = 25.0

	// Clear-night stars and a rare shooting star, at most once in meteorPeriod seconds.
	starCount    = 14
	meteorPeriod = 180.0
	meteorDur    = 0.9
)

var (
	fxBirdDark  = color.RGBA{0xd8, 0xd4, 0xcc, 0xff}
	fxBirdLight = color.RGBA{0x44, 0x48, 0x52, 0xff}
	fxStarCool  = color.RGBA{0xea, 0xee, 0xf8, 0xff}
	fxStarWarm  = color.RGBA{0xf6, 0xe8, 0xd0, 0xff}
	fxStarLight = color.RGBA{0x5a, 0x62, 0x74, 0xff}
	fxDawnColor = color.RGBA{0xf4, 0x98, 0x5c, 0xff}
	fxDuskColor = color.RGBA{0xea, 0x6e, 0x3a, 0xff}
)

// windowSeed folds a periodic cycle counter into a positive 32-bit-safe seed.
func windowSeed(cycle float64, salt int) int {
	m := int(math.Mod(cycle, 1000003))
	if m < 0 {
		m += 1000003
	}
	return m + salt
}

// cloudDrift is the horizontal offset in pixels for the cloudy weather page's background cloud:
// a slow 90-second drift across about 8% of the panel's width.
func cloudDrift(secs float64, width int) int {
	return int(math.Round(math.Sin(secs*(2*math.Pi/90)) * float64(width) * 0.08))
}

// birdCrossing says whether a flock of birds is crossing at secs, with its window seed and
// progress u in [0, 1).
func birdCrossing(secs float64) (seed int, u float64, ok bool) {
	cycle := math.Floor(secs / birdPeriod)
	seed = windowSeed(cycle, 3000)
	start := 20.0 + rnd(seed, 1)*(birdPeriod-20.0-birdMaxDur)
	dur := birdMinDur + rnd(seed, 2)*(birdMaxDur-birdMinDur)
	inWin := secs - cycle*birdPeriod
	if inWin < start || inWin >= start+dur {
		return 0, 0, false
	}
	return seed, (inWin - start) / dur, true
}

// birdsActive is whether a clear-day flock is currently crossing the panel at secs.
func birdsActive(secs float64) bool {
	_, _, ok := birdCrossing(secs)
	return ok
}

// birds draws a small flock of simple chevron birds crossing the upper sky when a crossing is active.
func (p *paint) birds(secs float64, a image.Rectangle) {
	seed, u, ok := birdCrossing(secs)
	if !ok || a.Empty() {
		return
	}
	w, h := float64(a.Dx()), float64(a.Dy())
	dir := 1.0
	if rnd(seed, 3) < 0.5 {
		dir = -1.0
	}
	baseY := float64(a.Min.Y) + h*(0.14+0.24*rnd(seed, 4))
	slope := (rnd(seed, 5) - 0.5) * h * 0.10
	count := 3 + int(rnd(seed, 6)*3)
	pad := float64(p.s(40))
	leadX := float64(a.Min.X) - pad + u*(w+2*pad)
	if dir < 0 {
		leadX = float64(a.Max.X) + pad - u*(w+2*pad)
	}
	fade := clamp01(u/0.08) * clamp01((1-u)/0.08)
	col, alpha := fxBirdDark, 0.36*fade
	if !dark() {
		col, alpha = fxBirdLight, 0.32*fade
	}
	stroke := math.Max(1, float64(p.s(2))*0.75)
	for i := range count {
		rank := (i + 1) / 2
		side := 0.0
		if i > 0 {
			side = 1.0
			if i%2 == 0 {
				side = -1.0
			}
		}
		bx := leadX - dir*float64(rank)*float64(p.s(18))*(0.85+0.3*rnd(seed+i, 7))
		by := baseY + slope*(u-0.5) + side*float64(rank)*float64(p.s(11))*(0.8+0.4*rnd(seed+i, 8))
		span := float64(p.s(7)) * (0.85 + 0.3*rnd(seed+i, 9))
		flap := math.Sin(secs*5.5 + rnd(seed+i, 10)*6.28)
		wy := span * (0.45*flap - 0.15)
		p.fxLine(bx, by, bx-span, by+wy, stroke, col, alpha)
		p.fxLine(bx, by, bx+span, by+wy, stroke, col, alpha)
	}
}

// shootingStarAt says whether a shooting star is streaking at secs, with its window seed and
// progress u in [0, 1).
func shootingStarAt(secs float64) (seed int, u float64, ok bool) {
	cycle := math.Floor(secs / meteorPeriod)
	seed = windowSeed(cycle, 7000)
	start := 15.0 + rnd(seed, 1)*(meteorPeriod-30.0)
	inWin := secs - cycle*meteorPeriod
	if inWin < start || inWin >= start+meteorDur {
		return 0, 0, false
	}
	return seed, (inWin - start) / meteorDur, true
}

// meteorActive is whether a clear-night shooting star is currently streaking at secs.
func meteorActive(secs float64) bool {
	_, _, ok := shootingStarAt(secs)
	return ok
}

// stars draws a sparse scattering of twinkling stars across the upper sky and, rarely, a shooting star.
func (p *paint) stars(secs float64, a image.Rectangle) {
	if a.Empty() {
		return
	}
	w, h := float64(a.Dx()), float64(a.Dy())
	isDark := dark()
	scale := 1.0
	if !isDark {
		scale = 0.72
	}
	for i := range starCount {
		x := float64(a.Min.X) + w*(0.04+0.92*rnd(i, 101))
		y := float64(a.Min.Y) + h*(0.06+0.62*rnd(i, 102))
		rad := float64(p.s(1)) * (1.0 + 1.2*rnd(i, 103))
		speed := 0.7 + 1.1*rnd(i, 104)
		phase := rnd(i, 105) * 2 * math.Pi
		twinkle := 0.5 + 0.5*math.Sin(secs*speed+phase)
		alpha := (0.14 + 0.38*twinkle*twinkle) * scale
		col := fxStarCool
		if !isDark {
			col = fxStarLight
		} else if i%4 == 0 {
			col = fxStarWarm
		}
		p.fxDisc(x, y, rad, col, alpha)
		if rad >= float64(p.s(2)) && twinkle > 0.7 {
			glint := rad * 2.2
			sw := math.Max(1, float64(p.s(1))*0.7)
			p.fxLine(x-glint, y, x+glint, y, sw, col, alpha*0.45)
			p.fxLine(x, y-glint, x, y+glint, sw, col, alpha*0.45)
		}
	}
	seed, u, ok := shootingStarAt(secs)
	if !ok {
		return
	}
	x0 := float64(a.Min.X) + w*(0.15+0.65*rnd(seed, 2))
	y0 := float64(a.Min.Y) + h*(0.06+0.22*rnd(seed, 3))
	dx := w * (0.18 + 0.10*rnd(seed, 4))
	if rnd(seed, 5) < 0.5 {
		dx = -dx
	}
	dy := h * (0.14 + 0.08*rnd(seed, 6))
	hx, hy := x0+dx*u, y0+dy*u
	tailFrac := 0.28 * clamp01(u/0.25)
	fade := clamp01(u/0.15) * clamp01((1-u)/0.35) * scale
	col := fxStarCool
	if !isDark {
		col = fxStarLight
	}
	stroke := math.Max(1, float64(p.s(2))*0.7)
	// Three tapering segments form the tail without allocating a gradient buffer.
	for k := range 3 {
		f0 := tailFrac * float64(k) / 3
		f1 := tailFrac * float64(k+1) / 3
		segA := fade * (0.55 - 0.17*float64(k))
		p.fxLine(hx-dx*f0, hy-dy*f0, hx-dx*f1, hy-dy*f1, stroke*(1-0.25*float64(k)), col, segA)
	}
	p.fxDisc(hx, hy, math.Max(1.2, float64(p.s(2))*0.75), col, fade*0.8)
}

// twilightWeight is a smooth 0..1 curve peaking at at, rising over before and falling over after.
func twilightWeight(now, at time.Time, before, after time.Duration) float64 {
	dt := now.Sub(at)
	if dt < -before || dt > after {
		return 0
	}
	var u float64
	if dt < 0 {
		u = 1 + float64(dt)/float64(before)
	} else {
		u = 1 - float64(dt)/float64(after)
	}
	return u * u * (3 - 2*u)
}

// sunCache keeps today's sunrise and sunset for the weather page, refreshing once a minute so fast
// animated frames do not format a date or clone the config every frame.
type sunCache struct {
	at        int64
	has       bool
	rise, set time.Time
	ok        bool
	placed    bool
}

// get returns the cached sun times and whether home's place is known, refreshing when the minute
// changes.
func (c *sunCache) get(now time.Time) (rise, set time.Time, ok, placed bool) {
	minute := now.Unix() / 60
	if c.has && c.at == minute {
		return c.rise, c.set, c.ok, c.placed
	}
	c.rise, c.set, c.ok = home.Get().SunTimes(now)
	c.placed = c.ok
	if !c.ok {
		_, _, c.placed = home.Get().Place(now)
	}
	c.at, c.has = minute, true
	return c.rise, c.set, c.ok, c.placed
}

// sunTintAt returns the warm sunrise or sunset color and strength (0..1) at now. When sun times
// are unavailable because the sun does not rise or set at home (polar day or night, placed true),
// it draws no tint; only when home's place is unknown (placed false) does it fall back to 06:45
// and 19:15 local time, matching weather_art.go.
func sunTintAt(now, rise, set time.Time, ok, placed bool) (color.RGBA, float64) {
	if !ok || rise.IsZero() || set.IsZero() {
		if placed {
			return color.RGBA{}, 0
		}
		y, m, d := now.Date()
		loc := now.Location()
		rise = time.Date(y, m, d, 6, 45, 0, 0, loc)
		set = time.Date(y, m, d, 19, 15, 0, 0, loc)
	}
	wRise := twilightWeight(now, rise, 40*time.Minute, 50*time.Minute)
	wSet := twilightWeight(now, set, 50*time.Minute, 40*time.Minute)
	if wRise >= wSet {
		if wRise == 0 {
			return color.RGBA{}, 0
		}
		return fxDawnColor, wRise
	}
	return fxDuskColor, wSet
}

// skySunTint is the twilight tint for the weather page given the active sky effect: full warm tint
// on clear skies, softer through clouds, and none when animation is off or active storms cover the sky.
func skySunTint(now, rise, set time.Time, ok, placed bool, fx skyFx) (color.RGBA, float64) {
	if !fx.calm() {
		return color.RGBA{}, 0
	}
	col, w := sunTintAt(now, rise, set, ok, placed)
	if fx == fxCloudy {
		w *= 0.75
	}
	return col, w
}

// skyTint lays a soft vertical sunrise or sunset wash over a, strongest near the top and fading
// toward the foot so the forecast keeps its contrast.
func (p *paint) skyTint(a image.Rectangle, c color.RGBA, weight float64) {
	if weight <= 0 {
		return
	}
	a = a.Intersect(p.dst.Rect)
	if a.Empty() {
		return
	}
	topA, botA := 0.22*weight, 0.04*weight
	if !dark() {
		topA, botA = 0.16*weight, 0.02*weight
	}
	h := float64(max(a.Dy()-1, 1))
	cr, cg, cb := uint32(c.R), uint32(c.G), uint32(c.B)
	for y := a.Min.Y; y < a.Max.Y; y++ {
		u := 1 - float64(y-a.Min.Y)/h
		alpha := botA + (topA-botA)*u*u
		ia := uint32(alpha*256 + 0.5)
		if ia == 0 {
			continue
		}
		inv := 256 - ia
		off := p.dst.PixOffset(a.Min.X, y)
		row := p.dst.Pix[off : off+a.Dx()*4]
		for i := 0; i < len(row); i += 4 {
			row[i] = uint8((uint32(row[i])*inv + cr*ia + 128) >> 8)
			row[i+1] = uint8((uint32(row[i+1])*inv + cg*ia + 128) >> 8)
			row[i+2] = uint8((uint32(row[i+2])*inv + cb*ia + 128) >> 8)
			row[i+3] = 255
		}
	}
}
