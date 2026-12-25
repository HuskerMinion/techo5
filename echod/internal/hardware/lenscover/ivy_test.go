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

// pinBench plays readings to a Cover, one each time it asks, then the last for ever or an error.
func pinBench(t *testing.T, end error, readings ...bool) (*Cover, *[]bool) {
	t.Helper()
	pin, every := coverPin, coverPoll
	t.Cleanup(func() { coverPin, coverPoll = pin, every })
	coverPoll = time.Millisecond
	n := 0
	coverPin = func() (bool, error) {
		if n >= len(readings) {
			return readings[len(readings)-1], end
		}
		n++
		return readings[n-1], nil
	}
	c := &Cover{}
	var moves []bool
	c.Changed.Listen(func(covered bool) { moves = append(moves, covered) })
	return c, &moves
}

// Each move is told once, and one odd reading is not a move.
func TestAPolledShutterTellsEachMoveOnce(t *testing.T) {
	gone := errors.New("gone")
	c, moves := pinBench(t, gone, false, false, true, false, false, true, true, true, false, false)
	if err := c.Start(context.Background()); err != nil || !c.Present() || c.Covered() {
		t.Fatalf("start: err=%v present=%v covered=%v", err, c.Present(), c.Covered())
	}
	if err := c.Run(context.Background()); !errors.Is(err, gone) {
		t.Errorf("a pin that cannot be read ended Run with %v", err)
	}
	if m := *moves; len(m) != 2 || !m[0] || m[1] {
		t.Errorf("moves %v, want closed then open", m)
	}
}

func TestAPolledShutterStopsWhenTold(t *testing.T) {
	c, _ := pinBench(t, nil, true)
	if err := c.Start(context.Background()); err != nil || !c.Covered() {
		t.Fatalf("start: err=%v covered=%v", err, c.Covered())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := c.Run(ctx); err != nil {
		t.Errorf("stopping gave %v", err)
	}
}

// A pin that cannot be read at start is no shutter: nothing is reported, not an open one.
func TestAnUnreadableShutterIsNotReported(t *testing.T) {
	c, _ := pinBench(t, nil, false)
	coverPin = func() (bool, error) { return false, errors.New("no table") }
	if err := c.Start(context.Background()); err != nil || c.Present() {
		t.Errorf("err=%v present=%v, want none and absent", err, c.Present())
	}
}
