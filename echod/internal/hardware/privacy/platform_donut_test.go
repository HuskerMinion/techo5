//go:build dot && (donut || cannoli || lidar)

package privacy

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

func TestMainlineLatchSoftAndHard(t *testing.T) {
	wasLatch := donutLatch
	wasGrace := donutKeyGrace
	wasCodec := codec.Load()
	wasCodecRead := codecRead.Load()
	donutKeyGrace = 0
	var codecCalls []bool
	SetCodec(func(cut bool) error {
		codecCalls = append(codecCalls, cut)
		return nil
	}, func() (bool, error) { return softwareCut.Load(), nil })
	t.Cleanup(func() {
		donutLatch = wasLatch
		donutKeyGrace = wasGrace
		codec.Store(wasCodec)
		codecRead.Store(wasCodecRead)
		softwareCut.Store(false)
		donutLifted.Store(false)
	})

	latched := false
	donutLatch = func() (bool, error) { return latched, nil }
	softwareCut.Store(false)

	var m mainlineLatch
	got, err := m.Get()
	if err != nil || got {
		t.Fatalf("initial Get() = (%v, %v), want (false, nil)", got, err)
	}

	if err := m.Set(true); err != nil {
		t.Fatalf("Set(true): %v", err)
	}
	if !m.SoftwareMuted() {
		t.Fatalf("expected SoftwareMuted true after Set(true)")
	}
	if got, err := m.Get(); err != nil || !got {
		t.Fatalf("Get() after Set(true) = (%v, %v), want (true, nil)", got, err)
	}

	// Hardware latch blocks software unmute.
	latched = true
	if err := m.Set(false); !errors.Is(err, ErrButtonOnly) {
		t.Fatalf("Set(false) while latched = %v, want ErrButtonOnly", err)
	}

	// Button release lifts software mute via donutFollow.
	events := []input.Event{
		{Type: input.EvSw, Code: swMuteDevice, Value: 0},
	}
	idx := 0
	notified := 0
	donutFollow(func() (input.Event, error) {
		if idx >= len(events) {
			return input.Event{}, io.EOF
		}
		e := events[idx]
		idx++
		return e, nil
	}, func() { notified++ })

	if notified != 1 {
		t.Fatalf("notified = %d, want 1", notified)
	}
	if m.SoftwareMuted() {
		t.Fatalf("expected software mute lifted after switch release")
	}
	if !m.LiftedByButton() {
		t.Fatalf("expected LiftedByButton true once")
	}
	if m.LiftedByButton() {
		t.Fatalf("expected LiftedByButton false on second read")
	}

	// Software unmute succeeds when hardware is not latched.
	latched = false
	if err := m.Set(true); err != nil {
		t.Fatalf("Set(true) again: %v", err)
	}
	if err := m.Set(false); err != nil {
		t.Fatalf("Set(false) unlatched: %v", err)
	}
	if got, err := m.Get(); err != nil || got {
		t.Fatalf("final Get() = (%v, %v), want (false, nil)", got, err)
	}
	wantCodec := []bool{true, false, true, false}
	if len(codecCalls) != len(wantCodec) {
		t.Fatalf("codecCalls = %v, want %v", codecCalls, wantCodec)
	}
	for i := range wantCodec {
		if codecCalls[i] != wantCodec[i] {
			t.Fatalf("codecCalls[%d] = %v, want %v (all: %v)", i, codecCalls[i], wantCodec[i], codecCalls)
		}
	}
}

