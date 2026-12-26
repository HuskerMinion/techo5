package led

import (
	"context"
	"math"
	"strings"
	"sync/atomic"
	"time"
)

// Reactor plays a whole voice turn as one source of light that wakes, moves and settles, and never
// blinks: a spark runs from the front up both sides and closes at the back, the ring breathes while it
// listens and brightens with whoever is talking, two arcs turn against each other while it thinks, the
// reply's words start at the front and roll round both sides as waves, and at the end the ring goes out
// one light after another, once round.
//
// Which part it plays comes with its name, as for an add-on's look (LookFor). Each part starts from the
// frame the one before left, so a change of phase is a glide.

// spoken is how loud the reply being heard is, 0 to 1. The speaker's owner hands it over (SetSpoken),
// because like "Toward Talker" this effect is played from a plain name, with no room to read.
var spoken atomic.Pointer[func() float64]

// SetSpoken gives Reactor the voice to follow. Nil, or never set, leaves the ring humming.
func SetSpoken(f func() float64) {
	if f == nil {
		spoken.Store(nil)
		return
	}
	spoken.Store(&f)
}

// heard is how loud the room is while it listens, 0 to 1, handed over as spoken is (SetHeard).
var heard atomic.Pointer[func() float64]

// SetHeard gives Reactor whoever is talking to it to brighten with. Nil, or never set, leaves it breathing.
func SetHeard(f func() float64) {
	if f == nil {
		heard.Store(nil)
		return
	}
	heard.Store(&f)
}

// reactorFrame is what Reactor last put on the ring, and when: where the next phase, or the end, starts.
type reactorFrame struct {
	colors []Color
	at     time.Time
}

var reactorLast atomic.Pointer[reactorFrame]

const (
	// reactorFresh is how old that frame may be and still be on the ring.
	reactorFresh = 400 * time.Millisecond

	reactorGlide = 200 * time.Millisecond // from one phase into the next

	reactorSweep = 60 * time.Millisecond  // the end: from one light going out to the next
	reactorOut   = 130 * time.Millisecond // and how long each takes
	reactorHold  = 80 * time.Millisecond  // before it sets off, so a follow-up that opens at once never shows it
	reactorDown  = reactorHold + Segments*reactorSweep + reactorOut
)

// IsReactor is whether an effect name, with or without a phase, is Reactor.
func IsReactor(name string) bool {
	return name == EffectReactor || strings.HasPrefix(name, EffectReactor+lookPhaseSep)
}

// reactor is the part of Reactor for a phase of a turn. With no phase (the light's own list) it wakes and
// hums, and neither starts from what a turn left nor leaves anything for one.
func reactor(p Palette, phase string) Frame {
	part := reactorListens(p)
	switch phase {
	case "thinking":
		part = reactorThinks(p)
	case "replying":
		part = reactorSpeaks(p)
	case "":
		return reactorWakes(p)
	}

	var from []Color
	if last := reactorLast.Load(); last != nil && time.Since(last.at) < reactorFresh {
		from = last.colors
	} else if phase == "listening" {
		wakes, listens := reactorWakes(p), part
		part = func(elapsed time.Duration) []Color {
			out, then := wakes(elapsed), listens(elapsed)
			for i := range out {
				out[i] = blend(out[i], then[i], smooth((elapsed.Seconds()-0.5)/0.4))
			}
			return out
		}
	}
	return func(elapsed time.Duration) []Color {
		out := part(elapsed)
		if x := smooth(elapsed.Seconds() / reactorGlide.Seconds()); from != nil && x < 1 {
			for i := range out {
				out[i] = blend(from[i], out[i], x)
			}
		}
		reactorLast.Store(&reactorFrame{colors: out, at: time.Now()})
		return out
	}
}

// fromFront is how many segments i is from the front of the ring.
func fromFront(i int) float64 { return ringDist(i, Segments/2) }

// smooth eases 0 to 1, slow to set off and slow to land, and holds outside it.
func smooth(x float64) float64 {
	x = math.Max(0, math.Min(1, x))
	return x * x * (3 - 2*x)
}

// hum is the light at rest on segment i, t seconds in: dim, with a slow swell drifting round.
func hum(i int, t float64) float64 {
	return 0.075 + 0.03*math.Cos(2*math.Pi*(float64(i)/Segments-t/5))
}

// glow is the ring's color at a brightness, going to white near the top.
func glow(p Palette, v float64) Color {
	v = math.Max(0, math.Min(1, v))
	hot := 0.75 * math.Pow(math.Max(0, (v-0.55)/0.45), 1.4)
	return scale(blend(p.At(0), Color{R: 255, G: 255, B: 255}, hot), v)
}

func ringOf(p Palette, v func(i int) float64) []Color {
	out := make([]Color, Segments)
	for i := range out {
		out[i] = glow(p, v(i))
	}
	return out
}

