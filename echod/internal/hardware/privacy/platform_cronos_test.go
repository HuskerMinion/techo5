//go:build !dot && !spot && !panel

package privacy

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

// On the 2nd gen the button has always acted by the time the press is heard; on the 1st gen only a
// press that releases the latch has, and one with the microphones live is the daemon's to act on.
func TestHardwareActs(t *testing.T) {
	was := layout.Board
	t.Cleanup(func() { layout.Board = was })

	layout.Board = "cronos"
	if !(platform{}).HardwareActs(false) || !(platform{}).HardwareActs(true) {
		t.Error("2nd gen: the button toggles the latch itself, both ways")
	}
	layout.Board = "checkers"
	if (platform{}).HardwareActs(false) {
		t.Error("1st gen, microphones live: the press must be acted on, or it never mutes")
	}
	if !(platform{}).HardwareActs(true) {
		t.Error("1st gen, muted: the button has released the latch; acting would mute again")
	}
}

// onBoard has the test run as board, and puts the board back afterwards.
func onBoard(t *testing.T, board string) {
	t.Helper()
	was := layout.Board
	t.Cleanup(func() { layout.Board = was })
	layout.Board = board
}

// Seeding does nothing where the hardware alone holds the microphones (the 1st gen Show 5, the Show 8).
// It matters that this stays a no-op: unmuting there writes the latch and never touches this flag, so a
// Show that seeded it true would keep handing on silence after the owner unmuted, with the hardware
// saying the microphones are live.
func TestSeedingDoesNothingOnABoardWhoseHardwareCuts(t *testing.T) {
	defer func(cut bool) { softwareCut.Store(cut) }(softwareCut.Load())
	for _, board := range []string{"checkers", "crown"} {
		onBoard(t, board)
		softwareCut.Store(false)
		Seed(true)
		if SoftwareCut() {
			t.Errorf("%s seeded the software cut, which nothing there ever clears", board)
		}
	}
}

// fakeMute is a board's mute of its own.
type fakeMute struct{ software }

// A board's own mute is the one platformMute gives, whatever latch the board might seem to have, and
// only the software mute is seeded from the saved state.
func TestABoardMuteComesFirst(t *testing.T) {
	defer func(m Mute, cut bool) { boardMute = m; softwareCut.Store(cut) }(boardMute, softwareCut.Load())
	onBoard(t, "checkers")

	boardMute = fakeMute{}
	if m, err := platformMute(); err != nil || m != (fakeMute{}) {
		t.Errorf("platformMute() = %v, %v; want the board's", m, err)
	}
	softwareCut.Store(false)
	seedSoftwareCut(true)
	if softwareCut.Load() {
		t.Error("a board mute that is not the software one was seeded")
	}

	boardMute = software{}
	if m, err := platformMute(); err != nil || m != (software{}) {
		t.Errorf("platformMute() = %v, %v; want the software mute", m, err)
	}
	seedSoftwareCut(true)
	if !softwareCut.Load() {
		t.Error("the software mute was not seeded with the saved state")
	}
}

// With no board mute nothing is seeded on a Show whose hardware alone holds the microphones.
func TestNoBoardMuteSeedsNothing(t *testing.T) {
	defer func(m Mute, cut bool) { boardMute = m; softwareCut.Store(cut) }(boardMute, softwareCut.Load())
	onBoard(t, "checkers")
	boardMute = nil
	softwareCut.Store(false)
	seedSoftwareCut(true)
	if softwareCut.Load() {
		t.Error("a Show's software cut was seeded")
	}
}

// cronosFake stands in for the 2nd gen Show 5's latch, and records anything asked of a converter,
// which the Show 5 has no cut on: its software mute is the frames alone (softwareCut, hardware/mic).
type cronosFake struct {
	latched bool
	codec   []bool
}

func newCronosFake(t *testing.T) *cronosFake {
	t.Helper()
	f := &cronosFake{}
	latch, grace := cronosLatch, latchKeyGrace
	cronosLatch = func() (bool, error) { return f.latched, nil }
	latchKeyGrace = 0
	SetCodec(func(cut bool) error { f.codec = append(f.codec, cut); return nil },
		func() (bool, error) { return false, nil })
	softwareCut.Store(false)
	latchLifted.Store(false)
	t.Cleanup(func() {
		cronosLatch, latchKeyGrace = latch, grace
		codec.Store(nil)
		codecRead.Store(nil)
		softwareCut.Store(false)
		latchLifted.Store(false)
	})
	return f
}

