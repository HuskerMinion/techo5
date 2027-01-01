//go:build dot && (donut || cannoli || lidar)

package privacy

import (
	"errors"
	"testing"
	"time"
)

func withLatch(t *testing.T, set func() error, read func() (bool, error)) {
	t.Helper()
	oldSet, oldRead, oldWait := latchSet, donutLatch, latchSettle
	latchSet, donutLatch, latchSettle = set, read, 50*time.Millisecond
	t.Cleanup(func() { latchSet, donutLatch, latchSettle = oldSet, oldRead, oldWait })
}

func TestSetLatchWithoutTheLineSaysSo(t *testing.T) {
	withLatch(t, nil, func() (bool, error) { return false, nil })
	if can, err := (mainlineLatch{}).SetLatch(); can || err != nil {
		t.Fatalf("SetLatch = %v, %v; want false, nil on a board without the line", can, err)
	}
}

func TestSetLatchWaitsForTheLatch(t *testing.T) {
	on := false
	withLatch(t, func() error { on = true; return nil }, func() (bool, error) { return on, nil })
	if can, err := (mainlineLatch{}).SetLatch(); !can || err != nil {
		t.Fatalf("SetLatch = %v, %v; want true, nil", can, err)
	}
}

func TestSetLatchThatDoesNotTakeIsAnError(t *testing.T) {
	withLatch(t, func() error { return nil }, func() (bool, error) { return false, nil })
	if can, err := (mainlineLatch{}).SetLatch(); !can || err == nil {
		t.Fatalf("SetLatch = %v, %v; want true and an error when the latch stays off", can, err)
	}
}

func TestSetLatchPassesOnAPulseError(t *testing.T) {
	boom := errors.New("boom")
	withLatch(t, func() error { return boom }, func() (bool, error) { return false, nil })
	if _, err := (mainlineLatch{}).SetLatch(); !errors.Is(err, boom) {
		t.Fatalf("SetLatch error %v, want %v", err, boom)
	}
}