// reactorListens breathes, bright enough across a room to say the microphone is open, and swells from the
// front with whoever is talking.
func reactorListens(p Palette) Frame {
	var shown float64
	return func(elapsed time.Duration) []Color {
		x := 0.0
		if f := heard.Load(); f != nil {
			x = math.Max(0, math.Min(1, (*f)()))
		}
		shown += (x - shown) * 0.35
		t := elapsed.Seconds()
		breath := 0.20 - 0.07*math.Cos(2*math.Pi*t/2.6)
		return ringOf(p, func(i int) float64 {
			return breath + 0.35*shown*(1-0.6*fromFront(i)/(Segments/2))
		})
	}
}

// reactorWakes runs a spark from the front up both sides, lighting the ring behind it, with a flash
// where the two meet at the back, and then hums.
func reactorWakes(p Palette) Frame {
	return func(elapsed time.Duration) []Color {
		t := elapsed.Seconds()
		head := 7.5 * smooth(t/0.38)
		flash := 0.55 * math.Exp(-math.Pow((t-0.42)/0.07, 2))
		if t > 0.42 {
			flash = 0.55 * math.Exp(-(t-0.42)/0.2)
		}
		return ringOf(p, func(i int) float64 {
			d := fromFront(i)
			v := math.Max(0, math.Min(1, head-d))*(0.05+hum(i, t)) + flash
			if t < 0.42 {
				v += 0.95 * math.Exp(-math.Pow((d-head+1)/0.9, 2))
			}
			return v
		})
	}
}

// reactorThinks turns a bright arc one way and a fainter one the other, over the hum.
func reactorThinks(p Palette) Frame {
	arc := func(i int, at, width float64) float64 {
		return math.Pow(math.Max(0, 1-ringDist(i, at)/width), 1.5)
	}
	return func(elapsed time.Duration) []Color {
		t := elapsed.Seconds()
		return ringOf(p, func(i int) float64 {
			return hum(i, t) + 0.60*arc(i, Segments/2+9.5*t, 2.4) + 0.38*arc(i, -6.2*t, 2)
		})
	}
}

// reactorSpeaks puts the voice on the front of the ring and lets it roll round both sides, so the ring
// shows the last few tenths of a second of it as a wave, over the hum.
//
// The voice is weighed against its own recent loudest, so a soft voice still makes waves, and eased
// twice, so nothing snaps. SaidLevel hands it over a little early to make up for that.
func reactorSpeaks(p Palette) Frame {
	const (
		travel = 1.7 // frames a wave takes from one segment to the next
		fades  = 0.9 // what is left of it there
	)
	var (
		past         [16]float64 // the voice as shown at the front, newest first
		loudest      = 0.5
		eased, shown float64
	)
	return func(elapsed time.Duration) []Color {
		x := 0.0
		if f := spoken.Load(); f != nil {
			x = math.Max(0, math.Min(1, (*f)()))
		}
		loudest = math.Max(math.Max(x, loudest*0.985), 0.5)
		x = math.Pow(math.Max(0, (x/loudest-0.45)/0.55), 1.4) * math.Min(1, x/0.6)

		if x > eased {
			eased += (x - eased) * 0.70
		} else {
			eased += (x - eased) * 0.42
		}
		shown += (eased - shown) * 0.70
		copy(past[1:], past[:len(past)-1])
		past[0] = shown

		return ringOf(p, func(i int) float64 {
			d := fromFront(i)
			at := d * travel
			n := int(at)
			v := past[n] + (past[n+1]-past[n])*(at-float64(n))
			return math.Max(hum(i, elapsed.Seconds()), 0.92*v*math.Pow(fades, d))
		})
	}
}

// ReactorDown ends a turn Reactor played: what it left on the ring goes out one light after another, once
// round from the front, instead of being cut off. It sits under a conversation, so a new turn takes the
// ring at once, and a follow-up's glides from the frame the reply left.
func (d *Driver) ReactorDown(base Color) {
	last := reactorLast.Load()
	if last == nil || time.Since(last.at) >= reactorFresh {
		return
	}
	frame := quietFrame(reactorGoes(Palette{base}, last.colors), func() bool { return dimsInQuiet(PriorityTurn) && d.isQuiet() })
	d.Claim(PriorityBusy).ShowFor(Content{Animate: func(ctx context.Context, r *Ring) error {
		return play(ctx, r, reactorDown, frame)
	}}, reactorDown)
}

// reactorGoes takes from round clockwise from the front: each light glints as the sweep reaches it and
// drops off behind it, fastest first, so nothing trails. The last has no light after it to draw the eye
// on, so it goes without a glint and in half the time: the sweep arrives and the ring is out.
func reactorGoes(p Palette, from []Color) Frame {
	return func(elapsed time.Duration) []Color {
		out := make([]Color, Segments)
		for i := range out {
			n := (i - Segments/2 + Segments) % Segments
			since := (elapsed - reactorHold - time.Duration(n)*reactorSweep).Seconds()
			takes, flare := reactorOut.Seconds(), 0.45
			if n == Segments-1 {
				takes, flare = takes/2, 0
			}
			if since >= takes {
				continue
			}
			left := 1 - math.Max(0, since)/takes
			left *= left
			glint := flare * left * smooth(1+since/reactorSweep.Seconds())
			was, lit := scale(from[i], left), glow(p, glint)
			out[i] = Color{R: max(was.R, lit.R), G: max(was.G, lit.G), B: max(was.B, lit.B)}
		}
		return out
	}
}
