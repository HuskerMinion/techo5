//go:build dot && (donut || cannoli || lidar)

package privacy

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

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
	if !m.SoftwareMuted() || !m.Saved() {
		t.Fatalf("expected SoftwareMuted and Saved true after Set(true)")
	}
	if got, err := m.Get(); err != nil || !got {
		t.Fatalf("Get() after Set(true) = (%v, %v), want (true, nil)", got, err)
	}

	// Hardware latch blocks software unmute.
	latched = true
	if err := m.Set(false); !errors.Is(err, errButtonOnly) {
		t.Fatalf("Set(false) while latched = %v, want errButtonOnly", err)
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
		if HeldByTheDaemon(m) {
			t.Fatal("gpio-privacy latch reported HeldByTheDaemon = true")
		}
		Seed(true)
		if SoftwareCut() {
			t.Fatal("Seed(true) set SoftwareCut on 4.9 gpio-privacy path")
		}
		if got, err := m.Get(); err != nil || got {
			t.Fatalf("latch.Get() = (%v, %v), want (false, nil)", got, err)
		}
		if err := m.Set(true); err != nil {
			t.Fatalf("latch.Set(true): %v", err)
		}
		b, err := os.ReadFile(enablePath)
		if err != nil || string(b) != "1" {
			t.Fatalf("enable = %q (%v), want %q", string(b), err, "1")
		}
		if err := os.WriteFile(filepath.Join(dir, "state"), []byte("1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := m.Set(false); !errors.Is(err, errButtonOnly) {
			t.Fatalf("latch.Set(false) while muted = %v, want errButtonOnly", err)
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
