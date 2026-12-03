//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"math"
	"strings"
	"time"
)

// The big face, Rainbow and big face's (render_rainbow_face.go): the Face style's two glowing eyes and
// mouth, large at the right of the screen beside the card, with more feeling and livelier movement.
// Every part moves on a spring rather than easing, so a new expression overshoots a little and settles,
// as a cartoon's does, and the face keeps moving between expressions:
//
//   - woken, it starts: the eyes pop wide, the mouth an "o", the face hopping up a little;
//   - listening, it looks at you, its head on one side and then the other, the eyes swelling and the
//     head nodding with the voice it hears;
//   - thinking, its upper lids come half down, one more than the other, the eyes
//     roll slowly up and about, and the mouth is pulled to one side, wobbling;
//   - answering, its eyes squeeze a little on the louder words and the mouth speaks: open with the voice, round on the
//     low sounds, wide on the high ones, the face bobbing on the louder words;
//   - done, it beams, eyes closed into arcs over a grin, with a hop.
//
// A failed request, or an answer that is sorry, is said with a sad face: the eyes drooping at their
// outer corners and looking down, the mouth turned down; an answer with an exclamation mark with a
// bright one. It blinks, sometimes twice, and its look darts now and then.

// bigLook is one state of the face; sizes are shares of the face's band, from its middle.
type bigLook struct {
	eyeW, eyeH float64 // an eye's size
	gap        float64 // between the eyes' middles
	eyeY       float64 // the eyes' middle, above the face's
	lookX      float64 // where the eyes look, from straight ahead
	lookY      float64
	lidTop     float64 // the upper lids, as a share of the eye's height they cover
	lidSlant   float64 // the upper lids' slope: inner corners down (thought, resolve) or up (sorrow)
	squint     float64 // more of the upper lid over one eye than the other
	happy      float64 // 0 the open eyes, 1 the closed smiling arcs
	mouthW     float64
	mouthOpen  float64
	mouthSmile float64 // how far its middle sits below its corners: up for a smile, down for a frown
	mouthSkew  float64 // its right corner above its left, for a wry mouth
	mouthX     float64
	mouthY     float64
	tilt       float64 // the whole face's, radians
	bob        float64 // the whole face up (negative) or down
	scale      float64 // the whole face's size
}

// The face at rest; each phase starts from it.
var bigRest = bigLook{
	eyeW: 0.25, eyeH: 0.37, gap: 0.5, eyeY: -0.12, mouthW: 0.3, mouthY: 0.27, mouthSmile: 0.025, scale: 1,
}

// bigStroke is the width of the mouth's line and the smiling eyes' arcs, and bigGlow how far the glow
// reaches; bigWoken is how long the start on waking lasts, in seconds.
const (
	bigStroke = 0.04
	bigGlow   = 0.05
	bigWoken  = 0.8
)

// bigMood is how the answer is said: "sad" for a failed request or one the answer is sorry for,
// "bright" for one with an exclamation mark, or "" for the plain friendly face.
func bigMood(reply, failed string) string {
	if failed != "" {
		return "sad"
	}
	r := strings.ToLower(reply)
	for _, w := range bigSorry {
		if strings.Contains(r, w) {
			return "sad"
		}
	}
	if strings.Contains(r, "!") {
		return "bright"
	}
	return ""
}

// bigSorry are the words an answer that cannot help usually has, in the languages the assistant speaks
// most here.
var bigSorry = []string{
	"sorry", "i can't", "i cannot", "i couldn't", "unable to", "i don't know", "didn't understand",
	"didn't catch", "leider", "entschuldig", "tut mir leid", "kann ich nicht", "konnte ich nicht",
	"nicht verstanden", "weiß ich nicht", "извини", "извините", "к сожалению", "не могу", "не понял",
	"не поняла", "не знаю", "не удалось",
}

