//go:build !dot && !spot && !panel

package lenscover

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The display's shutter is pin 109 and no other: low open, high closed.
func TestTheSmartDisplayShutterIsReadFromItsPin(t *testing.T) {
	defer func(f func(...int) (map[int]bool, error)) { ivyPins = f }(ivyPins)
	var level bool
	var fail error
	ivyPins = func(pins ...int) (map[int]bool, error) {
		if len(pins) != 1 || pins[0] != 109 {
			t.Errorf("read pins %v, want 109 alone", pins)
		}
		return map[int]bool{109: level}, fail
	}
	for _, level = range []bool{true, false} {
		if covered, err := ivyCovered(); err != nil || covered != level {
			t.Errorf("level %v read covered=%v err=%v", level, covered, err)
		}
	}
	fail = errors.New("no table")
	if _, err := ivyCovered(); !errors.Is(err, fail) {
		t.Errorf("an unreadable table gave %v", err)
	}
}

// pinBench plays readings to a Cover, one each time it asks, then the last for ever. A nil reading is a pin
// that cannot be read. The context ends once every reading was asked for and one more.
func pinBench(t *testing.T, readings ...any) (context.Context, *Cover, *[]bool) {
	t.Helper()
	pin, every := coverPin, coverPoll
	t.Cleanup(func() { coverPin, coverPoll = pin, every })
	coverPoll = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	n := 0
	coverPin = func() (bool, error) {
		r := readings[min(n, len(readings)-1)]
		if n++; n > len(readings) {
			cancel()
		}
		if covered, ok := r.(bool); ok {
			return covered, nil
		}
		return false, errors.New("no table")
	}
	c := &Cover{}
	var moves []bool
	c.Changed.Listen(func(covered bool) { moves = append(moves, covered) })
	return ctx, c, &moves
}

// Each move is told once, and one odd reading is not a move.
func TestAPolledShutterTellsEachMoveOnce(t *testing.T) {
	ctx, c, moves := pinBench(t, false, false, true, false, false, true, true, true, false, false)
	if err := c.Start(context.Background()); err != nil || !c.Present() || c.Covered() {
		t.Fatalf("start: err=%v present=%v covered=%v", err, c.Present(), c.Covered())
	}
	if err := c.Run(ctx); err != nil {
		t.Errorf("stopping gave %v", err)
	}
	if m := *moves; len(m) != 2 || !m[0] || m[1] {
		t.Errorf("moves %v, want closed then open", m)
	}
}

func TestAPolledShutterStopsWhenTold(t *testing.T) {
	_, c, _ := pinBench(t, true)
	if err := c.Start(context.Background()); err != nil || !c.Covered() {
		t.Fatalf("start: err=%v covered=%v", err, c.Covered())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := c.Run(ctx); err != nil {
		t.Errorf("stopping gave %v", err)
	}
}

// A pin that cannot be read at start is a closed shutter, not an open one and not none: the camera asks
// Covered. It is told open once the pin has said so twice.
func TestAShutterUnreadableAtStartCountsAsClosed(t *testing.T) {
	ctx, c, moves := pinBench(t, nil, nil, false, false)
	if err := c.Start(ctx); err != nil || !c.Present() || !c.Covered() {
		t.Fatalf("start: err=%v present=%v covered=%v, want closed", err, c.Present(), c.Covered())
	}
	if err := c.Run(ctx); err != nil || c.Covered() {
		t.Errorf("err=%v covered=%v, want open once it was read", err, c.Covered())
	}
	if m := *moves; len(m) != 1 || m[0] {
		t.Errorf("moves %v, want open once", m)
	}
}

// One that can no longer be read closes at once, stays closed however long that lasts, and is followed
// again after it.
func TestAShutterThatBecomesUnreadableCloses(t *testing.T) {
	ctx, c, moves := pinBench(t, false, false, nil, nil, nil, false, false, nil)
	if err := c.Start(ctx); err != nil || c.Covered() {
		t.Fatalf("start: err=%v covered=%v", err, c.Covered())
	}
	if err := c.Run(ctx); err != nil || !c.Covered() {
		t.Errorf("err=%v covered=%v, want closed", err, c.Covered())
	}
	if m := *moves; len(m) != 3 || !m[0] || m[1] || !m[2] {
		t.Errorf("moves %v, want closed, open, closed", m)
	}
}
