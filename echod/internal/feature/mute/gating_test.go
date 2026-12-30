package mute

import (
	"errors"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// gatingTwo is the 1st gen Shows' mute (privacy's gatingMute): a latch any press lets go of, that the
// driver sets only after a long one, and a software mute the daemon lifts on a tap.
type gatingTwo struct {
	latchLine
	tapped bool // the press let the latch go
	under  bool // and a software mute with it
	cover  bool
	reset  bool
	unread bool // the latch can't be read
}

func (g *gatingTwo) Saved() bool                { return g.soft }
func (g *gatingTwo) HardwareActs(was bool) bool { return was && g.tapped }
func (g *gatingTwo) MicsReset() bool            { return g.reset }
func (g *gatingTwo) PutBack() error             { g.soft, g.cover = true, !g.under; return nil }
func (g *gatingTwo) Latched() (bool, error) {
	if g.unread {
		return false, errors.New("no reading")
	}
	return g.latched, nil
}
func (g *gatingTwo) SetLatch() (bool, error) {
	can, err := g.latchLine.SetLatch()
	if g.latched && g.cover {
		g.soft, g.cover = false, false
	}
	return can, err
}
func (g *gatingTwo) Toggle() (bool, error) {
	if g.latched {
		return true, nil
	}
	if g.soft {
		g.soft = false
		return false, nil
	}
	if g.unread || g.setErr != nil {
		g.soft = true
		return true, nil
	}
	g.latched = true
	return true, nil
}

func watchGating(line *gatingTwo, muted bool) (w *watched, saved, byButton *bool) {
	saved, byButton = new(bool), new(bool)
	w = watch(line, muted)
	w.store = func(s bool) { *saved = s }
	w.storeButton = func(b bool) { *byButton = b }
	return w, saved, byButton
}

// Each mute comes back as the kind it was: a mute made with the button isn't given one from Home Assistant
// beside it, and one from Home Assistant doesn't set the latch.
func TestEachMuteComesBackAsItself(t *testing.T) {
	for _, tc := range []struct {
		name            string
		saved, byButton bool
		latched         bool // the latch survived
		soft, latch     bool
	}{
		{"Home Assistant's", true, false, false, true, false},
		{"the button's, after a reboot", false, true, true, false, true},
		{"the button's, after a power cut", false, true, false, false, true},
		{"both, after a power cut", true, true, false, true, true},
		{"none", false, false, false, false, false},
	} {
		line := &gatingTwo{latchLine: latchLine{latched: tc.latched, canSet: true}}
		w, _, _ := watchGating(line, false)
		w.restoreLine(line.latched, config.Microphone{Muted: tc.saved, MutedByButton: tc.byButton})
		if line.soft != tc.soft || line.latched != tc.latch {
			t.Errorf("%s: software mute %v, latch %v; want %v, %v", tc.name, line.soft, line.latched, tc.soft, tc.latch)
		}
	}
}

// A press of half a second or more over a software mute is a tap here, which lifts it, and a mute to the
// driver, which sets the latch a moment later. The switch follows, and it is saved as the button's.
func TestALongTapOverASoftwareMuteIsFollowed(t *testing.T) {
	defer func(f, p time.Duration) { followFor, followPoll = f, p }(followFor, followPoll)
	followFor, followPoll = 200*time.Millisecond, 5*time.Millisecond

	line := &gatingTwo{latchLine: latchLine{soft: true, canSet: true}}
	w, saved, byButton := watchGating(line, true)
	w.Toggle()
	if w.sw.Get() || line.soft {
		t.Fatal("the tap did not lift the software mute")
	}
	w.Mute.mu.Lock() // the driver
	line.latched = true
	w.Mute.mu.Unlock()

	settle(t, func() bool { return w.count() == 2 })
	if !w.sw.Get() || *saved || !*byButton {
		t.Errorf("switch %v, saved %v, by button %v; want muted, by the button alone", w.sw.Get(), *saved, *byButton)
	}
}

// A press whose latch would not set, or could not be read, cuts the microphones in software. It is still saved
// as the button's, so that the next start tries the latch again.
func TestAPressThatFellBackToSoftwareIsStillTheButtons(t *testing.T) {
	for _, unread := range []bool{false, true} {
		line := &gatingTwo{latchLine: latchLine{canSet: true, setErr: errors.New("stuck")}, unread: unread}
		w, saved, byButton := watchGating(line, false)
		w.announce = func(muted, _ bool) { w.save(muted) }
		w.Toggle()
		if !w.sw.Get() || !line.soft || !*saved || !*byButton {
			t.Fatalf("latch unreadable %v: switch %v, software %v, saved %v, by button %v; want all true",
				unread, w.sw.Get(), line.soft, *saved, *byButton)
		}

		next := &gatingTwo{latchLine: latchLine{canSet: true}}
		n, _, _ := watchGating(next, false)
		n.restoreLine(false, config.Microphone{Muted: *saved, MutedByButton: *byButton})
		if !next.latched {
			t.Errorf("latch unreadable %v: the next start did not set the latch", unread)
		}

		line.unread = false
		w.Set(false)
		if w.sw.Get() || *saved || *byButton {
			t.Errorf("unmuted: switch %v, saved %v, by button %v; want all false", w.sw.Get(), *saved, *byButton)
		}
	}
}

// settle waits for done, and for the watch to end so that it isn't left to the next test.
func settle(t *testing.T, done func() bool) {
	t.Helper()
	for until := time.Now().Add(5 * time.Second); !done() || following.Load(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("the watch did not get there")
		}
	}
}

