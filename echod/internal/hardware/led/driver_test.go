package led

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// waitLimit is a generous deadline for polling helpers so a slow or loaded CI runner does not fail
// a test over a scheduling stall while a genuinely broken driver still fails promptly.
const waitLimit = 5 * time.Second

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

	deadline := time.Now().Add(waitLimit)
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

// waitFor polls until the ring shows what is expected or waitLimit elapses, which is what a test
// wants when a scheduling hop or ticker delay under load is the only thing in the way. A fixed sleep
// either flakes or is slower than every run needs to be.
func waitFor(t *testing.T, r *Ring, want Color) Color {
	t.Helper()

	deadline := time.Now().Add(waitLimit)
	for {
		got := shown(t, r)
		if got == want || time.Now().After(deadline) {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// syncDriver waits until the render loop's watcher has evaluated the current claims, so a test
// checking that an action left the ring alone does not race ahead of the driver or rely on a fixed
// sleep.
func syncDriver(t *testing.T, d *Driver) {
	t.Helper()

	reply := make(chan struct{})
	timer := time.NewTimer(waitLimit)
	defer timer.Stop()

	select {
	case d.ping <- reply:
	case <-timer.C:
		t.Fatal("driver did not answer sync")
	}
	select {
	case <-reply:
	case <-timer.C:
		t.Fatal("driver did not finish sync")
	}
}

func waitSignal(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()

	timer := time.NewTimer(waitLimit)
	defer timer.Stop()

	select {
	case <-ch:
	case <-timer.C:
		t.Fatal(msg)
	}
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

// startDriver wires the test sync channel and runs d in the background, waiting for Run to exit
// during cleanup so no goroutine is still writing to t.TempDir when the test finishes.
func startDriver(t *testing.T, d *Driver) *Driver {
	t.Helper()

	d.ping = make(chan chan struct{})
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = d.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return d
}

func running(t *testing.T) *Driver {
	t.Helper()

	d := NewDriver(ringInDir(t))
	// Keep other tests independent of any host config file and wall-clock quiet hours.
	d.quiet = func() bool { return false }
	return startDriver(t, d)
}

// A higher priority wins however the claims were taken, and releasing it reveals what was underneath
// rather than leaving the ring blank or stuck.
func TestPriorityWinsAndUncovers(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("base alone shows %+v, want green", got)
	}

	turn := d.Claim(PriorityTurn)
	turn.Paint(solid(blue))
	if got := waitFor(t, d.ring, blue); got != blue {
		t.Fatalf("with a turn claim the ring shows %+v, want blue", got)
	}

	// The failure has to win even though the turn claimed the ring first and is still holding it.
	trouble := d.Claim(PriorityTrouble)
	trouble.Paint(solid(red))
	if got := waitFor(t, d.ring, red); got != red {
		t.Fatalf("with trouble up the ring shows %+v, want red", got)
	}

	// This is the case that was broken before: the turn ending must not take the failure away.
	turn.Release()
	syncDriver(t, d)
	if got := shown(t, d.ring); got != red {
		t.Fatalf("after the turn ended the ring shows %+v, want red still", got)
	}

	trouble.Release()
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("after trouble released the ring shows %+v, want the base back", got)
	}
}

// A claim taken but never given anything to say must not blank the ring.
func TestEmptyClaimShowsNothing(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("base shows %+v, want green", got)
	}

	_ = d.Claim(PriorityBoot)
	syncDriver(t, d)

	if got := shown(t, d.ring); got != green {
		t.Errorf("an empty claim changed the ring to %+v", got)
	}
}

// A timed claim releases itself.
func TestTimedClaimExpires(t *testing.T) {
	d := NewDriver(ringInDir(t))
	d.quiet = func() bool { return false }

	// Drive the claim deadline with a fake clock so a loaded runner can never stall past the
	// notice's lifetime before the test observes it.
	type deadlineWaiter struct {
		until  time.Time
		cancel context.CancelFunc
	}
	var (
		clockMu sync.Mutex
		fakeNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		waiters []deadlineWaiter
	)
	d.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	}
	d.withDeadline = func(parent context.Context, until time.Time) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(parent)
		clockMu.Lock()
		if !fakeNow.Before(until) {
			clockMu.Unlock()
			cancel()
			return ctx, cancel
		}
		waiters = append(waiters, deadlineWaiter{until: until, cancel: cancel})
		clockMu.Unlock()
		return ctx, cancel
	}
	advance := func(dt time.Duration) {
		clockMu.Lock()
		fakeNow = fakeNow.Add(dt)
		now := fakeNow
		var keep []deadlineWaiter
		var due []context.CancelFunc
		for _, w := range waiters {
			if !now.Before(w.until) {
				due = append(due, w.cancel)
			} else {
				keep = append(keep, w)
			}
		}
		waiters = keep
		clockMu.Unlock()
		for _, cancel := range due {
			cancel()
		}
	}

	startDriver(t, d)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("base shows %+v, want green", got)
	}

	notice := d.Claim(PriorityNotice)
	notice.PaintFor(solid(blue), 400*time.Millisecond)
	if got := waitFor(t, d.ring, blue); got != blue {
		t.Fatalf("the notice shows %+v, want blue", got)
	}

	// Still active just before the deadline.
	advance(399 * time.Millisecond)
	syncDriver(t, d)
	if got := shown(t, d.ring); got != blue {
		t.Fatalf("before the deadline the ring shows %+v, want blue", got)
	}

	// Crossing the deadline releases the timed claim and uncovers the base.
	advance(time.Millisecond)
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

	if got := waitFor(t, d.ring, blue); got != blue {
		t.Errorf("the ring shows %+v, want the later claim", got)
	}

	second.Release()
	if got := waitFor(t, d.ring, green); got != green {
		t.Errorf("after the later claim released the ring shows %+v, want the earlier one", got)
	}
}

