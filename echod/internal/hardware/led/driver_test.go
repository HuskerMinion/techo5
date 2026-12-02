package led

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// ringInDir gives a Ring writing to a temporary directory, so the driver can be exercised without
// hardware. Only the frame attribute is read back.
func ringInDir(t *testing.T) *Ring {
	t.Helper()

	dir := t.TempDir()
	for _, name := range []string{"frame", "leds_current", "boot_animation"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatalf("preparing %s: %v", name, err)
		}
	}
	return &Ring{Path: dir}
}

// shown is the color of segment 0 as it reached the hardware: the frame SetFrame last wrote.
//
// Not read back from the attribute. A file standing in for the hardware is truncated and refilled on
// every write, so a read can catch it empty — which the real attribute, taking a whole frame at once,
// never does. Waiting only for the first frame, because until the driver has drawn one there is
// nothing to be the answer.
func shown(t *testing.T, r *Ring) Color {
	t.Helper()

	deadline := time.Now().Add(time.Second)
	for {
		r.mu.Lock()
		drawn := len(r.last) >= 3
		var c Color
		if drawn {
			c = Color{R: r.last[0], G: r.last[1], B: r.last[2]}
		}
		r.mu.Unlock()

		if drawn {
			return c
		}
		if time.Now().After(deadline) {
			t.Fatal("the ring was never written")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// settle waits for the render loop to write. The driver renders as soon as it is woken, so this only
// has to outlast a scheduling hop. It cannot simply be made generous: a timed claim expires on its own
// deadline, and a test watching one expire needs to look before it does.
func settle() { time.Sleep(40 * time.Millisecond) }

// waitFor is settle for something that has to change: it polls until the ring shows what is expected,
// which is what a test wants when a scheduling hop under load is the only thing in the way. A fixed
// sleep either flakes or is slower than every run needs to be.
func waitFor(t *testing.T, r *Ring, want Color) Color {
	t.Helper()

	deadline := time.Now().Add(time.Second)
	var got Color
	for time.Now().Before(deadline) {
		if got = shown(t, r); got == want {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	return got
}

func solid(c Color) []Color {
	out := make([]Color, Segments)
	for i := range out {
		out[i] = c
	}
	return out
}

var (
	red   = Color{R: 0xC0}
	green = Color{G: 0xC0}
	blue  = Color{B: 0xC0}
)

func running(t *testing.T) *Driver {
	t.Helper()

	d := NewDriver(ringInDir(t))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	go func() { _ = d.Run(ctx) }()
	return d
}

// A higher priority wins however the claims were taken, and releasing it reveals what was underneath
// rather than leaving the ring blank or stuck.
func TestPriorityWinsAndUncovers(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))
	settle()
	if got := shown(t, d.ring); got != green {
		t.Fatalf("base alone shows %+v, want green", got)
	}

	turn := d.Claim(PriorityTurn)
	turn.Paint(solid(blue))
	settle()
	if got := shown(t, d.ring); got != blue {
		t.Fatalf("with a turn claim the ring shows %+v, want blue", got)
	}

	// The failure has to win even though the turn claimed the ring first and is still holding it.
	trouble := d.Claim(PriorityTrouble)
	trouble.Paint(solid(red))
	settle()
	if got := shown(t, d.ring); got != red {
		t.Fatalf("with trouble up the ring shows %+v, want red", got)
	}

	// This is the case that was broken before: the turn ending must not take the failure away.
	turn.Release()
	settle()
	if got := shown(t, d.ring); got != red {
		t.Fatalf("after the turn ended the ring shows %+v, want red still", got)
	}

	trouble.Release()
	settle()
	if got := shown(t, d.ring); got != green {
		t.Fatalf("after trouble released the ring shows %+v, want the base back", got)
	}
}

// A claim taken but never given anything to say must not blank the ring.
func TestEmptyClaimShowsNothing(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))
	settle()

	_ = d.Claim(PriorityBoot)
	settle()

	if got := shown(t, d.ring); got != green {
		t.Errorf("an empty claim changed the ring to %+v", got)
	}
}

// A timed claim releases itself.
func TestTimedClaimExpires(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))

	// Long enough that a loaded machine still sees the notice before it goes, and waited for both ways
	// rather than slept on: a fixed sleep either side of 80 ms flaked under the full race run.
	notice := d.Claim(PriorityNotice)
	notice.PaintFor(solid(blue), 400*time.Millisecond)
	if got := waitFor(t, d.ring, blue); got != blue {
		t.Fatalf("the notice shows %+v, want blue", got)
	}
	if got := waitFor(t, d.ring, green); got != green {
		t.Errorf("after the notice expired the ring shows %+v, want the base back", got)
	}
}

