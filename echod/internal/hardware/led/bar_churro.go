//go:build churro

package led

import (
	"math"
	"slices"
	"time"
)

// barMotions are the effects the Echo Pop draws its own way (techo5-dot#219). A motion made for twelve
// segments round a ring loses its shape on the Pop's five LEDs in a row: each LED shows the brightest of
// the two or three segments it covers, so a gap of one or two segments is never seen, and what crosses the
// ring's seam jumps from one end of the bar to the other. These are drawn an LED at a time and end where
// the bar does.
var barMotions = map[string]func(Palette) Frame{
	EffectRipple:          barRipple,
	EffectOceanRipple:     barRipple,
	EffectStandingWave:    barStanding,
	EffectTwinkle:         barTwinkle,
	EffectRainbowTwinkle:  barTwinkle,
	EffectForestTwinkle:   barTwinkle,
	EffectComet:           barComet,
	EffectFireComet:       barComet,
	EffectIceComet:        barComet,
	EffectChase:           barChase,
	EffectRainbowChase:    barChase,
	EffectScanner:         barScanner,
	EffectIceScanner:      barScanner,
	EffectPinwheel:        barPinwheel,
	EffectRainbowPinwheel: barPinwheel,
	EffectSpiral:          barSpiral,
	EffectSunsetSpiral:    barSpiral,
	EffectWipe:            barWipe,
	EffectHelix:           barHelix,
	EffectDNA:             barHelix,
	EffectOrbits:          barOrbits,
	EffectRainbowOrbits:   barOrbits,
	EffectBounce:          barBounce,
	EffectPacMan:          barPacman,
	EffectBeacon:          barBeacon,
	EffectRainbow:         barSpin,
}

// barLast is the rightmost LED.
const barLast = barModules - 1

// onBar is a frame of the bar's LEDs, left to right, as the segments they are written through.
func onBar(draw func(out []Color, elapsed time.Duration)) Frame {
	return func(elapsed time.Duration) []Color {
		out := make([]Color, barModules)
		draw(out, elapsed)
		return Spread(out)
	}
}

// through01 is how far through its period a repeating motion is, 0 to 1.
func through01(elapsed, period time.Duration) float64 {
	return float64(elapsed%period) / float64(period)
}

// there is a motion from 0 to 1 and back, evenly, once a period.
func there(elapsed, period time.Duration) float64 {
	return 1 - math.Abs(2*through01(elapsed, period)-1)
}

// barDot adds a glow centered between or on LEDs. It does not come back in at the other end.
func barDot(out []Color, at float64, c Color, width float64) {
	for i := range out {
		if d := math.Abs(float64(i) - at); d < width {
			f := 1 - d/width
			out[i] = add(out[i], scale(c, f*f))
		}
	}
}

// hotFirst is a palette from its brightest end, for a head with a tail or a glow. Ice runs the other way, and
// a head in its darkest blue is hardly there on the bar.
func hotFirst(p Palette) Palette {
	if n := len(p); n > 1 && max(p[n-1].R, p[n-1].G, p[n-1].B) > max(p[0].R, p[0].G, p[0].B) {
		p = slices.Clone(p)
		slices.Reverse(p)
	}
	return p
}

// barRipple is one crest crossing over a low glow, where the ring has two: two are never apart on five LEDs.
func barRipple(p Palette) Frame {
	const (
		period = 2400 * time.Millisecond
		width  = 2.2
		glow   = 0.08
	)
	return onBar(func(out []Color, elapsed time.Duration) {
		at := -width + through01(elapsed, period)*(barLast+2*width)
		for i := range out {
			c := 0.0
			if d := math.Abs(float64(i) - at); d < width {
				c = (1 + math.Cos(math.Pi*d/width)) / 2
			}
			out[i] = p.Shade(c, glow+(1-glow)*c)
		}
	})
}

// barStanding keeps the second and fourth LED still and dark, and the three beside them come and go.
func barStanding(p Palette) Frame {
	const period = 2600 * time.Millisecond
	return onBar(func(out []Color, elapsed time.Duration) {
		swell := math.Abs(math.Cos(2 * math.Pi * through01(elapsed, period)))
		for i := 0; i < len(out); i += 2 {
			out[i] = p.Shade(swell, 0.04+0.96*swell)
		}
	})
}