// bigFor is the face the big face moves toward in phase, in its mood, at t seconds, since seconds into
// the phase, with e the voice's level (heard while listening, spoken while answering) and low and high
// its low and high halves.
func bigFor(phase, mood string, t, since, e, low, high float64) bigLook {
	f := bigRest
	switch phase {
	case "listening":
		if since < bigWoken {
			// Woken: a start, wide eyes and an "o", hopping up.
			f.scale, f.eyeW, f.eyeH = 1.1, 0.26, 0.44
			f.mouthW, f.mouthOpen, f.mouthSmile = 0.11, 0.1, 0
			f.bob = -0.05
			break
		}
		// Turned to you, the head on one side and then the other, the eyes swelling with the voice and
		// the head nodding with it.
		side := 1.0
		if math.Mod(math.Floor(t/3.4), 2) == 1 {
			side = -1
		}
		f.tilt = 0.08 * side
		f.eyeH = 0.39 + 0.06*e
		f.eyeW = 0.25 + 0.025*e
		f.lookX, f.lookY = glance(t, 1.6, 0.03), -0.012+glance(t+40, 2.2, 0.012)
		f.mouthW, f.mouthSmile = 0.2, 0.035
		f.bob = 0.03 * e
	case "thinking":
		// The upper lids down in thought, one more than the other, the eyes rolling slowly up and about,
		// the mouth pulled aside and wobbling.
		f.lidTop, f.squint = 0.3, 0.16
		f.lookX = 0.075 * math.Cos(t*1.4)
		f.lookY = -0.065 + 0.025*math.Sin(t*1.4)
		f.tilt = -0.06
		f.mouthW, f.mouthX, f.mouthSmile = 0.15, 0.08, -0.004
		f.mouthSkew = -0.03 + 0.012*math.Sin(t*5.3)
	case "replying":
		f.lookX, f.lookY = glance(t, 2.4, 0.025), glance(t+17, 3.1, 0.012)
		// The mouth speaking: open with the voice, round on the low sounds and wide on the high ones, a
		// syllable's beat on it so a steady voice still moves it.
		syl := 0.65 + 0.35*math.Abs(math.Sin(t*10.5))
		round := clamp01(low - high + 0.3)
		f.mouthOpen = 0.2 * e * syl
		f.mouthW = 0.3 - 0.12*round*e + 0.05*high
		f.bob = -0.025 * e * e
		switch mood {
		case "sad":
			f.lidTop, f.lidSlant = 0.2, -0.3
			f.lookY = 0.04 + f.lookY/2
			f.mouthSmile = -0.04
			f.tilt = 0.06
		case "bright":
			f.eyeH = 0.41
			f.mouthSmile = 0.07
			f.scale = 1 + 0.05*e
		default:
			// The eyes squeeze a little on the louder words, a smile in them.
			f.eyeH, f.eyeW = 0.37-0.05*e, 0.25+0.02*e
			f.mouthSmile = 0.045
		}
	case "lingering":
		if mood == "sad" {
			f.lidTop, f.lidSlant = 0.24, -0.32
			f.lookY, f.tilt = 0.05, 0.07
			f.mouthW, f.mouthSmile = 0.2, -0.05
			break
		}
		// Said its piece: beaming, with a hop.
		f.happy = 1
		f.mouthW, f.mouthSmile, f.mouthOpen = 0.32, 0.08, 0.06
		f.tilt = 0.05
		if since < 0.2 {
			f.bob = -0.06
		}
	}
	return f
}

// bigSpring is the face as last drawn, each part moving on a spring toward where the expression puts
// it, and when the phase began.
var bigSpring struct {
	look, vel bigLook
	at        time.Time
	set       bool
	phase     string
	phaseAt   time.Time
}