// Home Assistant's and the screen's mute on the 2nd gen Show 5 is the software one, as on the 2nd gen
// Show 8: the frames go silent, nothing is asked of a converter or the latch, and it can be lifted again.
func TestCronosSoftwareMuteBothWays(t *testing.T) {
	f := newCronosFake(t)
	m := softLatch{cronosButton}
	if err := m.Set(true); err != nil {
		t.Fatal(err)
	}
	if is, _ := m.Get(); !is || !SoftwareCut() || !m.Saved() || !m.SoftwareMuted() {
		t.Fatal("muting from Home Assistant left the microphones live")
	}
	if f.latched {
		t.Error("muting from Home Assistant set the button's latch")
	}
	if err := m.Set(false); err != nil {
		t.Fatal(err)
	}
	if is, _ := m.Get(); is || SoftwareCut() || m.Saved() {
		t.Fatal("unmuting from Home Assistant left the microphones cut")
	}
	if len(f.codec) != 0 {
		t.Errorf("the Show 5 has no converter cut, but it was asked %v", f.codec)
	}
	if m.LiftedByButton() {
		t.Error("an unmute from Home Assistant was taken for the button's")
	}
}

// The latch is the button's: Home Assistant cannot let it go, the refusal is ErrButtonOnly, and the
// software mute under it stays.
func TestCronosLatchIsTheButtonsAlone(t *testing.T) {
	f := newCronosFake(t)
	m := softLatch{cronosButton}
	f.latched = true
	if is, _ := m.Get(); !is {
		t.Fatal("a set latch read as live")
	}
	if m.Saved() || m.SoftwareMuted() {
		t.Error("the button's latch was taken for a mute asked for in Home Assistant")
	}
	if err := m.Set(false); !errors.Is(err, ErrButtonOnly) {
		t.Fatalf("unmuting the latch alone: %v, want ErrButtonOnly", err)
	}
	_ = m.Set(true)
	if err := m.Set(false); !errors.Is(err, ErrButtonOnly) {
		t.Fatalf("unmuting over the latch: %v, want ErrButtonOnly", err)
	}
	if !SoftwareCut() {
		t.Error("a refused unmute took the software mute off under the latch")
	}
}

// Pressed while only the software mute is on, the button sets the latch and both are on: nothing is
// lifted, and the software mute is still what is saved.
func TestCronosPressOverTheSoftwareMuteSetsBoth(t *testing.T) {
	f := newCronosFake(t)
	m := softLatch{cronosButton}
	_ = m.Set(true)
	moves := 0
	latchFollow(cronosButton, reader([]input.Event{{Type: input.EvSw, Code: swMuteDevice, Value: 1}}, func(int) {
		f.latched = true
	}), func() { moves++ })
	if moves != 1 {
		t.Errorf("handed on %d moves of the latch, want 1", moves)
	}
	if is, _ := m.Get(); !is || !SoftwareCut() || !m.Saved() || !f.latched {
		t.Fatalf("latch %v, software mute %v: want both on", f.latched, SoftwareCut())
	}
	if m.LiftedByButton() {
		t.Error("a press that set the latch was reported as a lift")
	}
}

// Letting the latch go with the button lifts the software mute with it, and says so once.
func TestCronosButtonReleaseLiftsTheSoftwareMute(t *testing.T) {
	f := newCronosFake(t)
	m := softLatch{cronosButton}
	_ = m.Set(true)
	f.latched = true
	latchFollow(cronosButton, reader([]input.Event{
		{Type: input.EvKey, Code: 116, Value: 1}, // the button's own key is on another device; ignored
		{Type: input.EvSw, Code: swMuteDevice, Value: 0},
	}, func(i int) {
		if i == 1 {
			f.latched = false
		}
	}), func() {})
	if is, _ := m.Get(); is || SoftwareCut() {
		t.Fatal("the button let the latch go and the microphones stayed cut")
	}
	if len(f.codec) != 0 {
		t.Errorf("the Show 5 has no converter cut, but it was asked %v", f.codec)
	}
	if !m.LiftedByButton() {
		t.Error("the lift was not reported")
	}
	if m.LiftedByButton() {
		t.Error("the lift was reported twice")
	}
}