// barTwinkle gives every LED one spark of its own. With one a segment, two or three of different colors
// share an LED, and the color changes as they take turns being the brightest.
func barTwinkle(p Palette) Frame {
	ring := twinkle(p)
	return func(elapsed time.Duration) []Color {
		return Spread(ring(elapsed)[:barModules])
	}
}

// barComet runs off the end, tail and all, before the next one comes in: quicker from LED to LED than the
// ring's, which spends most of its lap on segments an LED already shows.
func barComet(p Palette) Frame {
	const perLED = 100 * time.Millisecond
	tail := []float64{1, 0.4, 0.1}
	p = hotFirst(p)
	return onBar(func(out []Color, elapsed time.Duration) {
		head := int(elapsed/perLED) % (barModules + len(tail) - 1)
		for i, f := range tail {
			if at := head - i; at >= 0 && at < len(out) {
				out[at] = scale(p.Along(float64(i)/float64(len(tail)-1)), f)
			}
		}
	})
}

// barSpacing is how far apart the lamps of a marquee and the arms of a wheel are: one lit, two dark.
const barSpacing = 3

// barChase is the marquee: every third LED, a step at a time, each lamp keeping its color as it goes.
func barChase(p Palette) Frame {
	const step = 180 * time.Millisecond
	return onBar(func(out []Color, elapsed time.Duration) {
		off := int(elapsed / step)
		for i := range out {
			if (i-off)%barSpacing == 0 {
				out[i] = p.Nth((i - off) / barSpacing)
			}
		}
	})
}

// barPinwheel is the same lamps gliding instead of stepping, split evenly between the LEDs each is between.
func barPinwheel(p Palette) Frame {
	const perLED = 260 * time.Millisecond
	return onBar(func(out []Color, elapsed time.Duration) {
		at := float64(elapsed) / float64(perLED)
		for i := range out {
			turns := (float64(i) - at) / barSpacing
			arm := math.Round(turns)
			if d := math.Abs(turns-arm) * barSpacing; d < 1 {
				out[i] = scale(p.Nth(int(arm)), 1-d)
			}
		}
	})
}

// barScanner's eye turns at the ends of the bar, its glow staying on its own side.
func barScanner(p Palette) Frame {
	const (
		period = 1800 * time.Millisecond
		width  = 1.6
	)
	p = hotFirst(p)
	return onBar(func(out []Color, elapsed time.Duration) {
		head := there(elapsed, period) * barLast
		for i := range out {
			if d := math.Abs(float64(i)-head) / width; d < 1 {
				out[i] = p.Shade(d, (1-d)*(1-d))
			}
		}
	})
}

// barSpin is the palette once along the bar, one color an LED. Through segments, an LED takes each channel at
// the brightest of the two or three neighboring colors it covers, and blue, between cyan and violet, always
// came out pale.
func barSpin(p Palette) Frame {
	const revolution = 1500 * time.Millisecond
	return onBar(func(out []Color, elapsed time.Duration) {
		phase := through01(elapsed, revolution)
		for i := range out {
			out[i] = p.At(float64(i)/barModules + phase)
		}
	})
}

// barSpiral falls off much faster than the ring's gradient: neighbors on the bar light each other up. In one
// color it goes all the way to dark. A palette's dark end is a color to be seen, which the bright end beside it
// drowns: there the dark colors get more of the bar and all their light, and the bright end gives some of its up.
func barSpiral(p Palette) Frame {
	const revolution = 1800 * time.Millisecond
	return onBar(func(out []Color, elapsed time.Duration) {
		phase := through01(elapsed, revolution)
		for i := range out {
			f := 1 - math.Mod(float64(i)/barModules-phase+1, 1)
			if len(p) > 1 {
				out[i] = scale(p.Along(f*f), 1-0.4*f*f)
			} else {
				out[i] = scale(p.Along(f), f*f*f)
			}
		}
	})
}