// Changing content on the claim that is showing takes effect without re-claiming.
func TestContentSwap(t *testing.T) {
	d := running(t)

	c := d.Claim(PriorityTurn)
	c.Paint(solid(green))
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("before swap the ring shows %+v, want green", got)
	}

	c.Paint(solid(red))
	if got := waitFor(t, d.ring, red); got != red {
		t.Errorf("after a swap the ring shows %+v, want red", got)
	}

	c.Clear()
	if got := waitFor(t, d.ring, Color{}); got != (Color{}) {
		t.Errorf("after clearing the only claim the ring shows %+v, want blank", got)
	}
}

// A claim underneath being repainted must not restart the animation on top of it. This is why the
// boot walk used to begin again whenever Home Assistant reported anything.
func TestLowerClaimDoesNotRestartTheTop(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("base shows %+v, want green", got)
	}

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
	if got := waitFor(t, d.ring, blue); got != blue {
		t.Fatalf("the boot animation shows %+v, want blue", got)
	}

	if n := starts.Load(); n != 1 {
		t.Fatalf("the animation started %d times before anything changed", n)
	}

	// Anything at all happening underneath. Sync after each paint so the watcher processes every
	// change rather than coalescing them behind a single wake.
	for range 3 {
		base.Paint(solid(red))
		syncDriver(t, d)
		base.Paint(solid(green))
		syncDriver(t, d)
	}

	if n := starts.Load(); n != 1 {
		t.Errorf("the animation restarted: %d starts", n)
	}
	if got := shown(t, d.ring); got != blue {
		t.Errorf("the ring shows %+v, want the boot animation still", got)
	}

	// Changing the top claim itself does restart it, which is the point of the distinction.
	boot.Show(Content{Frame: solid(red)})
	if got := waitFor(t, d.ring, red); got != red {
		t.Errorf("after changing the top claim the ring shows %+v, want red", got)
	}
}