// A ring stopped with the button leaves the mutes as they were, and says nothing.
func TestARingLeavesTheGatingMutes(t *testing.T) {
	for _, under := range []bool{false, true} {
		line := &gatingTwo{latchLine: latchLine{canSet: true}, tapped: true, under: under} // the press let go
		w, saved, byButton := watchGating(line, true)
		w.keep()
		if !line.latched || line.soft != under || !w.sw.Get() || *saved != under || !*byButton {
			t.Errorf("software mute under it %v: software %v, latch %v, saved %v, by button %v", under, line.soft, line.latched, *saved, *byButton)
		}
		if w.count() != 0 {
			t.Errorf("published %d times, want nothing", w.count())
		}
	}
}

// A press of half a second or more that stops a ring is still a mute to the driver, which is followed.
func TestALongTapAtARingIsFollowed(t *testing.T) {
	defer func(f, p time.Duration) { followFor, followPoll = f, p }(followFor, followPoll)
	followFor, followPoll = 200*time.Millisecond, 5*time.Millisecond
	for _, soft := range []bool{false, true} {
		line := &gatingTwo{latchLine: latchLine{soft: soft, canSet: true}}
		w, saved, byButton := watchGating(line, soft)
		w.keep()
		w.Mute.mu.Lock() // the driver
		line.latched = true
		w.Mute.mu.Unlock()
		settle(t, func() bool { w.Mute.mu.Lock(); defer w.Mute.mu.Unlock(); return *byButton })
		if !w.sw.Get() || *saved != soft {
			t.Errorf("software mute %v: switch %v, saved %v", soft, w.sw.Get(), *saved)
		}
	}
}

// The microphones are opened again only after a mute that took their chip down.
func TestOnlyTheLatchReopensTheMicrophones(t *testing.T) {
	defer func(f func()) { reopenMics = f }(reopenMics)
	n := 0
	reopenMics = func() { n++ }
	line := &gatingTwo{}
	m := &Mute{line: line}
	m.rewire()
	if n != 0 {
		t.Error("reopened after a software mute")
	}
	line.reset = true
	m.rewire()
	m.line = &fakeLine{}
	m.rewire()
	if n != 2 {
		t.Errorf("reopened %d times, want 2: after the latch, and on a line that can't tell", n)
	}
}