// bigFields are a look's parts, to move each the same way.
func bigFields(f *bigLook) []*float64 {
	return []*float64{
		&f.eyeW, &f.eyeH, &f.gap, &f.eyeY, &f.lookX, &f.lookY, &f.lidTop, &f.lidSlant, &f.squint,
		&f.happy, &f.mouthW, &f.mouthOpen, &f.mouthSmile, &f.mouthSkew, &f.mouthX, &f.mouthY,
		&f.tilt, &f.bob, &f.scale,
	}
}

// The springs: how fast they swing (per second, as an angle) and how much they are held back (1 for
// none past the mark): a little bounce, settling in about half a second.
const (
	bigOmega = 2 * math.Pi * 3.2
	bigDamp  = 0.55
)

// bigNow moves the kept face toward target by the time since the last frame, in small steps so a
// slow frame moves it as far as quick ones would. A first frame, a clock going back or a long pause
// starts it at the target.
func bigNow(target bigLook, now time.Time) bigLook {
	s := &bigSpring
	dt := now.Sub(s.at).Seconds()
	if !s.set || dt < 0 || dt > 1.5 {
		s.look, s.vel, s.at, s.set = target, bigLook{}, now, true
		return target
	}
	s.at = now
	cur, vel, want := bigFields(&s.look), bigFields(&s.vel), bigFields(&target)
	for dt > 0 {
		h := min(dt, 1.0/120)
		dt -= h
		for i := range cur {
			a := bigOmega*bigOmega*(*want[i]-*cur[i]) - 2*bigDamp*bigOmega**vel[i]
			*vel[i] += a * h
			*cur[i] += *vel[i] * h
		}
	}
	return s.look
}

// bigPhaseSince is how long the turn has been in phase at now, kept from frame to frame, counted from
// when the face is seen (alpha, as the light comes up), so it starts on waking where it can be seen.
func bigPhaseSince(phase string, now time.Time, alpha float64) float64 {
	s := &bigSpring
	if phase != s.phase || now.Before(s.phaseAt) || alpha < 0.5 {
		s.phase, s.phaseAt = phase, now
	}
	return now.Sub(s.phaseAt).Seconds()
}