// Using a released claim is harmless, since a holder may outlive its turn on the ring.
func TestReleasedClaimIsInert(t *testing.T) {
	d := running(t)

	base := d.Claim(PriorityBase)
	base.Paint(solid(green))
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("base shows %+v, want green", got)
	}

	gone := d.Claim(PriorityTrouble)
	gone.Paint(solid(red))
	if got := waitFor(t, d.ring, red); got != red {
		t.Fatalf("trouble shows %+v, want red", got)
	}
	gone.Release()
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("after release the ring shows %+v, want green", got)
	}

	gone.Paint(solid(blue))
	syncDriver(t, d)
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
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("base shows %+v, want green", got)
	}

	// A quiet room, then a loud one, from the same source the driver reads every frame.
	var loud atomic.Bool
	polled := make(chan struct{}, 1)
	room := d.Claim(PriorityRoom)
	room.React(EffectRoomGlow, blue, Room{Level: func() float64 {
		select {
		case polled <- struct{}{}:
		default:
		}
		if loud.Load() {
			return 1
		}
		return 0
	}})
	waitSignal(t, polled, "room reaction never polled the room")

	if got := waitFor(t, d.ring, green); got != green {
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
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("base shows %+v, want green", got)
	}

	// Silent throughout, so the reaction never draws anything of its own and what is underneath is the
	// whole of what the ring shows. Wait until the reaction has polled the room so we know it is
	// actively compositing base before repainting base underneath.
	polled := make(chan struct{}, 1)
	room := d.Claim(PriorityRoom)
	room.React(EffectRoomGlow, blue, Room{Level: func() float64 {
		select {
		case polled <- struct{}{}:
		default:
		}
		return 0
	}})
	waitSignal(t, polled, "room reaction never polled the room")

	if got := waitFor(t, d.ring, green); got != green {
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
	// Wait for base to finish drawing before starting the heartbeat so a delayed base write cannot
	// land after the heartbeat check begins and look like bleed-through.
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("base shows %+v, want green", got)
	}

	// Heartbeat is entirely dark for most of its period, which is what makes it the case worth testing.
	turn := d.Claim(PriorityTurn)
	turn.Play(EffectHeartbeat, red)

	// Wait for the heartbeat's first write to replace green.
	deadline := time.Now().Add(waitLimit)
	for shown(t, d.ring) == green {
		if time.Now().After(deadline) {
			t.Fatal("the heartbeat never took over from the base")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Watch until the heartbeat's dark resting gap lands on the ring, confirming green never shows
	// through while the animation is dark.
	deadline = time.Now().Add(waitLimit)
	for {
		got := shown(t, d.ring)
		if got == green {
			t.Fatal("the light underneath showed through a resting heartbeat")
		}
		if got == (Color{}) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the heartbeat never reached its dark resting frame; last showed %+v", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// During quiet hours (techo5-dot#83), status animations and stills (turns, busy, mute, notices, trouble)
// dim to a soft bedroom glow without going dark, while the user's own light entity (PriorityBase), timers/
// sunrise wake lights (PriorityTimer), and ringing alarms (PriorityAlarm) keep full brightness.
func TestQuietHoursDimStatusClaimsAndPreserveLightAndAlarms(t *testing.T) {
	d := NewDriver(ringInDir(t))
	var quiet atomic.Bool
	quiet.Store(true)
	// Install the quiet predicate before starting Run so it never races with the render goroutine.
	d.quiet = quiet.Load
	startDriver(t, d)

	// PriorityBase stays at full brightness during quiet hours.
	base := d.Claim(PriorityBase)
	base.Paint(solid(green))
	if got := waitFor(t, d.ring, green); got != green {
		t.Fatalf("PriorityBase dimmed in quiet hours: got %+v, want %+v", got, green)
	}

	// PriorityTimer (timers & sunrise wake light) stays at full brightness.
	timer := d.Claim(PriorityTimer)
	timer.Paint(solid(blue))
	if got := waitFor(t, d.ring, blue); got != blue {
		t.Fatalf("PriorityTimer dimmed in quiet hours: got %+v, want %+v", got, blue)
	}
	timer.Release()

	// PriorityTurn dims visibly (> 0, <= ~15% of 255) during quiet hours, restores when quiet ends,
	// and dims again when quiet resumes.
	turn := d.Claim(PriorityTurn)
	turnColor := Color{R: 200, G: 100, B: 0}
	wantDim := dimSegments(solid(turnColor))[0]
	if wantDim == (Color{}) || wantDim.R == 0 || wantDim.R > 35 {
		t.Fatalf("dimSegments(%+v) = %+v, want soft non-zero glow", turnColor, wantDim)
	}
	turn.Paint(solid(turnColor))
	if got := waitFor(t, d.ring, wantDim); got != wantDim {
		t.Fatalf("PriorityTurn in quiet hours showed %+v, want %+v", got, wantDim)
	}
	quiet.Store(false)
	if got := waitFor(t, d.ring, turnColor); got != turnColor {
		t.Fatalf("PriorityTurn after quiet hours ended showed %+v, want %+v", got, turnColor)
	}
	quiet.Store(true)
	if got := waitFor(t, d.ring, wantDim); got != wantDim {
		t.Fatalf("PriorityTurn after quiet hours resumed showed %+v, want %+v", got, wantDim)
	}
	turn.Release()

	// PriorityAlarm overrides at full brightness even in quiet hours.
	alarm := d.Claim(PriorityAlarm)
	alarm.Paint(solid(red))
	if got := waitFor(t, d.ring, red); got != red {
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
