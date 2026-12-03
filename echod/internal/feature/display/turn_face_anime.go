//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"math"
	"time"
)

// The anime face, Rainbow and anime face's (render_rainbow_face.go): a girl's face of glowing lines in
// the manner of the drawn ones, big eyes with a colored iris, a dark pupil and two catchlights under a
// thick upper lid that flicks out into lashes, a small mouth in rose, a blush on the cheeks, and her
// hair as a glowing outline: the crown, a fringe of three locks, and long strands down each side. It
// moves as the Face style's face does (turn_face.go), from the same expressions eased the same way:
// wide-eyed listening, the eyes swelling with the voice; squinting up and away thinking, with the dots
// rising; the mouth opening and closing with the answer; and smiling with closed eyes (^ ^) after.

// animeReach is how far the anime face reaches above and below the middle of its band, in shares of
// the band's side, its glow included: the crown of the hair at the top, the ends of the strands at the
// foot.
const (
	animeUp   = 0.56
	animeDown = 0.58
)

// animeColors are the face's: the lines and their glow (the phase's, as the Face style's are), the
// hair's, the iris's top and bottom, the pupil, the lips and the blush.
type animeColors struct {
	ink, glow, hair, hairGlow, irisTop, irisFoot, pupil, lips, blush color.RGBA
}

func animeColorsFor(phase string, night bool) animeColors {
	if night {
		red := color.RGBA{255, 96, 70, 255}
		dim := color.RGBA{170, 24, 12, 255}
		return animeColors{red, dim, red, dim, red, dim, color.RGBA{60, 8, 4, 255}, red, dim}
	}
	c := animeColors{
		hair:     color.RGBA{255, 196, 236, 255},
		hairGlow: color.RGBA{255, 90, 200, 255},
		irisTop:  color.RGBA{120, 70, 230, 255},
		irisFoot: color.RGBA{120, 220, 255, 255},
		pupil:    color.RGBA{30, 14, 60, 255},
		lips:     color.RGBA{255, 112, 160, 255},
		blush:    color.RGBA{255, 70, 130, 255},
	}
	switch phase {
	case "listening":
		c.ink, c.glow = color.RGBA{255, 244, 252, 255}, color.RGBA{120, 170, 255, 255}
	case "thinking":
		c.ink, c.glow = color.RGBA{248, 240, 255, 255}, color.RGBA{170, 110, 255, 255}
	default:
		c.ink, c.glow = color.RGBA{255, 246, 242, 255}, color.RGBA{255, 140, 170, 255}
	}
	return c
}

