//go:build !dot && !spot && !panel

package touch

import (
	"context"
	"io"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

func TestMultiTouchProtocolBHoldAndRepeatedSecondFingerTaps(t *testing.T) {
	defer func(w, h int) { Width, Height = w, h }(Width, Height)
	abs := func(code uint16, v int32) input.Event { return input.Event{Type: input.EvAbs, Code: code, Value: v} }
	syn := input.Event{Type: input.EvSyn, Code: synReport}

	// Finger 0 holds D-pad while Finger 1 taps Jump twice, then Finger 0 lifts before Finger 1's third hold.
	events := []input.Event{
		abs(absMTSlot, 0), abs(absMTTrackingID, 10), abs(absMTPositionX, 100), abs(absMTPositionY, 200), syn,
		abs(absMTSlot, 1), abs(absMTTrackingID, 11), abs(absMTPositionX, 600), abs(absMTPositionY, 900), syn,
		abs(absMTSlot, 1), abs(absMTTrackingID, -1), syn,
		abs(absMTSlot, 1), abs(absMTTrackingID, 12), abs(absMTPositionX, 610), abs(absMTPositionY, 910), syn,
		abs(absMTSlot, 0), abs(absMTTrackingID, -1), syn, // Finger 0 lifts while Finger 1 stays down!
		abs(absMTSlot, 1), abs(absMTPositionX, 620), syn, // Finger 1 moves while keeping ID 1
		abs(absMTSlot, 1), abs(absMTTrackingID, -1), syn,
	}

	s := &Screen{rawW: 800, rawH: 1280}
	var contacts []Contact
	var downs []bool
	s.Contacts.Listen(func(c Contact) { contacts = append(contacts, c) })
	s.Down.Listen(func(v bool) { downs = append(downs, v) })
	read := func() (input.Event, error) {
		if len(events) == 0 {
			return input.Event{}, io.EOF
		}
		e := events[0]
		events = events[1:]
		return e, nil
	}
	_ = s.track(context.Background(), "test", read)

	x0, y0 := s.landscape(100, 200)
	x1a, y1a := s.landscape(600, 900)
	x1b, y1b := s.landscape(610, 910)
	x1c, y1c := s.landscape(620, 910)
	want := []Contact{
		{ID: 0, Phase: ContactDown, X: x0, Y: y0},
		{ID: 1, Phase: ContactDown, X: x1a, Y: y1a},
		{ID: 1, Phase: ContactUp, X: x1a, Y: y1a},
		{ID: 1, Phase: ContactDown, X: x1b, Y: y1b},
		{ID: 0, Phase: ContactUp, X: x0, Y: y0},
		{ID: 1, Phase: ContactMove, X: x1c, Y: y1c},
		{ID: 1, Phase: ContactUp, X: x1c, Y: y1c},
	}
	if !slices.Equal(contacts, want) {
		t.Fatalf("Protocol B contacts =\n%+v\nwant:\n%+v", contacts, want)
	}
	// Down(true) once when the first finger lands, Down(false) once only when the last finger lifts.
	if !slices.Equal(downs, []bool{true, false}) {
		t.Fatalf("Down transitions = %v, want [true false]", downs)
	}
}

func TestMultiTouchProtocolASpotSynMTReport(t *testing.T) {
	defer func(w, h int) { Width, Height = w, h }(Width, Height)
	abs := func(code uint16, v int32) input.Event { return input.Event{Type: input.EvAbs, Code: code, Value: v} }
	key := func(code uint16, v int32) input.Event { return input.Event{Type: input.EvKey, Code: code, Value: v} }
	mt := input.Event{Type: input.EvSyn, Code: synMTReport}
	syn := input.Event{Type: input.EvSyn, Code: synReport}

	events := []input.Event{
		// Frame 1: Finger A lands.
		key(btnTouch, 1), abs(absMTTrackingID, 1), abs(absMTPositionX, 120), abs(absMTPositionY, 300), mt, syn,
		// Frame 2: Finger A stays + Finger B lands.
		abs(absMTTrackingID, 1), abs(absMTPositionX, 120), abs(absMTPositionY, 300), mt,
		abs(absMTTrackingID, 2), abs(absMTPositionX, 500), abs(absMTPositionY, 700), mt, syn,
		// Frame 3: Finger B lifts while Finger A moves.
		abs(absMTTrackingID, 1), abs(absMTPositionX, 140), abs(absMTPositionY, 300), mt, syn,
		// Frame 4: Finger A lifts via BTN_TOUCH=0.
		key(btnTouch, 0), mt, syn,
	}

	s := &Screen{rawW: 800, rawH: 1280}
	var contacts []Contact
	var downs []bool
	s.Contacts.Listen(func(c Contact) { contacts = append(contacts, c) })
	s.Down.Listen(func(v bool) { downs = append(downs, v) })
	read := func() (input.Event, error) {
		if len(events) == 0 {
			return input.Event{}, io.EOF
		}
		e := events[0]
		events = events[1:]
		return e, nil
	}
	_ = s.track(context.Background(), "test", read)

	xa1, ya1 := s.landscape(120, 300)
	xb, yb := s.landscape(500, 700)
	xa2, ya2 := s.landscape(140, 300)
	want := []Contact{
		{ID: 0, Phase: ContactDown, X: xa1, Y: ya1},
		{ID: 1, Phase: ContactDown, X: xb, Y: yb},
		{ID: 0, Phase: ContactMove, X: xa2, Y: ya2},
		{ID: 1, Phase: ContactUp, X: xb, Y: yb},
		{ID: 0, Phase: ContactUp, X: xa2, Y: ya2},
	}
	if !slices.Equal(contacts, want) {
		t.Fatalf("Protocol A contacts =\n%+v\nwant:\n%+v", contacts, want)
	}
	if !slices.Equal(downs, []bool{true, false}) {
		t.Fatalf("Protocol A Down transitions = %v, want [true false]", downs)
	}
}

func TestMultiTouchProtocolBBtnTouchBeforeSlotZeroAfterChord(t *testing.T) {
	syn := input.Event{Type: input.EvSyn, Code: synReport}
	abs := func(code uint16, v int32) input.Event {
		return input.Event{Type: input.EvAbs, Code: code, Value: v}
	}
	key := func(code uint16, v int32) input.Event {
		return input.Event{Type: input.EvKey, Code: code, Value: v}
	}

	events := []input.Event{
		// Two-finger chord where slot 1 lifts last, leaving active slot == 1 with cached (600, 900).
		abs(absMTSlot, 0), abs(absMTTrackingID, 1), abs(absMTPositionX, 100), abs(absMTPositionY, 200),
		abs(absMTSlot, 1), abs(absMTTrackingID, 2), abs(absMTPositionX, 600), abs(absMTPositionY, 900), key(btnTouch, 1), syn,
		abs(absMTSlot, 0), abs(absMTTrackingID, -1), syn,
		abs(absMTSlot, 1), abs(absMTTrackingID, -1), key(btnTouch, 0), syn,
		// Next single-finger tap emits BTN_TOUCH=1 before switching back to ABS_MT_SLOT 0.
		key(btnTouch, 1), abs(absMTSlot, 0), abs(absMTTrackingID, 3), abs(absMTPositionX, 300), abs(absMTPositionY, 400), syn,
		abs(absMTTrackingID, -1), key(btnTouch, 0), syn,
	}

	s := &Screen{rawW: 800, rawH: 1280}
	var contacts []Contact
	var gestures []Gesture
	s.Contacts.Listen(func(c Contact) { contacts = append(contacts, c) })
	s.Gestures.Listen(func(g Gesture) { gestures = append(gestures, g) })
	read := func() (input.Event, error) {
		if len(events) == 0 {
			return input.Event{}, io.EOF
		}
		e := events[0]
		events = events[1:]
		return e, nil
	}
	_ = s.track(context.Background(), "test", read)

	tx0, ty0 := s.landscape(100, 200)
	tx, ty := s.landscape(300, 400)
	wantGestures := []Gesture{
		{Kind: Tap, X: tx0, Y: ty0},
		{Kind: Tap, X: tx, Y: ty},
	}
	if !slices.Equal(gestures, wantGestures) {
		t.Fatalf("gestures = %+v, want %+v", gestures, wantGestures)
	}
	lastTwo := contacts[len(contacts)-2:]
	wantLast := []Contact{
		{ID: 0, Phase: ContactDown, X: tx, Y: ty},
		{ID: 0, Phase: ContactUp, X: tx, Y: ty},
	}
	if !slices.Equal(lastTwo, wantLast) {
		t.Fatalf("single-finger contacts after chord = %+v, want %+v", lastTwo, wantLast)
	}
}