// Among equal priorities the most recent claim wins, so two things of the same kind do not fight.
func TestLatestOfEqualPriorityWins(t *testing.T) {
	d := running(t)

	first := d.Claim(PriorityNotice)
	first.Paint(solid(green))
	second := d.Claim(PriorityNotice)
	second.Paint(solid(blue))
	settle()

	if got := shown(t, d.ring); got != blue {
		t.Errorf("the ring shows %+v, want the later claim", got)
	}

	second.Release()
	settle()
	if got := shown(t, d.ring); got != green {
		t.Errorf("after the later claim released the ring shows %+v, want the earlier one", got)
	}
}

// Changing content on the claim that is showing takes effect without re-claiming.
func TestContentSwap(t *testing.T) {
	d := running(t)

	c := d.Claim(PriorityTurn)
	c.Paint(solid(green))
	settle()

	c.Paint(solid(red))
	settle()
	if got := shown(t, d.ring); got != red {
		t.Errorf("after a swap the ring shows %+v, want red", got)
	}

	c.Clear()
	settle()
	if got := shown(t, d.ring); got != (Color{}) {
		t.Errorf("after clearing the only claim the ring shows %+v, want blank", got)
	}
}

// A claim underneath being repainted must not restart the animation on top of it. This is why the
// boot walk used to begin again whenever Home Assistant reported anything.
func TestLowerClaimDoesNotRestartTheTop(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))

	// Counted from the driver's goroutine and read from this one.
	var starts atomic.Int32
	boot := d.Claim(PriorityBoot)
	boot.Show(Content{Animate: func(ctx context.Context, r *Ring) error {
		starts.Add(1)
		if err := r.SetSegments(solid(blue)); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	}})
	settle()

	if n := starts.Load(); n != 1 {
		t.Fatalf("the animation started %d times before anything changed", n)
	}

	// Anything at all happening underneath.
	for range 3 {
		base.Paint(solid(red))
		settle()
		base.Paint(solid(green))
		settle()
	}

	if n := starts.Load(); n != 1 {
		t.Errorf("the animation restarted: %d starts", n)
	}
	if got := shown(t, d.ring); got != blue {
		t.Errorf("the ring shows %+v, want the boot animation still", got)
	}

	// Changing the top claim itself does restart it, which is the point of the distinction.
	boot.Show(Content{Frame: solid(red)})
	settle()
	if got := shown(t, d.ring); got != red {
		t.Errorf("after changing the top claim the ring shows %+v, want red", got)
	}
}

// Using a released claim is harmless, since a holder may outlive its turn on the ring.
func TestReleasedClaimIsInert(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))

	gone := d.Claim(PriorityTrouble)
	gone.Paint(solid(red))
	settle()
	gone.Release()
	settle()

	gone.Paint(solid(blue))
	settle()
	if got := shown(t, d.ring); got != green {
		t.Errorf("a released claim painted %+v", got)
	}
}

// A room reaction is dark until something happens, so while it is dark the light underneath has to show
// through: choosing to follow the room should not mean giving up the ring's own color for the evenings
// nobody says anything.
func TestARoomReactionShowsTheLightThroughItsSilence(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))

	// A quiet room, then a loud one, from the same source the driver reads every frame.
	var loud atomic.Bool
	room := d.Claim(PriorityRoom)
	room.React(EffectRoomGlow, blue, Room{Level: func() float64 {
		if loud.Load() {
			return 1
		}
		return 0
	}})
	settle()

	if got := shown(t, d.ring); got != green {
		t.Errorf("a silent room shows %+v, want the light underneath", got)
	}

	loud.Store(true)
	if got := waitFor(t, d.ring, blue); got != blue {
		t.Errorf("a loud room shows %+v, want the reaction", got)
	}

	// And back, without anything being claimed or released in between.
	loud.Store(false)
	if got := waitFor(t, d.ring, green); got != green {
		t.Errorf("once the room went quiet the ring shows %+v, want the light again", got)
	}
}

