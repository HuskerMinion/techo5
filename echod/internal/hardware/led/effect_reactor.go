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

// reactorPhases are Reactor's parts of a turn, by the names LookFor plays them under. The plain name, from
// the light's own list, wakes and hums, and neither starts from what a turn left nor leaves anything for one.
var reactorPhases = []Effect{
	{Name: EffectReactor + lookPhaseSep + "listening", New: reactorOpens, Derives: true, Placed: true},
	{Name: EffectReactor + lookPhaseSep + "thinking", New: glides(reactorThinks), Derives: true, Placed: true},
	{Name: EffectReactor + lookPhaseSep + "replying", New: glides(reactorSpeaks), Derives: true, Placed: true},
}

// voices is how loud whoever is talking is, and the reply being heard, each 0 to 1. Their owners hand them
// over (SetVoices), because like "Toward Talker" this effect is played from a plain name, with no room to read.
var voices atomic.Pointer[struct{ heard, spoken Room }]

// SetVoices gives Reactor the voices to follow. Nil, or never set, leaves the ring breathing and humming.
func SetVoices(heard, spoken func() float64) {
	voices.Store(&struct{ heard, spoken Room }{Room{Level: heard}, Room{Level: spoken}})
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

// reactorOnRing is what Reactor left on the ring, or nil when something else has been there since.
func reactorOnRing() []Color {
	if last := reactorLast.Load(); last != nil && time.Since(last.at) < reactorFresh {
		return last.colors
	}
	return nil
}

// glides makes a motion a part of a turn: it starts from the frame the part before left, and leaves its own.
func glides(build func(Palette) Frame) func(Palette) Frame {
	return func(p Palette) Frame {
		part, from := build(p), reactorOnRing()
		return func(elapsed time.Duration) []Color {
			out := part(elapsed)
			if from != nil {
				out = crossed(from, out, elapsed.Seconds()/reactorGlide.Seconds())
			}
			reactorLast.Store(&reactorFrame{colors: out, at: time.Now()})
			return out
		}
	}
}

// crossed is from giving way to to, as x goes from 0 to 1.
func crossed(from, to []Color, x float64) []Color {
	out := make([]Color, len(to))
	for i := range out {
		out[i] = blend(from[i], to[i], smooth(x))
	}
	return out
}

// reactorOpens is the listening part: it wakes first, unless it opens on what is left of a turn.
func reactorOpens(p Palette) Frame {
	if reactorOnRing() != nil {
		return glides(reactorListens)(p)
	}
	wakes, listens := reactorWakes(p), reactorListens(p)
	return glides(func(Palette) Frame {
		return func(elapsed time.Duration) []Color {
			return crossed(wakes(elapsed), listens(elapsed), (elapsed.Seconds()-0.5)/0.4)
		}
	})(p)
}

// fromFront is how many segments i is from the front of the ring.
func fromFront(i int) float64 { return ringDist(i, Segments/2) }

// smooth eases 0 to 1, slow to set off and slow to land, and holds outside it.
func smooth(x float64) float64 {
	x = max(0, min(1, x))
	return x * x * (3 - 2*x)
}

// hum is the light at rest on segment i, t seconds in: dim, with a slow swell drifting round.
func hum(i int, t float64) float64 {
	return 0.075 + 0.03*math.Cos(2*math.Pi*(float64(i)/Segments-t/5))
}

// glow is the ring's color at a brightness, going to white near the top.
func glow(p Palette, v float64) Color {
	v = max(0, min(1, v))
	hot := 0.75 * math.Pow(max(0, (v-0.55)/0.45), 1.4)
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
		if v := voices.Load(); v != nil {
			shown += (level(v.heard) - shown) * 0.35
		}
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
			v := max(0, min(1, head-d))*(0.05+hum(i, t)) + flash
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
		return math.Pow(max(0, 1-ringDist(i, at)/width), 1.5)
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
		if v := voices.Load(); v != nil {
			x = level(v.spoken)
		}
		loudest = max(max(x, loudest*0.985), 0.5)
		x = math.Pow(max(0, (x/loudest-0.45)/0.55), 1.4) * min(1, x/0.6)

		follows := 0.42
		if x > eased {
			follows = 0.70
		}
		eased += (x - eased) * follows
		shown += (eased - shown) * 0.70
		copy(past[1:], past[:len(past)-1])
		past[0] = shown

		return ringOf(p, func(i int) float64 {
			d := fromFront(i)
			at := d * travel
			n := int(at)
			v := past[n] + (past[n+1]-past[n])*(at-float64(n))
			return max(hum(i, elapsed.Seconds()), 0.92*v*math.Pow(fades, d))
		})
	}
}

// ReactorDown ends a turn whose last effect was Reactor's: what it left on the ring goes out one light after
// another, once round from the front, instead of being cut off. It sits under a conversation, so a new turn
// takes the ring at once, and a follow-up's glides from the frame the reply left. An end that runs out
// while something else has the ring is never drawn.
func (d *Driver) ReactorDown(effect string, base Color) {
	from := reactorOnRing()
	if from == nil || !strings.HasPrefix(effect, EffectReactor) {
		return
	}
	frame := quietFrame(reactorGoes(Palette{base}, from), d.isQuiet)
	d.Claim(PriorityBusy).ShowFor(Content{Animate: func(ctx context.Context, r *Ring) error {
		if ctx.Err() != nil {
			return nil
		}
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
			left := 1 - max(0, since)/takes
			left *= left
			glint := flare * left * smooth(1+since/reactorSweep.Seconds())
			was, lit := scale(from[i], left), glow(p, glint)
			out[i] = Color{R: max(was.R, lit.R), G: max(was.G, lit.G), B: max(was.B, lit.B)}
		}
		return out
	}
}
