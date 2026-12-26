package led

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func ringLight(cs []Color) (sum int) {
	for _, c := range cs {
		sum += int(c.R) + int(c.G) + int(c.B)
	}
	return sum
}

func part(t *testing.T, phase string) Frame {
	t.Helper()
	f, err := effect(LookFor(EffectReactor, phase), HomeAssistant, Room{})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// Waking starts at the front and reaches the back, and what is left is a dim ring with no dark segment.
func TestReactorWakesFromTheFront(t *testing.T) {
	reactorLast.Store(nil)
	f := part(t, "listening")
	first := f(80 * time.Millisecond)
	if ringLight(first[Segments/2:Segments/2+1]) <= ringLight(first[:1]) {
		t.Errorf("it does not start at the front: %+v", first)
	}
	for i, c := range f(3 * time.Second) {
		if n := ringLight([]Color{c}); n == 0 || n > 260 {
			t.Errorf("segment %d rests at %+v", i, c)
		}
	}
}

// A word shows at the front first and at the back later, evenly up both sides.
func TestReactorRollsTheVoiceRound(t *testing.T) {
	var now float64
	SetSpoken(func() float64 { return now })
	defer SetSpoken(nil)
	reactorLast.Store(nil)
	f := part(t, "replying")
	peak := map[int]int{}
	best := make([]int, Segments)
	for n := range 40 {
		now = 0
		if n >= 5 && n < 9 {
			now = 0.9
		}
		out := f(time.Duration(n) * FrameInterval)
		for i, c := range out {
			if v := ringLight([]Color{c}); v > best[i] {
				best[i], peak[i] = v, n
			}
		}
	}
	front := Segments / 2
	if peak[front] > 11 {
		t.Errorf("the front peaks %d frames after the word began", peak[front]-5)
	}
	for d := 1; d < front; d++ {
		if peak[front+d] <= peak[front+d-1] {
			t.Errorf("segment %d from the front peaks at frame %d, the one before at %d", d, peak[front+d], peak[front+d-1])
		}
		if peak[front+d] != peak[front-d] {
			t.Errorf("the sides differ %d from the front", d)
		}
	}
}

// Going from one phase to the next is a glide: no frame is far from the last.
func TestReactorGlidesBetweenPhases(t *testing.T) {
	SetSpoken(func() float64 { return 0 })
	defer SetSpoken(nil)
	reactorLast.Store(nil)
	var was []Color
	for _, phase := range []string{"listening", "thinking", "replying", "listening"} {
		f := part(t, phase)
		for n := range 30 {
			out := f(time.Duration(n) * FrameInterval)
			if n == 0 && was != nil {
				for i := range out {
					if a, b := ringLight(out[i:i+1]), ringLight(was[i:i+1]); a-b > 90 || b-a > 90 {
						t.Errorf("into %s segment %d jumps from %+v to %+v", phase, i, was[i], out[i])
					}
				}
			}
			was = out
		}
	}
}

// The end goes once round from the front: the lights go out in order, the last with the one
// before it, and all are out when it is over.
func TestReactorGoesOutOnceRound(t *testing.T) {
	full := make([]Color, Segments)
	for i := range full {
		full[i] = Color{G: 90, B: 120}
	}
	f := reactorGoes(Palette{HomeAssistant}, full)
	out := make([]time.Duration, Segments)
	for at := time.Duration(0); at <= reactorDown; at += 10 * time.Millisecond {
		for i, c := range f(at) {
			if c != (Color{}) {
				out[i] = at
			}
		}
	}
	for n := 1; n < Segments; n++ {
		if a, b := out[(Segments/2+n-1)%Segments], out[(Segments/2+n)%Segments]; b < a || b == a && n < Segments-1 {
			t.Errorf("light %d of the round goes out at %v, the one before at %v", n, b, a)
		}
	}
	last := (Segments/2 + Segments - 1) % Segments
	if hangs := out[last] - reactorHold - (Segments-1)*reactorSweep; hangs > 80*time.Millisecond {
		t.Errorf("the last light hangs on for %v after the sweep reaches it", hangs)
	}
	if n := ringLight(f(reactorDown)); n != 0 {
		t.Errorf("still at %d when it is over", n)
	}
}

// Whoever is talking to it brightens the ring while it listens.
func TestReactorBrightensWithWhoeverTalks(t *testing.T) {
	var now float64
	SetHeard(func() float64 { return now })
	defer SetHeard(nil)
	at := func(v float64) int {
		now = v
		f := reactorListens(Palette{HomeAssistant})
		var out []Color
		for range 20 {
			out = f(time.Second)
		}
		return ringLight(out)
	}
	if quiet, loud := at(0), at(1); loud < quiet*3/2 {
		t.Errorf("quiet %d, somebody talking %d", quiet, loud)
	}
}

// The driver plays the end under a conversation, and not when Reactor was not what was showing.
func TestReactorDownGivesTheRingBack(t *testing.T) {
	reactorLast.Store(nil)
	d := NewDriver(&Ring{absent: true})
	d.ReactorDown(HomeAssistant)
	if n := len(d.stack()); n != 0 {
		t.Fatalf("%d claims with nothing to end", n)
	}
	part(t, "listening")(time.Second)
	d.ReactorDown(HomeAssistant)
	if n := len(d.stack()); n != 1 {
		t.Fatalf("%d endings for one turn", n)
	}
	// A follow-up opens at once, before a frame of the end is drawn: it glides, with no spark.
	for i, c := range part(t, "listening")(100 * time.Millisecond) {
		if n := ringLight([]Color{c}); n > 260 {
			t.Errorf("the follow-up sparks: segment %d is %+v", i, c)
		}
	}
	if top, _ := d.top(); top.priority >= PriorityTurn {
		t.Error("the end would cover a new turn")
	}
}

// A follow-up that opens while the end is playing rises from what is left, without the spark of a new wake.
func TestReactorFollowUpDoesNotWakeAgain(t *testing.T) {
	reactorLast.Store(&reactorFrame{colors: make([]Color, Segments), at: time.Now()})
	f := part(t, "listening")
	for at := time.Duration(0); at < time.Second; at += FrameInterval {
		if n := ringLight(f(at)); n > Segments*260 {
			t.Fatalf("at %v it is at %d: want only the hum", at, n)
		}
	}
}

// A follow-up opens over the end of the reply before it, which runs out underneath. When the follow-up
// ends, the ring goes out once: the older end must not come back for a frame after it.
func TestReactorAnOldEndDoesNotFlashAfterTheNext(t *testing.T) {
	d := NewDriver(ringInDir(t))
	d.quiet = func() bool { return false }
	startDriver(t, d)

	turn := d.Claim(PriorityTurn)
	turn.Paint(solid(blue))
	waitFor(t, d.ring, blue)

	var flashed atomic.Bool
	d.Claim(PriorityBusy).ShowFor(Content{Animate: func(ctx context.Context, r *Ring) error {
		flashed.Store(true)
		return nil
	}}, 20*time.Millisecond)
	time.Sleep(60 * time.Millisecond)

	d.Claim(PriorityBusy).ShowFor(Content{Frame: solid(green)}, 40*time.Millisecond)
	turn.Clear()
	waitFor(t, d.ring, Color{})
	time.Sleep(60 * time.Millisecond)
	if flashed.Load() {
		t.Error("the end that ran out underneath was shown after the newer one")
	}
	if n := len(d.stack()); n != 0 {
		t.Errorf("%d claims left on the ring", n)
	}
}
