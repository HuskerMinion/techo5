//go:build linux

package btaudio

import (
	"slices"
	"sync"
	"testing"
	"time"
)

type fakeModeAdapter struct {
	mu    sync.Mutex
	steps *[]string
}

func (a *fakeModeAdapter) Pairing(on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if on {
		*a.steps = append(*a.steps, "pairing:true")
	} else {
		*a.steps = append(*a.steps, "pairing:false")
	}
	return nil
}

func (a *fakeModeAdapter) Discover(on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if on {
		*a.steps = append(*a.steps, "discover:true")
	} else {
		*a.steps = append(*a.steps, "discover:false")
	}
	return nil
}

func pairingHarness(t *testing.T) (*Feature, *[]string, *[]func(), *int) {
	t.Helper()
	var (
		mu       sync.Mutex
		steps    []string
		timers   []func()
		held     int
		prevHold = holdProxy
		prevWin  = windowAfter
	)
	holdProxy = func() func() {
		mu.Lock()
		held++
		steps = append(steps, "hold")
		mu.Unlock()
		var once sync.Once
		return func() {
			once.Do(func() {
				mu.Lock()
				held--
				steps = append(steps, "release")
				mu.Unlock()
			})
		}
	}
	windowAfter = func(d time.Duration, fn func()) *time.Timer {
		mu.Lock()
		timers = append(timers, fn)
		mu.Unlock()
		return time.NewTimer(time.Hour)
	}
	t.Cleanup(func() {
		holdProxy = prevHold
		windowAfter = prevWin
	})
	f := &Feature{
		mode: &fakeModeAdapter{steps: &steps},
	}
	return f, &steps, &timers, &held
}

func TestPhonePairingHoldsTheProxyUntilClosed(t *testing.T) {
	f, steps, timers, held := pairingHarness(t)
	f.SetPhonePairing(true)
	if *held != 1 || !slices.Equal(*steps, []string{"hold", "pairing:true"}) {
		t.Fatalf("after open: held=%d steps=%v", *held, *steps)
	}
	f.SetPhonePairing(false)
	if *held != 0 || !slices.Equal(*steps, []string{"hold", "pairing:true", "pairing:false", "release"}) {
		t.Fatalf("after close: held=%d steps=%v", *held, *steps)
	}

	// Timeout and stale-timeout check.
	*steps = nil
	f.SetPhonePairing(true)
	firstTimer := (*timers)[len(*timers)-1]
	f.SetPhonePairing(true)
	secondTimer := (*timers)[len(*timers)-1]
	firstTimer()
	if *held != 1 {
		t.Fatalf("stale phoneOff released active window: held=%d steps=%v", *held, *steps)
	}
	secondTimer()
	if *held != 0 {
		t.Fatalf("active phoneOff did not release hold: held=%d steps=%v", *held, *steps)
	}

	// refresh()'s phoneJoined path clears f.phone before calling setPhonePairing(false, gen).
	f.SetPhonePairing(true)
	f.mu.Lock()
	gen := f.phoneGen
	f.phone = false
	f.mu.Unlock()
	f.modes.Lock()
	f.setPhonePairing(false, gen)
	f.modes.Unlock()
	if *held != 0 {
		t.Fatalf("phoneJoined path left proxy held: held=%d", *held)
	}
}

func TestPairingModeAndModeSwitchingKeepOneHold(t *testing.T) {
	f, steps, timers, held := pairingHarness(t)
	f.SetPairing(true)
	if *held != 1 || !slices.Equal(*steps, []string{"hold", "pairing:true", "discover:true"}) {
		t.Fatalf("after pairing open: held=%d steps=%v", *held, *steps)
	}
	firstPairTimer := (*timers)[len(*timers)-1]

	// Switching pairing -> phone pairing -> pairing keeps one continuous hold without releasing in between.
	f.SetPhonePairing(true)
	f.SetPairing(true)
	if *held != 1 || slices.Contains(*steps, "release") {
		t.Fatalf("switching modes flickered the hold: held=%d steps=%v", *held, *steps)
	}
	firstPairTimer()
	if *held != 1 {
		t.Fatalf("stale pairOff closed the newer window: held=%d", *held)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if *held != 0 || (*steps)[len(*steps)-1] != "release" {
		t.Fatalf("Close() did not release hold: held=%d steps=%v", *held, *steps)
	}
}

func TestNoAdapterDoesNotHoldTheProxy(t *testing.T) {
	f, steps, _, held := pairingHarness(t)
	f.mode = nil
	f.SetPhonePairing(true)
	f.SetPairing(true)
	if *held != 0 || len(*steps) != 0 {
		t.Fatalf("without adapter: held=%d steps=%v", *held, *steps)
	}
}
