//go:build dot && (donut || cannoli)

package privacy

import (
	"errors"
	"io"
	"testing"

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