// drawBigFace draws the big face in the middle of band, at alpha of its strength, for the turn in v at
// now, in mood (bigMood).
func drawBigFace(dst *image.RGBA, band image.Rectangle, v *eqView, now time.Time, mood string, alpha float64) {
	t := float64(now.UnixMilli()%(1<<40)) / 1000
	since := bigPhaseSince(v.phase, now, alpha)
	var e, low, high float64
	if len(v.level) > 0 {
		e, low, high = turnEnergy(v), halfEnergy(v, false), halfEnergy(v, true)
	}
	f := bigNow(bigFor(v.phase, mood, t, since, e, low, high), now)

	ink, glowC, _ := faceColors(v.phase, false, color.RGBA{0, 0, 0, 255})
	if mood == "sad" && (v.phase == "replying" || v.phase == "lingering") {
		glowC = color.RGBA{90, 120, 255, 255}
	}
	fp := newFacePaint(dst, band, f.tilt, bigGlow*f.scale, ink, glowC, true, alpha)
	g := fp.glowR * glowReach
	sc := f.scale
	stroke := bigStroke * sc

	// The eyes: rounded, with the lids over them, closing for a blink; into a smile they close first
	// and the arcs come up over the second half of the way, as the Face style's do.
	open := blinkAt(t, 3.8)
	if f.happy > 0.5 || v.phase == "thinking" && since < 0.3 {
		open = 1
	}
	shut := clamp01(1 - 2*f.happy)
	arcs := clamp01(2*f.happy - 1)
	ew := f.eyeW * sc
	fullH := f.eyeH * sc
	eh := max(fullH*open*shut, stroke)
	ey := (f.eyeY+f.lookY)*sc + f.bob
	for _, side := range []float64{-1, 1} {
		ex := (side*f.gap/2 + f.lookX) * sc
		top := clamp01(f.lidTop + f.squint*bool01(side > 0))
		ar, ay := ew*0.55, ey+fullH*0.16
		b := fp.box(ex, ey, ew/2+g+stroke, max(eh/2, fullH*0.16+ar+stroke)+g)
		rad := min(ew, eh) * 0.45
		fp.paint(b, clamp01(shut*2), func(x, y float64) float64 {
			d := rrDist(x, y, ex-ew/2, ey-eh/2, ex+ew/2, ey+eh/2, rad)
			q := clamp(-side*(x-ex)/(ew/2), -1, 1) // 1 at the inner corner, -1 at the outer
			if top > 0 || f.lidSlant != 0 {
				lid := ey - eh/2 + eh*(top+0.5*f.lidSlant*q)
				slope := 0.5 * f.lidSlant * eh / (ew / 2)
				d = max(d, (lid-y)/math.Sqrt(1+slope*slope))
			}
			return d
		})
		fp.paint(b, arcs, func(x, y float64) float64 {
			dx, dy := x-ex, y-ay
			if dy > 0 {
				return math.Hypot(math.Abs(dx)-ar, dy) - stroke/2
			}
			return math.Abs(math.Hypot(dx, dy)-ar) - stroke/2
		})
	}

	// The mouth: a line curved by the smile and skew, opening into a shape that is flat on top and
	// deep below for a grin, round for an "o"; its inside glows softer than its edge.
	hw := f.mouthW / 2 * sc
	if hw <= 0 {
		return
	}
	mo := max(f.mouthOpen, 0) * sc
	ms := f.mouthSmile * sc
	mx, my := (f.mouthX+f.lookX*0.4)*sc, (f.mouthY+f.lookY*0.4)*sc+f.bob
	skew := f.mouthSkew * sc
	// round is how far the mouth is an "o", open about as far as it is wide: then it is drawn as an
	// ellipse, whose ends do not pinch.
	round := clamp01((mo/(2*hw) - 0.35) / 0.35)
	// shape is how far a point is from the mouth's open shape (no stroke), negative inside.
	shape := func(x, y float64) float64 {
		lx, ly := x-mx, y-my
		if round > 0 {
			ry := max(mo/2, 1e-4)
			oy := ly - (ms-skew*clamp(lx/hw, -1, 1))*0.5
			o := (math.Hypot(lx/hw, oy/ry) - 1) * min(hw, ry)
			if round >= 1 {
				return o
			}
			return o*round + bigLine(lx, ly, hw, mo, ms, skew)*(1-round)
		}
		return bigLine(lx, ly, hw, mo, ms, skew)
	}
	reach := mo + math.Abs(ms) + math.Abs(skew) + stroke + g
	b := fp.box(mx, my, hw+stroke+g, reach)
	if mo > 0.004 {
		fp.paint(b, 0.45, shape)
	}
	fp.paint(b, 1, func(x, y float64) float64 { return math.Abs(shape(x, y)) - stroke/2 })
}

// bigLine is how far lx, ly (from the mouth's middle) is from a mouth hw wide each side, open mo,
// its middle ms below its corners and its right corner skew above its left, negative inside.
func bigLine(lx, ly, hw, mo, ms, skew float64) float64 {
	k := clamp(lx/hw, -1, 1)
	mid := ms*(1-k*k) - skew*k
	s := math.Sqrt(max(1-k*k, 0))
	// A grin opens mostly downward, a plain mouth evenly.
	up := 0.5 - 0.2*clamp01(ms/0.06)
	upper := mid - mo*up*s
	lower := mid + mo*(1-up)*s
	slope := (-2*ms*k - skew) / hw
	dy := max(upper-ly, ly-lower) / math.Sqrt(1+slope*slope)
	dx := math.Abs(lx) - hw
	if dx > 0 && dy > 0 {
		return math.Hypot(dx, dy)
	}
	return max(dx, dy)
}

func clamp(v, lo, hi float64) float64 { return max(lo, min(hi, v)) }
