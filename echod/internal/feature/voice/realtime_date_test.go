package voice

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/tzrule"
)

// A session kept open for a follow-up across local midnight (#1089) has the new date told to the model
// with that follow-up's end of speech, once; a follow-up on the same day is told nothing new.
func TestARealtimeSessionAcrossMidnightIsToldTheNewDate(t *testing.T) {
	ny, err := time.LoadLocationFromTZData("Local", tzrule.TZif("EST5EDT,M3.2.0,M11.1.0"))
	if err != nil {
		t.Fatal(err)
	}
	g := newRTRig(t)
	var clock sync.Mutex
	now := time.Date(2026, 12, 18, 23, 58, 0, 0, ny)
	setNow := func(at time.Time) { clock.Lock(); now = at; clock.Unlock() }
	g.r.now = func() time.Time { clock.Lock(); defer clock.Unlock(); return now }

	_ = g.r.Start("")
	s := g.waitDial(t)
	waitUntilT(t, func() bool { g.r.mu.Lock(); defer g.r.mu.Unlock(); return g.r.turn != nil })
	_ = g.r.End()

	// Same day: nothing about the date is added.
	setNow(time.Date(2026, 12, 18, 23, 59, 0, 0, ny))
	if err := g.r.resume(g.r.generation()); err != nil {
		t.Fatal(err)
	}
	_ = g.r.End()
	if _, notes, _ := s.snapshot(); len(notes) != 0 {
		t.Fatalf("a follow-up on the same day was told %q", notes)
	}

	// Past midnight: the new date goes to the model before the follow-up's answer.
	setNow(time.Date(2026, 12, 19, 0, 1, 0, 0, ny))
	if err := g.r.resume(g.r.generation()); err != nil {
		t.Fatal(err)
	}
	_ = g.r.End()
	_, notes, _ := s.snapshot()
	if len(notes) != 1 || !strings.Contains(notes[0], "Today is Saturday, December 19, 2026") ||
		!strings.Contains(notes[0], "UTC-05:00 (EST)") || !strings.Contains(notes[0], "yesterday was Friday, December 18, 2026") {
		t.Fatalf("after midnight the model was told %q", notes)
	}

	// Once: the next follow-up that day is told nothing more.
	if err := g.r.resume(g.r.generation()); err != nil {
		t.Fatal(err)
	}
	_ = g.r.End()
	if _, notes, _ := s.snapshot(); len(notes) != 1 {
		t.Fatalf("the new date was told again: %q", notes)
	}
}

// A note the provider had no open turn for is not lost: the date stays untold and is sent with the next
// end of speech that can take it.
func TestAHeldDateNoteIsTriedAgain(t *testing.T) {
	ny, err := time.LoadLocationFromTZData("Local", tzrule.TZif("EST5EDT,M3.2.0,M11.1.0"))
	if err != nil {
		t.Fatal(err)
	}
	g := newRTRig(t)
	now := time.Date(2026, 12, 18, 23, 58, 0, 0, ny)
	var clock sync.Mutex
	g.r.now = func() time.Time { clock.Lock(); defer clock.Unlock(); return now }

	_ = g.r.Start("")
	s := g.waitDial(t)
	waitUntilT(t, func() bool { g.r.mu.Lock(); defer g.r.mu.Unlock(); return g.r.turn != nil })
	_ = g.r.End()

	clock.Lock()
	now = time.Date(2026, 12, 19, 0, 1, 0, 0, ny)
	clock.Unlock()
	s.mu.Lock()
	s.hold = true
	s.mu.Unlock()
	if err := g.r.resume(g.r.generation()); err != nil {
		t.Fatal(err)
	}
	_ = g.r.End()
	if _, notes, _ := s.snapshot(); len(notes) != 0 {
		t.Fatalf("a held note was counted as sent: %q", notes)
	}

	s.mu.Lock()
	s.hold = false
	s.mu.Unlock()
	if err := g.r.resume(g.r.generation()); err != nil {
		t.Fatal(err)
	}
	_ = g.r.End()
	if _, notes, _ := s.snapshot(); len(notes) != 1 || !strings.Contains(notes[0], "Today is Saturday, December 19, 2026") {
		t.Fatalf("the held date was not told later: %q", notes)
	}
}
