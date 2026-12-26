package led

import "math"

// HomeAssistant is Home Assistant's brand blue.
var HomeAssistant = Color{R: 0x18, G: 0xBC, B: 0xF2}

// Setup is the orange an Echo shows while it waits to be set up: first run still to do (Splash).
var Setup = Color{R: 0xFF, G: 0x8C, B: 0x00}

// Solid is every segment in one color.
func Solid(c Color) []Color {
	out := make([]Color, Segments)
	for i := range out {
		out[i] = c
	}
	return out
}

const (
	// quietScale is the linear PWM factor applied to status animations during quiet hours (techo5-dot#83):
	// soft enough for a dark bedroom without lighting the walls, bright enough to see the Dot heard you.
	quietScale = 0.15

	// quietMinPeak matches babymon's Dimmest {10, 5, 0}: frames already at or below this peak are left as
	// they are, and dimmed status animations never drop a lit frame's peak below it.
	quietMinPeak = 10
)

// dimSegments scales a ring frame down for quiet hours while keeping dark segments dark, preserving hue
// ratios across segments, and leaving already-minimal indicators at or below quietMinPeak untouched.
func dimSegments(in []Color) []Color {
	var peak uint8
	for _, c := range in {
		peak = max(peak, c.R, c.G, c.B)
	}
	if peak <= quietMinPeak {
		return in
	}
	f := max(float64(quietMinPeak), float64(peak)*quietScale) / float64(peak)
	out := make([]Color, len(in))
	for i, c := range in {
		if c == (Color{}) {
			continue
		}
		out[i] = dimLit(c, f)
	}
	return out
}

// Arc lights a clockwise fraction of the ring, from 0 to 1, dimming the leading segment by
// whatever is left over. Twelve segments cannot show thirty volume steps, so the partial
// segment is what makes each step visible — the same trick Amazon's firmware used.
//
// It fills from segment 11 so the arc grows across the front of the device.
func Arc(fraction float64, c Color) []Color { return arcOf(fraction, Palette{c}) }

// Volume is the level as an arc in the meter's colors: green while quiet, amber as it gets loud,
// red at the top. Since arcOf takes the color from where a segment sits rather than from how far
// along the fill it is, the same step is always the same color, and how loud the device is about to
// be can be read without counting segments.
func Volume(fraction float64) []Color { return arcOf(fraction, vu) }

// arcOf is the same arc in a palette's colors, laid along the fill rather than round the ring: the
// far end of the arc is the far end of the palette, so how full it is says something on its own.
func arcOf(fraction float64, p Palette) []Color {
	fraction = math.Max(0, math.Min(1, fraction))
	lit := fraction * Segments

	out := make([]Color, Segments)
	for i := range Segments {
		remaining := lit - float64(i)
		if remaining <= 0 {
			break
		}
		part := math.Min(1, remaining)
		out[(11+i)%Segments] = scale(p.Along(float64(i)/(Segments-1)), part)
	}
	return out
}

// dimLit scales a color down without letting it go dark: its strongest channel stays at 1 or more.
func dimLit(c Color, f float64) Color {
	d := scale(c, f)
	if d == (Color{}) {
		switch {
		case c.R >= c.G && c.R >= c.B:
			d.R = 1
		case c.G >= c.B:
			d.G = 1
		default:
			d.B = 1
		}
	}
	return d
}

// scale dims a color. The channels are linear brightness, so this is the whole of it.
func scale(c Color, f float64) Color {
	clamp := func(v byte) byte { return byte(math.Round(math.Max(0, math.Min(255, float64(v)*f)))) }
	return Color{R: clamp(c.R), G: clamp(c.G), B: clamp(c.B)}
}

// add lays one color on top of another, holding at full scale. It is what two lights in the same
// place do, so effects with more than one thing moving add rather than assign: two dots crossing
// brighten each other instead of one erasing the other for a frame.
func add(a, b Color) Color {
	sum := func(x, y byte) byte {
		if int(x)+int(y) > 255 {
			return 255
		}
		return x + y
	}
	return Color{R: sum(a.R, b.R), G: sum(a.G, b.G), B: sum(a.B, b.B)}
}

// blend mixes two colors, f of the way from a to b. The channels are linear brightness, so there is
// nothing to it but interpolation.
func blend(a, b Color, f float64) Color {
	f = math.Max(0, math.Min(1, f))
	mix := func(x, y byte) byte {
		return byte(math.Round(float64(x) + (float64(y)-float64(x))*f))
	}
	return Color{R: mix(a.R, b.R), G: mix(a.G, b.G), B: mix(a.B, b.B)}
}

// hue converts a 0-1 position on the color wheel to full-saturation RGB.
func hue(h float64) Color {
	x := math.Mod(h*6, 6)
	ramp := func(v float64) byte { return byte(math.Round(math.Max(0, math.Min(1, v)) * 255)) }
	switch int(x) {
	case 0:
		return Color{R: 255, G: ramp(x), B: 0}
	case 1:
		return Color{R: ramp(2 - x), G: 255, B: 0}
	case 2:
		return Color{R: 0, G: 255, B: ramp(x - 2)}
	case 3:
		return Color{R: 0, G: ramp(4 - x), B: 255}
	case 4:
		return Color{R: ramp(x - 4), G: 0, B: 255}
	default:
		return Color{R: 255, G: 0, B: ramp(6 - x)}
	}
}

// toHSV is a color's hue (0-1 round the wheel), saturation and value (each 0-1).
func toHSV(c Color) (h, s, v float64) {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	hi, lo := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	v = hi
	d := hi - lo
	if hi > 0 {
		s = d / hi
	}
	if d == 0 {
		return 0, s, v
	}
	switch hi {
	case r:
		h = math.Mod((g-b)/d, 6)
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return math.Mod(h/6+1, 1), s, v
}

// fromHSV is toHSV's inverse.
func fromHSV(h, s, v float64) Color {
	h = math.Mod(math.Mod(h, 1)+1, 1) * 6
	s, v = math.Max(0, math.Min(1, s)), math.Max(0, math.Min(1, v))
	c := v * s
	x := c * (1 - math.Abs(math.Mod(h, 2)-1))
	var r, g, b float64
	switch int(h) {
	case 0:
		r, g = c, x
	case 1:
		r, g = x, c
	case 2:
		g, b = c, x
	case 3:
		g, b = x, c
	case 4:
		r, b = x, c
	default:
		r, b = c, x
	}
	m := v - c
	to := func(f float64) byte { return byte(math.Round((f + m) * 255)) }
	return Color{R: to(r), G: to(g), B: to(b)}
}