// barWipe fills from the left and empties again, each LED coming up in its own fifth of the way, so that
// over a period the bar is dark for as long as it is lit.
func barWipe(p Palette) Frame {
	const period = 2400 * time.Millisecond
	return onBar(func(out []Color, elapsed time.Duration) {
		x := there(elapsed, period)
		for i := range out {
			out[i] = scale(p.Along(x), math.Max(0, math.Min(1, x*barModules-float64(i))))
		}
	})
}

// barHelix is two dots swinging from end to end against each other, crossing in the middle.
func barHelix(p Palette) Frame {
	const period = 2400 * time.Millisecond
	return onBar(func(out []Color, elapsed time.Duration) {
		swing := math.Cos(2*math.Pi*through01(elapsed, period)) * barLast / 2
		barDot(out, barLast/2.0+swing, p.Nth(0), 1.3)
		barDot(out, barLast/2.0-swing, p.Nth(1), 1.3)
	})
}

// barOrbits is two dots, where the ring has three, going from end to end at speeds that do not divide each
// other. Their colors are from opposite sides of the palette, to stay apart when they pass.
func barOrbits(p Palette) Frame {
	const (
		one   = 2300 * time.Millisecond
		other = 3700 * time.Millisecond
	)
	return onBar(func(out []Color, elapsed time.Duration) {
		barDot(out, there(elapsed, one)*barLast, p.Nth(0), 1.2)
		barDot(out, (1-there(elapsed, other))*barLast, p.Nth(len(p)/2), 1.2)
	})
}

// barBounce is the ring's ball with the left end as the ground.
func barBounce(p Palette) Frame {
	height := bounceHeight()
	return onBar(func(out []Color, elapsed time.Duration) {
		at := height(elapsed)
		barDot(out, at*barLast, p.Along(at), 1.4)
	})
}

// barPacman eats two pellets on his way, with a dark LED before each, and never closes so far that he is gone.
// Once he has left, the pellets come back one after the other, and he comes in when they are all there.
func barPacman(p Palette) Frame {
	const (
		walk   = 2800 * time.Millisecond
		pellet = 300 * time.Millisecond
		again  = 3 * pellet // two pellets, and a moment with both
		chomp  = 280 * time.Millisecond
	)
	return onBar(func(out []Color, elapsed time.Duration) {
		elapsed %= walk + again
		if elapsed >= walk {
			back := float64(elapsed-walk) / float64(pellet)
			for i := 2; i < len(out); i += 2 {
				out[i] = scale(p.Nth(1), math.Max(0, math.Min(1, back-float64(i/2-1))))
			}
			return
		}
		at := -1 + through01(elapsed, walk)*(barModules+1)
		for i := 2; i < len(out); i += 2 {
			if float64(i) > at+0.5 {
				out[i] = p.Nth(1)
			}
		}
		him := scale(p.Nth(0), 0.6+0.4*there(elapsed, chomp))
		for i := range out {
			// Evenly between the two LEDs he is between, so that he is as bright there as on one.
			if d := math.Abs(float64(i) - at); d < 1 {
				out[i] = add(scale(out[i], d), scale(him, 1-d))
			}
		}
	})
}

// barBeacon crosses the bar and leaves it. The LED nearest its middle is at the hot end of the palette all the
// while: if that followed how near it is, the white would come and go from LED to LED, which looks like a
// jitter. The color falls off much faster than the light, and no further than the palette's second color, so
// what is beside the white is a clear red.
func barBeacon(p Palette) Frame {
	const (
		period = 900 * time.Millisecond
		width  = 2.5
		core   = 0.5 // half an LED: one LED is always within it
		edge   = 1.0 / 3
	)
	return onBar(func(out []Color, elapsed time.Duration) {
		at := -width + through01(elapsed, period)*(barLast+2*width)
		for i := range out {
			if d := math.Abs(float64(i) - at); d < width {
				f := math.Min(1, (width-d)/(width-core))
				out[i] = scale(p.Along(edge+(1-edge)*math.Pow(f, 6)), f)
			}
		}
	})
}
