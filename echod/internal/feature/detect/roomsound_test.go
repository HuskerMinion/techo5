package detect

import (
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// With Room sound on and the device silent, each wake word is judged against its own threshold for
// room sound. The device's own playback keeps the playing threshold, and no other word moves at all.
func TestRoomSoundJudgesTheWakeWordsAtTheirRoomThreshold(t *testing.T) {
	base := func(slot int) float64 {
		if isCommandSlot(slot) {
			return 0.9
		}
		return 0.85
	}
	playing := func(slot int) float64 {
		if slot == 1 {
			return 0.77
		}
		return 0.72
	}
	roomAt := func(slot int) float64 {
		if slot == 1 {
			return 0.97
		}
		return 0.92
	}
	const stop = 0.7
	judged := func(slot int, canceling, room bool) float64 {
		return thresholdWithRoom(slot, base, stop, canceling, room, playing, roomAt)
	}

	for _, tc := range []struct {
		slot            int
		canceling, room bool
		want            float64
	}{
		{0, false, false, 0.85},
		{0, false, true, 0.92},
		{1, false, true, 0.97},
		{0, true, false, 0.72},
		{0, true, true, 0.72},
		{1, true, true, 0.77},
	} {
		if got := judged(tc.slot, tc.canceling, tc.room); got != tc.want {
			t.Errorf("slot %d canceling=%v room=%v: judged at %v, want %v", tc.slot, tc.canceling, tc.room, got, tc.want)
		}
	}

	for _, slot := range []int{StopSlot, HangupSlot, CommandSlot, wakeword.Slots} {
		for _, canceling := range []bool{false, true} {
			want := thresholdWithPlayback(slot, base, stop, canceling, playing)
			for _, room := range []bool{false, true} {
				if got := judged(slot, canceling, room); got != want {
					t.Errorf("slot %d canceling=%v room=%v: judged at %v, want %v as without Room sound",
						slot, canceling, room, got, want)
				}
			}
		}
	}
}

// Turning Room sound on changes nothing until its threshold is set: until then it is the normal one.
func TestRoomSoundDoesNothingUntilItsThresholdIsSet(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	judged := func(slot int, room bool) float64 {
		return thresholdWithRoom(slot, wakeword.Threshold, config.DefaultStopThreshold, false, room,
			wakeword.PlayingThreshold, wakeword.RoomThreshold)
	}
	for _, slot := range []int{0, 1} {
		if got, want := judged(slot, true), wakeword.Threshold(slot); got != want {
			t.Errorf("slot %d, never set: judged at %v with Room sound on, want the normal %v", slot, got, want)
		}
	}

	quiet, playing := wakeword.Threshold(0), wakeword.PlayingThreshold(0)
	if err := config.Set().Wake(0).RoomThreshold(0.93); err != nil {
		t.Fatal(err)
	}
	if got := judged(0, true); got != 0.93 {
		t.Errorf("set to 0.93: judged at %v with Room sound on", got)
	}
	if got := judged(0, false); got != quiet {
		t.Errorf("set to 0.93: judged at %v with Room sound off, want %v", got, quiet)
	}
	if got := wakeword.PlayingThreshold(0); got != playing {
		t.Errorf("setting it moved the playing threshold from %v to %v", playing, got)
	}
	if got, want := judged(1, true), wakeword.Threshold(1); got != want {
		t.Errorf("the first wake word's value reached the second: %v, want %v", got, want)
	}
}

// roomSoundNow is a Room sound whose turning off is published at once, and told whether anything is
// connected by home.
func roomSoundNow(home *bool) *roomSound {
	r := newRoomSound()
	r.connected = func() bool { return *home }
	r.later = func(f func()) { f() }
	return r
}

// Room sound holds only while something is connected. Found on with nobody there, it turns itself off
// and stays off when Home Assistant is back, which then says again what is playing. A fresh one, which
// is what a start makes, is off.
func TestRoomSoundEndsWhenHomeAssistantGoes(t *testing.T) {
	home := true
	r := roomSoundNow(&home)
	if r.inForce() || r.sw.Get() {
		t.Fatalf("at a start: in force %v, switch %v, want off", r.inForce(), r.sw.Get())
	}
	if got := r.entities(); len(got) != 1 || r.sw.ObjectID != "room_sound" {
		t.Errorf("entities %v, want the Room sound switch", got)
	}
	var none *roomSound
	if none.entities() != nil {
		t.Error("a Detect without Room sound lists an entity for it")
	}

	r.sw.OnCommand(true)
	if !r.inForce() || !r.sw.Get() {
		t.Fatalf("turned on with Home Assistant connected: in force %v, switch %v", r.inForce(), r.sw.Get())
	}

	home = false
	if r.inForce() {
		t.Fatal("still in force with Home Assistant gone")
	}
	if r.sw.Get() {
		t.Error("the switch still reads on with Home Assistant gone")
	}

	home = true
	if r.inForce() || r.sw.Get() {
		t.Errorf("back on by itself when Home Assistant returned: in force %v, switch %v", r.inForce(), r.sw.Get())
	}

	r.sw.OnCommand(true)
	r.sw.OnCommand(false)
	if r.inForce() || r.sw.Get() {
		t.Errorf("turned off: in force %v, switch %v", r.inForce(), r.sw.Get())
	}
}

// The engine asks with its lock held, so the question itself only drops the flag: the switch is
// published afterwards, on a goroutine of its own. A command that arrives before that has run stands.
func TestRoomSoundTurnsOffAwayFromTheAudioPath(t *testing.T) {
	home := true
	r := roomSoundNow(&home)
	var after []func()
	r.later = func(f func()) { after = append(after, f) }

	r.sw.OnCommand(true)
	home = false
	if r.inForce() || r.inForce() {
		t.Fatal("still in force with Home Assistant gone")
	}
	if len(after) != 1 {
		t.Fatalf("%d things left for later, want the one publish", len(after))
	}
	if !r.sw.Get() {
		t.Fatal("the switch was published from the question itself")
	}
	after[0]()
	if r.sw.Get() {
		t.Error("the switch still reads on after the publish")
	}

	// Home Assistant is back and says on before the publish of the next lapse has run.
	home = true
	r.sw.OnCommand(true)
	home = false
	if r.inForce() {
		t.Fatal("still in force with Home Assistant gone again")
	}
	home = true
	r.sw.OnCommand(true)
	after[1]()
	if !r.inForce() || !r.sw.Get() {
		t.Errorf("a late publish undid the command: in force %v, switch %v, want on", r.inForce(), r.sw.Get())
	}
}

// Commands on one goroutine and the engine asking on another, with the connection coming and going:
// when both are done the switch reads what is in force.
func TestRoomSoundSwitchAndFlagAgreeAfterCrossing(t *testing.T) {
	var home atomic.Bool
	r := newRoomSound()
	r.connected = home.Load
	var late sync.WaitGroup
	r.later = func(f func()) { late.Go(f) }

	var both sync.WaitGroup
	both.Go(func() {
		for i := range 2000 {
			home.Store(i%3 != 0)
			r.set(i%2 == 0)
		}
	})
	both.Go(func() {
		for range 2000 {
			r.inForce()
		}
	})
	both.Wait()
	late.Wait()
	home.Store(true)
	if r.inForce() != r.sw.Get() {
		t.Errorf("in force %v, switch reads %v", r.inForce(), r.sw.Get())
	}
}

// An automation says "on" again at every change of the media player it follows. Only a change is logged.
func TestRoomSoundSaidAgainIsNotLoggedAgain(t *testing.T) {
	buf := logged(t)
	home := true
	r := roomSoundNow(&home)
	for range 3 {
		r.sw.OnCommand(true)
	}
	r.sw.OnCommand(false)
	r.sw.OnCommand(false)
	if got := strings.Count(buf.String(), `msg="room sound"`); got != 2 {
		t.Errorf("%d lines for on, on, on, off, off, want 2:\n%s", got, buf.String())
	}
}

// What the engine is given asks Room sound: on, a silent device's wake word is judged against its
// threshold for room sound, and with the canceller's allowance against the playing one as before.
func TestTheEngineIsGivenTheRoomCutoff(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).RoomThreshold(0.93); err != nil {
		t.Fatal(err)
	}
	home, canceling := true, false
	r := roomSoundNow(&home)
	cutoff := cutoffWith(wakeword.Threshold, func(int) bool { return canceling }, r)

	quiet := wakeword.Threshold(0)
	if got := cutoff(0); got != quiet {
		t.Fatalf("Room sound off: judged at %v, want %v", got, quiet)
	}
	r.sw.OnCommand(true)
	if got := cutoff(0); got != 0.93 {
		t.Errorf("Room sound on: judged at %v, want 0.93", got)
	}
	canceling = true
	if got, want := cutoff(0), wakeword.PlayingThreshold(0); got != want {
		t.Errorf("Room sound on, the canceller running: judged at %v, want the playing %v", got, want)
	}
	canceling = false
	if got, want := cutoff(StopSlot), config.Get().Wake.Stop.Threshold; got != want {
		t.Errorf("the stop word with Room sound on: judged at %v, want %v", got, want)
	}
	home = false
	if got := cutoff(0); got != quiet {
		t.Errorf("Room sound on, Home Assistant gone: judged at %v, want %v", got, quiet)
	}
}