// drawAnimeFace draws the anime face in the middle of band, shown alpha of the way, for the turn in v
// at now.
func drawAnimeFace(dst *image.RGBA, band image.Rectangle, v *eqView, now time.Time, alpha float64) {
	t := float64(now.UnixMilli()%(1<<40)) / 1000
	f := faceNow(faceFor(v.phase, t), now)
	e := turnEnergy(v)
	col := animeColorsFor(v.phase, v.night)

	u := float64(min(band.Dx(), band.Dy()))
	cx, cy := float64(band.Min.X+band.Max.X)/2, float64(band.Min.Y+band.Max.Y)/2
	sin, cos := math.Sincos(f.tilt * 0.6) // her head tilts a little less than the little face's
	toFace := func(x, y float64) (float64, float64) {
		dx, dy := (x-cx)/u, (y-cy)/u
		return dx*cos + dy*sin, -dx*sin + dy*cos
	}
	box := func(x0, y0, x1, y1 float64) image.Rectangle {
		// The screen's pixels round the face's rectangle x0..x1, y0..y1, turned with the head.
		mx, my := (x0+x1)/2, (y0+y1)/2
		rx, ry := (x1-x0)/2, (y1-y0)/2
		sx, sy := cx+(mx*cos-my*sin)*u, cy+(mx*sin+my*cos)*u
		w := int((rx*math.Abs(cos)+ry*math.Abs(sin))*u) + 2
		h := int((rx*math.Abs(sin)+ry*math.Abs(cos))*u) + 2
		return image.Rect(int(sx)-w, int(sy)-h, int(sx)+w, int(sy)+h).Intersect(dst.Rect)
	}
	px := 1 / u
	// paint lays a shape over the pixels of b: dist is how far a point in face coordinates is from its
	// edge, negative inside; ink is its color at a point, and glow (none if glowR is 0) its glow, which
	// falls away to nothing glowReach times glowR out. Worked out a 2 by 2 block at a time, pixel by
	// pixel only where the edge runs through, as the Face style's is.
	paint := func(b image.Rectangle, strength float64, glowC color.RGBA, glowR float64,
		dist func(x, y float64) float64, ink func(x, y float64) color.RGBA) {
		strength *= alpha
		if strength <= 0.01 {
			return
		}
		put := func(x, y int, fx, fy, d float64) {
			if q := d * px / glowR; glowR > 0 && d > -0.5 && q < glowReach {
				fall := 1 - q/glowReach
				if a := strength * 0.42 * fall * fall / (1 + q*q*3); a > 0.5/255 {
					turnPut(dst, x, y, glowC, a)
				}
			}
			if d < 0.5 {
				turnPut(dst, x, y, ink(fx, fy), strength*clamp01(0.5-d))
			}
		}
		for y := b.Min.Y; y < b.Max.Y; y += 2 {
			for x := b.Min.X; x < b.Max.X; x += 2 {
				fx, fy := toFace(float64(x)+1, float64(y)+1)
				d := dist(fx, fy) / px
				if math.Abs(d) < 2.5 {
					for k := range 4 {
						xx, yy := x+k%2, y+k/2
						gx, gy := toFace(float64(xx)+0.5, float64(yy)+0.5)
						put(xx, yy, gx, gy, dist(gx, gy)/px)
					}
					continue
				}
				for k := range 4 {
					put(x+k%2, y+k/2, fx, fy, d)
				}
			}
		}
	}
	solid := func(c color.RGBA) func(x, y float64) color.RGBA {
		return func(float64, float64) color.RGBA { return c }
	}
	glowR := f.glow
	if v.night {
		glowR *= 0.6
	}
	g := glowR * glowReach
	stroke := f.stroke * 0.8

	// polyDist is how far x, y is from a line through pts.
	polyDist := func(x, y float64, pts [][2]float64) float64 {
		d := math.Inf(1)
		for i := 1; i < len(pts); i++ {
			d = math.Min(d, segDist(x, y, pts[i-1][0], pts[i-1][1], pts[i][0], pts[i][1]))
		}
		return d
	}
	// curve is a quadratic curve from a through the pull of c to b, as a line of n pieces.
	curve := func(a, c, b [2]float64, n int) [][2]float64 {
		out := make([][2]float64, n+1)
		for i := range out {
			k := float64(i) / float64(n)
			out[i] = [2]float64{
				(1-k)*(1-k)*a[0] + 2*(1-k)*k*c[0] + k*k*b[0],
				(1-k)*(1-k)*a[1] + 2*(1-k)*k*c[1] + k*k*b[1],
			}
		}
		return out
	}

	// The hair: the crown, an arch over the head, and long strands falling from it down each side,
	// flaring out a little at their ends past the chin.
	const crownR, crownY, strandEnd = 0.37, -0.02, 0.38
	var hairPts [][][2]float64
	for _, side := range []float64{-1, 1} {
		hairPts = append(hairPts, curve([2]float64{side * crownR, crownY}, [2]float64{side * (crownR + 0.01), 0.22},
			[2]float64{side * (crownR + 0.07), strandEnd}, 10))
	}
	hairLine := func(x, y float64) float64 {
		d := math.Inf(1)
		if y < crownY {
			d = math.Abs(math.Hypot(x, y-crownY) - crownR)
		}
		for _, p := range hairPts {
			d = math.Min(d, polyDist(x, y, p))
		}
		return d - stroke*0.55
	}
	paint(box(-crownR-0.08-g, crownY-crownR-g, crownR+0.08+g, strandEnd+g), 0.95, col.hairGlow, glowR*1.2,
		hairLine, solid(col.hair))
	// The fringe: locks swept to one side, coming to points over the brow, the longest at the side
	// they are swept to.
	var fringePts [][][2]float64
	for _, l := range [][4]float64{ // from the crown at x, y to a point at tx, ty
		{-0.05, -0.39, -0.3, -0.06},
		{0.02, -0.39, -0.13, -0.12},
		{0.1, -0.37, 0.04, -0.13},
		{0.2, -0.33, 0.2, -0.1},
		{0.3, -0.24, 0.33, -0.04},
	} {
		a, b := [2]float64{l[0], l[1]}, [2]float64{l[2], l[3]}
		c := [2]float64{(a[0]+b[0])/2 + 0.05, (a[1]+b[1])/2 - 0.01}
		fringePts = append(fringePts, curve(a, c, b, 8))
	}
	// And the lock's other edges: from each point back up to the next lock, as a fringe is cut.
	for i := 0; i+1 < 5; i++ {
		p := fringePts[i][len(fringePts[i])-1]
		q := fringePts[i+1][len(fringePts[i+1])/2]
		fringePts = append(fringePts, curve(p, [2]float64{(p[0]+q[0])/2 + 0.01, (p[1]+q[1])/2 + 0.03}, q, 6))
	}
	paint(box(-0.4, -0.42, 0.4, -0.02), 0.9, col.hairGlow, glowR, func(x, y float64) float64 {
		d := math.Inf(1)
		for _, p := range fringePts {
			d = math.Min(d, polyDist(x, y, p))
		}
		return d - stroke*0.42
	}, solid(col.hair))
	// The line of her cheeks and chin, faint, inside the hair.
	jaw := curve([2]float64{-0.29, 0.06}, [2]float64{-0.2, 0.36}, [2]float64{0, 0.37}, 10)
	jaw = append(jaw, curve([2]float64{0, 0.37}, [2]float64{0.2, 0.36}, [2]float64{0.29, 0.06}, 10)...)
	paint(box(-0.32, 0.02, 0.32, 0.4), 0.45, col.glow, glowR*0.5, func(x, y float64) float64 {
		return polyDist(x, y, jaw) - stroke*0.3
	}, solid(col.ink))

	// The eyes: big, set low and wide, the iris colored from violet at its top to blue at its foot, a
	// dark pupil, two catchlights, and a thick upper lid that flicks out into lashes at the outer
	// corner, hugging the iris. A blink brings the lid down over it; a smile turns the eye into an arch.
	swell := 1 + f.listenDepth*e*0.7
	open := blinkAt(t, f.blinkEvery)
	shut := clamp01(1 - 2*f.happy)
	arcs := clamp01(2*f.happy - 1)
	open *= shut
	ew := 0.13 * swell
	eh := 0.17 * swell * (f.eyeH / faceRest.eyeH)
	ey := 0.05 + f.lookY*0.5
	for _, side := range []float64{-1, 1} {
		ex := side * 0.15
		// The lid's middle line at x, and its ends, the outer one a little higher (lidAt).
		lidTop := ey - eh/2 + eh*(1-open)*0.95
		arch := 0.03 * (0.3 + 0.7*open)
		half := ew * 0.72
		lid := func(x float64) float64 {
			k := clamp01(math.Abs(x-ex) / half)
			lift := 0.012 * math.Max(0, (x-ex)*side/half) // the outer end swept up
			closed := lidTop + arch*k*k - arch - lift
			if arcs > 0 {
				up := ey - 0.035 + 0.05*k*k
				closed += (up - closed) * arcs
			}
			return closed
		}
		if open > 0.05 && arcs < 0.5 {
			ix, iy := ex+f.lookX*0.45, ey+eh*0.04
			irisRX, irisRY := ew*0.5, eh*0.52
			under := func(y, x float64) float64 { return lid(x) + stroke*0.3 - y } // above the lid: outside
			iris := func(x, y float64) float64 {
				return math.Max(math.Hypot((x-ix)/irisRX, (y-iy)/irisRY)-1, under(y, x)/irisRX) * irisRX
			}
			b := box(ex-half, ey-eh*0.7, ex+half, ey+eh*0.7)
			paint(b, 1, col.glow, 0, iris, func(x, y float64) color.RGBA {
				return mix(col.irisTop, col.irisFoot, clamp01((y-(iy-irisRY))/(2*irisRY)))
			})
			paint(b, 1, col.glow, 0, func(x, y float64) float64 {
				return math.Max(math.Hypot((x-ix)/(irisRX*0.52), (y-iy-irisRY*0.08)/(irisRY*0.6))-1, under(y, x)/(irisRX*0.52)) * irisRX * 0.52
			}, solid(col.pupil))
			// Catchlights: a big one up and to the side, a small one below.
			for _, c := range [][3]float64{{-0.36, -0.36, 0.3}, {0.34, 0.4, 0.14}} {
				gx, gy, r := ix+c[0]*irisRX, iy+c[1]*irisRY, c[2]*irisRX
				paint(box(gx-r, gy-r, gx+r, gy+r), clamp01((open-0.3)/0.4), col.glow, 0, func(x, y float64) float64 {
					return math.Max(math.Hypot(x-gx, y-gy)-r, under(y, x))
				}, solid(color.RGBA{255, 255, 255, 255}))
			}
			// The eye's lower edge, a short faint line under the iris.
			paint(box(ex-half, iy+irisRY-0.02, ex+half, iy+irisRY+0.03), 0.6*clamp01(open*2), col.glow, 0, func(x, y float64) float64 {
				k := (x - ex) / (ew * 0.42)
				if math.Abs(k) > 1 {
					return 1
				}
				return math.Abs(y-(iy+irisRY+0.008+0.004*k*k)) - stroke*0.2
			}, solid(col.ink))
		}
		// The upper lid, thick, thinner toward the inner corner, and the lashes off its outer end.
		thick := stroke * (0.85 + 0.35*open)
		paint(box(ex-half-g, ey-eh-0.06-g, ex+half+g, ey+eh*0.6+g), 1, col.glow, glowR, func(x, y float64) float64 {
			lx := math.Max(ex-half, math.Min(ex+half, x))
			if lx != x {
				return math.Hypot(x-lx, y-lid(lx)) - thick/2*0.6
			}
			taper := 1 - 0.45*math.Max(0, (ex-x)*side/half)
			return math.Abs(y-lid(x)) - thick/2*taper
		}, solid(col.ink))
		ox := ex + side*half
		oy := lid(ox)
		for i, a := range []float64{0.35, 0.8} {
			l := 0.05 - 0.012*float64(i)
			dx, dy := side*math.Cos(a), -math.Sin(a)
			bx, by := ox-side*0.02*float64(i), lid(ox-side*0.02*float64(i))
			if i == 0 {
				bx, by = ox, oy
			}
			x1, y1 := bx+dx*l, by+dy*l
			w := stroke * 0.32
			paint(box(math.Min(bx, x1)-w-g, math.Min(by, y1)-w-g, math.Max(bx, x1)+w+g, math.Max(by, y1)+w+g), 1, col.glow, glowR*0.6,
				func(x, y float64) float64 { return segDist(x, y, bx, by, x1, y1) - w }, solid(col.ink))
		}
	}

	// The blush: a soft rose under each eye, warmer once she smiles.
	for _, side := range []float64{-1, 1} {
		bx, by, rx, ry := side*0.19, ey+0.13, 0.06, 0.03
		b := box(bx-rx, by-ry, bx+rx, by+ry)
		strength := alpha * (0.32 + 0.2*f.happy)
		if v.night {
			strength *= 0.5
		}
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				fx, fy := toFace(float64(x)+0.5, float64(y)+0.5)
				if d := math.Hypot((fx-bx)/rx, (fy-by)/ry); d < 1 {
					k := 1 - d
					turnPut(dst, x, y, col.blush, strength*k*k*(3-2*k))
				}
			}
		}
	}

	// The mouth: small, in rose: a little curve that smiles, opening into a rounded shape with the
	// answer, darker inside.
	talk := f.speechDepth * e
	if talk > 0 {
		talk *= 0.7 + 0.3*math.Abs(math.Sin(t*11))
	}
	mo := (f.mouthOpen + talk) * 0.6
	mx, my := f.mouthX*0.5+f.lookX*0.3, 0.26+f.lookY*0.3
	hw := 0.04 + 0.03*clamp01(f.mouthW/faceRest.mouthW-0.5) - 0.012*clamp01(mo/0.05)
	smile := f.mouthSmile * 0.8
	mouth := func(x, y float64) float64 {
		dx := x - mx
		k := clamp01(math.Abs(dx) / hw)
		y0 := my + smile*(1-k*k) - mo*0.15
		if mo > 0.003 {
			// Open: a rounded shape, flat on top and round below.
			return rrDist(dx, y-y0-mo/2, -hw, -mo/2-stroke*0.3, hw, mo/2+stroke*0.3, math.Min(hw, mo/2+stroke*0.3))
		}
		return math.Hypot(math.Max(math.Abs(dx)-hw, 0), y-y0) - stroke*0.32
	}
	paint(box(mx-hw-g, my-0.06-g, mx+hw+g, my+0.08+g), 1, col.lips, glowR*0.6, mouth, func(x, y float64) color.RGBA {
		if mo > 0.01 && mouth(x, y) < -stroke*0.5 {
			return mix(col.lips, col.pupil, 0.55) // inside the open mouth
		}
		return col.lips
	})

	// The thinking dots, as the Face style's: rising beside her head, lighting one after another.
	for i := range 3 {
		fi := float64(i)
		r := 0.016 + 0.007*fi
		dx, dy := 0.43+0.06*fi, -0.24-0.07*fi
		pulse := 0.35 + 0.65*math.Pow(0.5+0.5*math.Sin(t*4-fi*1.1), 2)
		paint(box(dx-r-g, dy-r-g, dx+r+g, dy+r+g), f.dots*pulse, col.glow, glowR, func(x, y float64) float64 {
			return math.Hypot(x-dx, y-dy) - r
		}, solid(col.ink))
	}
}

// segDist is how far x, y is from the segment from x0, y0 to x1, y1.
func segDist(x, y, x0, y0, x1, y1 float64) float64 {
	dx, dy := x1-x0, y1-y0
	k := clamp01(((x-x0)*dx + (y-y0)*dy) / (dx*dx + dy*dy + 1e-12))
	return math.Hypot(x-x0-k*dx, y-y0-k*dy)
}