// Repainting the layer showing through has to reach the ring. The frame beneath is read once and handed
// to the effect above as a still, so without noticing the change the ring goes on compositing a frame
// that is no longer there — which is a segment turned on by hand doing nothing at all, silently, for as
// long as anything reacting to the room sits on top of it.
func TestRepaintingWhatShowsThroughReachesTheRing(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))

	// Silent throughout, so the reaction never draws anything of its own and what is underneath is the
	// whole of what the ring shows.
	room := d.Claim(PriorityRoom)
	room.React(EffectRoomGlow, blue, Room{Level: func() float64 { return 0 }})
	settle()

	if got := shown(t, d.ring); got != green {
		t.Fatalf("a silent room shows %+v, want the light underneath", got)
	}

	// Nothing is claimed or released, and the claim on top does not move.
	base.Paint(solid(red))
	if got := waitFor(t, d.ring, red); got != red {
		t.Errorf("after repainting underneath the ring shows %+v, want the new color", got)
	}
}

// Only something reading the room may be seen through. An animation that goes dark on purpose — a
// heartbeat between thumps, an alert between pulses — owns the ring while it does, or the layer beneath
// would strobe through every gap.
func TestADarkAnimationStillOwnsTheRing(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))

	// Heartbeat is entirely dark for most of its period, which is what makes it the case worth testing.
	turn := d.Claim(PriorityTurn)
	turn.Play(EffectHeartbeat, red)

	// Waited for rather than settled: until the animation's first write lands, the frame still holds
	// what the claim underneath left there, and reading that proves nothing.
	for shown(t, d.ring) == green {
		time.Sleep(FrameInterval)
	}

	for range 30 {
		if got := shown(t, d.ring); got == green {
			t.Fatal("the light underneath showed through a resting heartbeat")
		}
		time.Sleep(FrameInterval)
	}
}

// During quiet hours (techo5-dot#83), status animations and stills (turns, busy, mute, notices, trouble)
// dim to a soft bedroom glow without going dark, while the user's own light entity (PriorityBase), timers/
// sunrise wake lights (PriorityTimer), and ringing alarms (PriorityAlarm) keep full brightness.
func TestQuietHoursDimStatusClaimsAndPreserveLightAndAlarms(t *testing.T) {
	d := running(t)
	var quiet atomic.Bool
	d.quiet = quiet.Load

	// PriorityBase stays at full brightness during quiet hours.
	quiet.Store(true)
	base := d.Claim(PriorityBase)
	base.Paint(solid(green))
	settle()
	if got := shown(t, d.ring); got != green {
		t.Fatalf("PriorityBase dimmed in quiet hours: got %+v, want %+v", got, green)
	}

	// PriorityTimer (timers & sunrise wake light) stays at full brightness.
	timer := d.Claim(PriorityTimer)
	timer.Paint(solid(blue))
	settle()
	if got := shown(t, d.ring); got != blue {
		t.Fatalf("PriorityTimer dimmed in quiet hours: got %+v, want %+v", got, blue)
	}
	timer.Release()

	// PriorityTurn dims visibly (> 0, <= ~15% of 255) during quiet hours and restores when quiet ends.
	turn := d.Claim(PriorityTurn)
	turnColor := Color{R: 200, G: 100, B: 0}
	turn.Paint(solid(turnColor))
	settle()
	dimmed := shown(t, d.ring)
	if dimmed == (Color{}) || dimmed.R == 0 || dimmed.R > 35 {
		t.Fatalf("PriorityTurn in quiet hours showed %+v, want soft non-zero glow", dimmed)
	}
	quiet.Store(false)
	time.Sleep(70 * time.Millisecond)
	if got := shown(t, d.ring); got != turnColor {
		t.Fatalf("PriorityTurn after quiet hours ended showed %+v, want %+v", got, turnColor)
	}
	quiet.Store(true)
	time.Sleep(70 * time.Millisecond)
	turn.Release()

	// PriorityAlarm overrides at full brightness even in quiet hours.
	alarm := d.Claim(PriorityAlarm)
	alarm.Paint(solid(red))
	settle()
	if got := shown(t, d.ring); got != red {
		t.Fatalf("PriorityAlarm dimmed in quiet hours: got %+v, want %+v", got, red)
	}
	alarm.Release()

	// Already-minimal babymon Dimmest {10, 5, 0} is not crushed below quietMinPeak.
	dimFrame := Solid(Color{R: 10, G: 5, B: 0})
	gotMin := dimSegments(dimFrame)[0]
	if gotMin != (Color{R: 10, G: 5, B: 0}) {
		t.Fatalf("dimSegments crushed minimal indicator to %+v", gotMin)
	}
}