// The scores view's note is about the speaker. A threshold for room sound set under the normal one is
// lower on a silent device, and gets no note; the speaker's allowance still gets it.
func TestTheScoresNoteIsNotForRoomSound(t *testing.T) {
	e, d := scoresRig(t)
	room, canceling := true, false
	e.Threshold = func(slot int) float64 {
		return thresholdWithRoom(slot, d.base, 0.7, canceling, room,
			func(int) float64 { return 0.8 }, func(int) float64 { return 0.6 })
	}
	d.slack = func(int) bool { return canceling }

	row := rowOf(t, d.Scores(0, 0, false))
	if row.Threshold != 0.9 || row.Cutoff != 0.6 || row.Slack {
		t.Errorf("Room sound on, silent: %+v, want 0.9 judged at 0.6 with no note", row)
	}
	canceling = true
	row = rowOf(t, d.Scores(0, 0, false))
	if row.Cutoff != 0.8 || !row.Slack {
		t.Errorf("the speaker playing: %+v, want judged at 0.8 with the note", row)
	}
}

// The wake line and the near miss line say the cutoff the word was judged against, so the log shows
// the threshold for room sound when that is the one in force.
func TestTheWakeLineSaysTheRoomCutoff(t *testing.T) {
	fb := &fakeBackend{scores: map[string]float64{}}
	wasBuild := build
	build = func(wake.Kind) (backend, error) { return fb, nil }
	t.Cleanup(func() { build = wasBuild })

	e := New(2, mic.New())
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Use(0, wake.Model{ID: "okay_nabu", Phrase: "okay nabu", Kind: wake.KindMicroWakeWord}); err != nil {
		t.Fatal(err)
	}
	room := true
	e.Threshold = func(slot int) float64 {
		return thresholdWithRoom(slot, func(int) float64 { return 0.85 }, 0.7, false, room,
			func(int) float64 { return 0.75 }, func(int) float64 { return 0.93 })
	}

	// Over the normal threshold and under the one for room sound: not a wake.
	frame := make([]int16, mic.FrameSamples)
	fb.scores["okay_nabu"] = 0.90
	e.score(frame, e.source)
	if p, c := e.Detection(0); p != 0 || c != 0 {
		t.Fatalf("0.90 against 0.93: got a detection (%v, %v)", p, c)
	}

	fb.scores["okay_nabu"] = 0.95
	e.score(frame, e.source)
	if p, c := e.Detection(0); p != 0.95 || c != 0.93 {
		t.Fatalf("0.95 against 0.93: got (%v, %v), want (0.95, 0.93)", p, c)
	}
}