func TestPlatformMuteSelectsGpioPrivacyOrMainlineLatch(t *testing.T) {
	wasDir := gpioPrivacyDir
	t.Cleanup(func() {
		gpioPrivacyDir = wasDir
		softwareCut.Store(false)
	})

	t.Run("gpio_privacy_present_4_9", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "state"), []byte("0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		enablePath := filepath.Join(dir, "enable")
		if err := os.WriteFile(enablePath, []byte("0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gpioPrivacyDir = dir
		softwareCut.Store(false)

		if useMainlineLatch() {
			t.Fatal("useMainlineLatch() = true with gpio-privacy directory present")
		}
		m, err := platformMute()
		if err != nil {
			t.Fatalf("platformMute: %v", err)
		}
		if _, ok := m.(latch); !ok {
			t.Fatalf("platformMute() = %T, want latch", m)
		}
		if !HeldByTheDaemon(m) {
			t.Fatal("gpio-privacy latch reported HeldByTheDaemon = false")
		}
		if got, err := m.Get(); err != nil || got {
			t.Fatalf("latch.Get() = (%v, %v), want (false, nil)", got, err)
		}
		Seed(true)
		if !SoftwareCut() {
			t.Fatal("Seed(true) did not set SoftwareCut")
		}
		if err := m.Set(false); err != nil {
			t.Fatalf("latch.Set(false): %v", err)
		}
		if SoftwareCut() {
			t.Fatal("Set(false) left the software mute on")
		}
		if err := m.Set(true); err != nil {
			t.Fatalf("latch.Set(true): %v", err)
		}
		if b, err := os.ReadFile(enablePath); err != nil || string(b) != "0\n" {
			t.Fatalf("enable = %q (%v): the software mute touched the latch", string(b), err)
		}
		if err := os.WriteFile(filepath.Join(dir, "state"), []byte("1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := m.Set(false); !errors.Is(err, ErrButtonOnly) {
			t.Fatalf("latch.Set(false) while latched = %v, want ErrButtonOnly", err)
		}
		if can, err := m.(latch).SetLatch(); !can || err != nil {
			t.Fatalf("SetLatch = %v, %v; want true, nil", can, err)
		}
		if b, err := os.ReadFile(enablePath); err != nil || string(b) != "1" {
			t.Fatalf("enable = %q (%v), want %q", string(b), err, "1")
		}
	})

	t.Run("gpio_privacy_absent_mainline_6_18", func(t *testing.T) {
		gpioPrivacyDir = filepath.Join(t.TempDir(), "absent-gpio-privacy")
		softwareCut.Store(false)

		wantMainline := layout.Cannoli() || layout.Lidar()
		if got := useMainlineLatch(); got != wantMainline {
			t.Fatalf("useMainlineLatch() = %v, want %v (Brownie=%v, Cannoli=%v, Lidar=%v)",
				got, wantMainline, layout.Brownie(), layout.Cannoli(), layout.Lidar())
		}
		m, err := platformMute()
		if err != nil {
			t.Fatalf("platformMute: %v", err)
		}
		if wantMainline {
			if _, ok := m.(mainlineLatch); !ok {
				t.Fatalf("platformMute() = %T, want mainlineLatch", m)
			}
			if !HeldByTheDaemon(m) {
				t.Fatal("mainlineLatch reported HeldByTheDaemon = false")
			}
			Seed(true)
			if !SoftwareCut() {
				t.Fatal("Seed(true) did not set SoftwareCut on mainline 6.18 path")
			}
		} else {
			if _, ok := m.(latch); !ok {
				t.Fatalf("platformMute() = %T, want latch", m)
			}
		}
	})
}

func TestFollowLatchHearsOnlyTheMuteSwitch(t *testing.T) {
	events := []input.Event{
		{Type: input.EvSw, Code: swMuteDevice, Value: 1},
		{Type: input.EvSw, Code: swMuteDevice + 1, Value: 1},
		{Type: input.EvKey, Code: swMuteDevice, Value: 1},
		{Type: input.EvSw, Code: swMuteDevice, Value: 0},
	}
	var moves []bool
	followLatch(func() (input.Event, error) {
		if len(events) == 0 {
			return input.Event{}, io.EOF
		}
		event := events[0]
		events = events[1:]
		return event, nil
	}, func(latched bool) { moves = append(moves, latched) })
	if !slices.Equal(moves, []bool{true, false}) {
		t.Errorf("heard %v, want on and off", moves)
	}
}

// Without a switch to follow (the Echo Input) the latch is polled: each move is handed on, and the release
// has lifted the software mute by then.
func TestTheLatchIsPolledWithoutItsSwitch(t *testing.T) {
	if _, err := input.Find(latchSwitch); err == nil {
		t.Skip("this machine has the switch")
	}
	wasDir, wasStopped := gpioPrivacyDir, latchPollStopped
	var reading, stop atomic.Bool
	ended := make(chan struct{})
	latchPollStopped = func() bool {
		if !stop.Load() {
			return false
		}
		close(ended) // asked no more once it has said so
		return true
	}
	wasLatch, latched := donutLatch, atomic.Bool{}
	donutLatch = func() (bool, error) { reading.Store(true); return latched.Load(), nil }
	gpioPrivacyDir = t.TempDir()
	t.Cleanup(func() {
		stop.Store(true)
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Error("the poll did not end")
		}
		gpioPrivacyDir, latchPollStopped = wasDir, wasStopped
		softwareCut.Store(false)
		donutLifted.Store(false)
		donutLatch = wasLatch
	})

	var m latch
	moves := make(chan bool, 4)
	if !m.OnMove(func() { is, _ := m.Get(); moves <- is }) {
		t.Fatal("the latch's moves are not reported")
	}
	for deadline := time.Now().Add(5 * time.Second); !reading.Load(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the latch is not read")
		}
	}
	_ = m.Set(true)
	for _, want := range []bool{true, false} {
		latched.Store(want)
		select {
		case is := <-moves:
			if is != want {
				t.Fatalf("muted %v as the latch went to %v", is, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("the latch going to %v was not reported", want)
		}
	}
	if m.SoftwareMuted() || !m.LiftedByButton() {
		t.Error("the button's release left the software mute on")
	}
}

// A release heard late, after a software mute went on over the open latch, was not that mute's: it stays. Once the
// latch has been on over it, its release lifts it.
func TestAReleaseFromBeforeTheSoftwareMuteDoesNotLiftIt(t *testing.T) {
	was := donutLatch
	t.Cleanup(func() {
		donutLatch = was
		softwareCut.Store(false)
		donutLifted.Store(false)
		donutOpen.Store(false)
	})
	latched := false
	donutLatch = func() (bool, error) { return latched, nil }

	var m softMute
	if err := m.Set(true); err != nil {
		t.Fatal(err)
	}
	latchMoved(false)
	if !m.SoftwareMuted() || m.LiftedByButton() {
		t.Fatal("a release from before the software mute lifted it")
	}
	latchMoved(true)
	latchMoved(false)
	if m.SoftwareMuted() || !m.LiftedByButton() {
		t.Error("the release of a latch that went on over the software mute left it on")
	}

	// The latch is found on before its move is heard, as after SetLatch.
	_ = m.Set(true)
	latched = true
	if on, err := m.Latched(); !on || err != nil {
		t.Fatalf("Latched() = %v, %v", on, err)
	}
	latchMoved(false)
	if m.SoftwareMuted() {
		t.Error("the release of a latch that was read as on left the software mute on")
	}
}

func TestNoMovesWithoutTheDriver(t *testing.T) {
	was := gpioPrivacyDir
	t.Cleanup(func() { gpioPrivacyDir = was })
	gpioPrivacyDir = filepath.Join(t.TempDir(), "absent")
	if (latch{}).OnMove(func() {}) {
		t.Error("moves promised without a driver")
	}
}

// A software mute reads as muted though the latch cannot be read.
func TestASoftwareMuteReadsMutedWithoutTheLatch(t *testing.T) {
	was := donutLatch
	t.Cleanup(func() { donutLatch = was; softwareCut.Store(false) })
	donutLatch = func() (bool, error) { return false, errors.New("read failed") }
	softwareCut.Store(true)
	if is, err := (softMute{}).Get(); !is || err != nil {
		t.Errorf("Get() = %v, %v; want true, nil", is, err)
	}
}

// The latch is saved as a mute too, so that an older version and the first frames of a start find it.
func TestTheWholeMuteIsSaved(t *testing.T) {
	if _, ok := any(softMute{}).(interface{ Saved() bool }); ok {
		t.Error("only part of the mute is saved")
	}
}
