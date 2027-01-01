package led

import (
	"context"
	"testing"
	"time"
)

// watchSplash runs Splash on a ring of its own and samples what reaches the hardware until it
// returns, reporting the brightest channel seen in any frame and how long it ran.
func watchSplash(t *testing.T, ctx context.Context, ready, setup func() bool, walkFor time.Duration, look SplashLook) (peak uint8, took time.Duration) {
	t.Helper()

	r := ringInDir(t)
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- Splash(ctx, r, ready, setup, walkFor, look) }()

	sample := func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, b := range r.last {
			peak = max(peak, b)
		}
	}
	for {
		select {
		case err := <-done:
			took = time.Since(start)
			sample()
			if err != nil {
				t.Fatal(err)
			}
			return peak, took
		case <-time.After(time.Millisecond):
			sample()
		}
	}
}

// readyAfter reports true once d has passed, so the splash walks for a while and then runs the comet.
func readyAfter(d time.Duration) func() bool {
	at := time.Now().Add(d)
	return func() bool { return time.Now().After(at) }
}

// peakOf is the brightest channel of c.
func peakOf(c Color) uint8 { return max(c.R, c.G, c.B) }

// With every ring effect None the splash shows nothing, neither the walk nor the comet
// (techo5-dot#134).
func TestTheSplashIsDarkWhenTheRingIsDark(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	peak, took := watchSplash(t, ctx, readyAfter(10*FrameInterval), nil, time.Minute, SplashLook{Dark: true})
	if peak != 0 {
		t.Errorf("a dark splash lit the ring (brightest channel %d)", peak)
	}
	if took >= SplashConfirm {
		t.Errorf("a dark splash ran for %v, as long as the comet", took)
	}
}

// A device that still needs setting up says so whatever the ring effects are: the orange of first run
// is not a ring effect, and without it nobody can tell the device is waiting for them.
func TestADarkSplashStillShowsSetup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*FrameInterval)
	defer cancel()

	peak, _ := watchSplash(t, ctx, func() bool { return false }, func() bool { return true }, 0, SplashLook{Dark: true})
	if peak == 0 {
		t.Error("a device that needs setting up showed no orange with every ring effect None")
	}
}

// In quiet hours the splash is dimmed as every other status indication is (dimSegments), and
// otherwise it is as bright as it always was.
func TestTheSplashDimsInQuietHours(t *testing.T) {
	dimmed := peakOf(dimSegments(Solid(HomeAssistant))[0])

	for _, quiet := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		peak, _ := watchSplash(t, ctx, readyAfter(10*FrameInterval), nil, time.Minute,
			SplashLook{Quiet: func() bool { return quiet }})
		cancel()

		switch {
		case peak == 0:
			t.Errorf("quiet %v: the splash showed nothing", quiet)
		case quiet && peak > dimmed:
			t.Errorf("in quiet hours the splash reached %d, want at most the dimmed %d", peak, dimmed)
		case !quiet && peak <= dimmed:
			t.Errorf("outside quiet hours the splash reached only %d, as if dimmed (%d)", peak, dimmed)
		}
	}

	// First run's orange is part of the splash and dims with it, still showing.
	ctx, cancel := context.WithTimeout(context.Background(), 20*FrameInterval)
	defer cancel()
	peak, _ := watchSplash(t, ctx, func() bool { return false }, func() bool { return true }, 0,
		SplashLook{Quiet: func() bool { return true }})
	if want := peakOf(dimSegments(Solid(Setup))[0]); peak == 0 || peak > want {
		t.Errorf("in quiet hours first run's orange reached %d, want lit and at most %d", peak, want)
	}
}
