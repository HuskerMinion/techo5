//go:build !dot && !spot && !panel

package touch

import (
	"context"
	"io"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

// A finger that slides sideways further than a tap moves, though not as far as a swipe, sends nothing
// at all, but says it has wandered while it is down; one still within a tap's reach has not, and with
// no finger down nothing has.
func TestAFingerSaysItWandered(t *testing.T) {
	abs := func(code uint16, v int32) input.Event { return input.Event{Type: input.EvAbs, Code: code, Value: v} }
	syn := input.Event{Type: input.EvSyn, Code: synReport}
	// The panel's raw Y is the screen's X, scaled down to it: twice tapMove raw is past it on screen.
	step := 2*int32(tapMove) + 8
	events := []input.Event{
		abs(absMTSlot, 0), abs(absMTTrackingID, 1), abs(absMTPositionX, 400), abs(absMTPositionY, 600), syn,
		abs(absMTPositionY, 602), syn, // still a tap
		abs(absMTPositionY, 600+step), syn, // slid off sideways
		abs(absMTTrackingID, -1), syn,
	}
	s := &Screen{rawW: 800, rawH: 1280}
	var gestures []Gesture
	s.Gestures.Listen(func(g Gesture) { gestures = append(gestures, g) })
	// What Wandered said as each event was read, so after the ones before it were taken.
	var said []bool
	read := func() (input.Event, error) {
		said = append(said, s.Wandered())
		if len(events) == 0 {
			return input.Event{}, io.EOF
		}
		e := events[0]
		events = events[1:]
		return e, nil
	}
	_ = s.track(context.Background(), "test", read)

	// Reads 5, 7, 9 come after the landing, the small move and the slide; read 12 after the lift.
	if said[5] || said[7] {
		t.Errorf("a finger within a tap's reach says it wandered: %v", said)
	}
	if !said[9] {
		t.Errorf("a finger that slid off says it has not wandered: %v", said)
	}
	if said[len(said)-1] {
		t.Errorf("with no finger down, one still says it wandered: %v", said)
	}
	for _, g := range gestures {
		if g.Kind == Tap {
			t.Errorf("a finger that slid off lifted as a tap: %v", gestures)
		}
	}
}