// The 2nd gen Show 5's mute is held by the daemon, moved by the button itself, and gives the latch's
// own time to move.
func TestCronosSoftLatchShape(t *testing.T) {
	m := softLatch{cronosButton}
	if !HeldByTheDaemon(m) {
		t.Error("the 2nd gen Show 5's mute was not marked as the daemon's")
	}
	if !m.HardwareActs(false) || !m.HardwareActs(true) {
		t.Error("the 2nd gen Show 5's button moves the latch itself, both ways")
	}
	if m.Lag() != toggleLag {
		t.Errorf("lag %v, want %v", m.Lag(), toggleLag)
	}
}

// platformMute gives the 2nd gen Show 5 the software mute over its latch, whichever kernel it runs, and
// leaves the 1st gen Show 5 and the 1st gen Show 8 on the latch alone.
func TestPlatformMuteByBoard(t *testing.T) {
	defer func(m Mute, s string) { boardMute, state = m, s }(boardMute, state)
	boardMute = nil
	state = filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(state, []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	onBoard(t, "cronos")
	if m, err := platformMute(); err != nil || m != (softLatch{cronosButton}) {
		t.Errorf("cronos: platformMute() = %#v, %v; want the software mute over the latch", m, err)
	}
	for _, board := range []string{"checkers", "crown"} {
		onBoard(t, board)
		if m, err := platformMute(); err != nil || m != (platform{}) {
			t.Errorf("%s: platformMute() = %#v, %v; want the latch alone", board, m, err)
		}
	}
	onBoard(t, "cronos")
	state = filepath.Join(t.TempDir(), "missing")
	if _, err := platformMute(); err == nil {
		t.Error("cronos without gpio-privacy gave a mute")
	}
}

// The 2nd gen Show 5 reads its latch from gpio-privacy's state file, as the latch-only mute did.
func TestCronosLatchReadsTheStateFile(t *testing.T) {
	defer func(s string) { state = s }(state)
	state = filepath.Join(t.TempDir(), "state")
	for _, tc := range []struct {
		file string
		want bool
	}{{"1\n", true}, {"0\n", false}} {
		if err := os.WriteFile(state, []byte(tc.file), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := cronosLatch(); err != nil || got != tc.want {
			t.Errorf("state %q: latched %v, %v; want %v", tc.file, got, err, tc.want)
		}
	}
}

// The 2nd gen Show 5's saved software mute is put in force before capture opens, once, as the 2nd gen
// Show 8's is.
func TestCronosSeedsTheSoftwareMuteOnce(t *testing.T) {
	defer func(m Mute, cut, seeded bool) { boardMute = m; softwareCut.Store(cut); latchSeeded.Store(seeded) }(
		boardMute, softwareCut.Load(), latchSeeded.Load())
	boardMute = nil
	onBoard(t, "cronos")
	softwareCut.Store(false)
	latchSeeded.Store(false)
	Seed(true)
	if !SoftwareCut() {
		t.Fatal("the saved mute was not put in force")
	}
	softwareCut.Store(false) // the button lifted it since
	Seed(true)               // capture restarted with the setting read before the lift was saved
	if SoftwareCut() {
		t.Error("a second seed undid the button's lift")
	}
}

// Where the latch's input device is missing, its state is polled instead, and only moves are handed on.
func TestPollLatchHandsOnMoves(t *testing.T) {
	states := []bool{false, false, true, true, false}
	i := 0
	read := func() (bool, error) {
		if i >= len(states) {
			return states[len(states)-1], nil
		}
		v := states[i]
		i++
		return v, nil
	}
	var stop atomic.Bool
	next := pollLatch(read, stop.Load, time.Millisecond)
	var got []int32
	for len(got) < 2 {
		e, err := next()
		if err != nil {
			t.Fatal(err)
		}
		if e.Type != input.EvSw || e.Code != swMuteDevice {
			t.Fatalf("event %v, want the switch", e)
		}
		got = append(got, e.Value)
	}
	if got[0] != 1 || got[1] != 0 {
		t.Errorf("moves %v, want [1 0]", got)
	}
	stop.Store(true)
	if _, err := next(); err == nil {
		t.Error("a stopped poll kept reading")
	}
}
