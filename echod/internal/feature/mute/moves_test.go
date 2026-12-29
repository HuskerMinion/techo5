package mute

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// buttonOnlyLine is a line whose latch only the button lets go of.
type buttonOnlyLine struct{ fakeLine }

func (l *buttonOnlyLine) Set(muted bool) error {
	if !muted && l.muted {
		return errors.New("only the button")
	}
	return l.fakeLine.Set(muted)
}

func watchMoves(muted bool) (*watched, *buttonOnlyLine) {
	line := &buttonOnlyLine{fakeLine{muted: muted, acts: true}}
	w := watch(line, muted)
	w.moves = true
	return w, line
}

func (w *watched) heard() []bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.published)
}

func TestAPressIsPublishedOnceAsTheLatchMoves(t *testing.T) {
	w, line := watchMoves(false)
	w.press(true)
	line.set(true)
	w.moved()
	if got := w.heard(); !slices.Equal(got, []bool{true}) {
		t.Fatalf("with the button still down: published %v, want the mute", got)
	}
	w.press(false)
	w.Toggle()
	if got := w.heard(); len(got) != 1 {
		t.Errorf("after the tap: published %v, want nothing more", got)
	}
	if line.toggled() != 0 {
		t.Error("the tap moved the latch")
	}
}

func TestATapWithoutAMoveIsNotPublished(t *testing.T) {
	w, _ := watchMoves(true)
	w.Toggle()
	if got := w.heard(); len(got) != 0 {
		t.Errorf("published %v, want nothing", got)
	}
}

// After a hold for Wi-Fi setup, a muted device is muted again, and a live one stays muted without a second
// sound, because only the button lets the latch go.
func TestAHoldForSomethingElseAfterThePressWasPublished(t *testing.T) {
	was := keepHoldFor
	keepHoldFor = time.Second
	t.Cleanup(func() { keepHoldFor = was })

	for _, test := range []struct {
		name  string
		muted bool
		want  []bool
	}{
		{"muted before", true, []bool{false, true}},
		{"live before", false, []bool{true}},
	} {
		w, line := watchMoves(test.muted)
		w.press(true)
		line.set(!test.muted)
		w.moved()
		w.KeepThroughHold("a test")
		w.press(false)

		deadline := time.Now().Add(2 * time.Second)
		for len(w.heard()) < len(test.want) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(2 * followPoll)
		if got := w.heard(); !slices.Equal(got, test.want) {
			t.Errorf("%s: published %v, want %v", test.name, got, test.want)
		}
		if !w.sw.Get() {
			t.Errorf("%s: the switch says live", test.name)
		}
	}
}

// A move published for one press is not taken for the next one's: a ring that starts right after a mute is
// silenced without lifting the mute.
func TestAPressOnARingRightAfterAnotherTap(t *testing.T) {
	for _, test := range []struct {
		name  string
		first func(w *watched, line *buttonOnlyLine) // the press before, which leaves the microphones muted
	}{
		{"after a tap whose move was published", func(w *watched, line *buttonOnlyLine) {
			line.set(true)
			w.moved()
			w.press(false)
			w.Toggle()
		}},
		{"after a tap that published the move itself", func(w *watched, line *buttonOnlyLine) {
			line.set(true)
			w.press(false)
			w.Toggle()
		}},
		{"after a tap that went to a ring, on live microphones", func(w *watched, line *buttonOnlyLine) {
			line.set(true)
			w.press(false)
			w.keep()
		}},
	} {
		w, line := watchMoves(false)
		w.press(true)
		test.first(w, line)
		if !w.sw.Get() {
			t.Fatalf("%s: the switch says live before the second press", test.name)
		}

		// The ring has the second press, so moved leaves the latch's move to keep.
		w.press(true)
		line.set(false)
		w.press(false)
		w.keep()
		if is, _ := line.Get(); !is || !w.sw.Get() {
			t.Errorf("%s: line muted=%v, switch %v after the ring, want both muted", test.name, is, w.sw.Get())
		}
	}
}

// kept is the saved mute.
type kept struct{ muted, byButton bool }

// watchLatch is a device with a software mute beside a latch that reports its moves, started with what k
// says was saved. latched is where the latch is as it starts. What is published by a press is saved in k.
func watchLatch(k *kept, latched bool) (*watched, *latchLine) {
	line := &latchLine{canSet: true, latched: latched}
	line.acts = true
	w := watch(line, false)
	w.moves = true
	w.store = func(muted bool) { k.muted = muted }
	w.storeButton = func(byButton bool) { k.byButton = byButton }
	heard := w.announce
	w.announce = func(muted, asked bool) {
		heard(muted, asked)
		if asked {
			w.save(muted)
		}
	}
	was, _ := line.Get()
	w.sw.Set(w.restoreLine(was, config.Microphone{Muted: k.muted, MutedByButton: k.byButton}))
	return w, line
}

// tapLatch is the button going down: the hardware flips the latch, and its release lifts the software mute.
func (w *watched) tapLatch(line *latchLine) {
	w.press(true)
	w.Mute.mu.Lock()
	defer w.Mute.mu.Unlock()
	if line.latched = !line.latched; !line.latched {
		line.soft = false
	}
}

// A press over a software mute reads no differently, but it is heard once and saved as the button's,
// whichever of the tap and the latch's move comes first.
func TestAPressOverASoftwareMuteIsHeardAndSavedAsTheButtons(t *testing.T) {
	for _, tapFirst := range []bool{false, true} {
		k := kept{muted: true}
		w, line := watchLatch(&k, false)
		w.tapLatch(line)
		if tapFirst {
			w.press(false)
			w.Toggle()
			w.moved()
		} else {
			w.moved()
			w.press(false)
			w.Toggle()
		}
		if got := w.heard(); !slices.Equal(got, []bool{true}) || k != (kept{true, true}) {
			t.Errorf("tap first %v: published %v, saved %+v", tapFirst, got, k)
		}
	}
}

func TestAPressOnLiveMicrophonesIsHeardOnce(t *testing.T) {
	var k kept
	w, line := watchLatch(&k, false)
	w.tapLatch(line)
	w.press(false)
	w.Toggle()
	w.moved()
	if got := w.heard(); !slices.Equal(got, []bool{true}) || k != (kept{true, true}) {
		t.Errorf("published %v, saved %+v", got, k)
	}
}

// A press that went to a ring or a hold lets go of the latch, which is put back, and Home Assistant still
// can't unmute it, whether or not the move was published first.
func TestAButtonMuteStaysTheButtonsThroughAPressForSomethingElse(t *testing.T) {
	was := keepHoldFor
	keepHoldFor = time.Second
	t.Cleanup(func() { keepHoldFor = was })

	for _, test := range []struct {
		name            string
		published, hold bool
	}{
		{"a ring", false, false},
		{"a ring that began after the button went down", true, false},
		{"a hold for Wi-Fi setup", true, true},
	} {
		k := kept{true, true}
		w, line := watchLatch(&k, true)
		w.tapLatch(line)
		if test.published {
			w.moved()
		}
		if test.hold {
			w.KeepThroughHold("a test")
			w.press(false)
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				w.Mute.mu.Lock()
				done := line.latched
				w.Mute.mu.Unlock()
				if done {
					break
				}
			}
		} else {
			w.press(false)
			w.keep()
		}
		published := len(w.heard())
		w.moved() // the latch's own report of being put back
		if got := w.heard(); len(got) != published {
			t.Errorf("%s: putting the latch back was published: %v", test.name, got)
		}
		w.Set(false)
		w.Mute.mu.Lock()
		if !line.latched || !w.sw.Get() || k != (kept{true, true}) {
			t.Errorf("%s: latch %v, switch %v, saved %+v", test.name, line.latched, w.sw.Get(), k)
		}
		w.Mute.mu.Unlock()
	}
}

// A press that stops a ring sets the latch over a software mute, and that is saved.
func TestAPressOnARingOverASoftwareMuteIsSavedAsTheButtons(t *testing.T) {
	k := kept{muted: true}
	w, line := watchLatch(&k, false)
	w.tapLatch(line)
	w.press(false)
	w.keep()
	if !line.latched || k != (kept{true, true}) {
		t.Errorf("latch %v, saved %+v", line.latched, k)
	}
}

// A button mute saved by a version that didn't say who muted is the button's from the first start, so a
// power cut later doesn't weaken it.
func TestAButtonMuteFromAnOlderVersionStaysTheButtons(t *testing.T) {
	k := kept{muted: true}
	watchLatch(&k, true)
	if k != (kept{true, true}) {
		t.Fatalf("saved %+v after the update", k)
	}
	w, line := watchLatch(&k, false) // the power cut took the latch
	w.Set(false)
	if !line.latched || !w.sw.Get() {
		t.Errorf("latch %v, switch %v: Home Assistant undid the button's mute", line.latched, w.sw.Get())
	}
}

// A mute from Home Assistant comes back as one, and Home Assistant can take it off.
func TestASoftwareMuteComesBackAsOne(t *testing.T) {
	k := kept{muted: true}
	w, line := watchLatch(&k, false)
	if !line.soft || line.latched {
		t.Fatalf("software mute %v, latch %v", line.soft, line.latched)
	}
	w.Set(false)
	if line.soft || w.sw.Get() || k != (kept{}) {
		t.Errorf("software mute %v, switch %v, saved %+v", line.soft, w.sw.Get(), k)
	}
}

// The latch is off but the software mute's lift hasn't come yet: the latch is put back all the same.
func TestALateLiftDoesNotWeakenAButtonMute(t *testing.T) {
	k := kept{true, true}
	w, line := watchLatch(&k, true)
	w.press(true)
	line.latched = false
	w.press(false)
	w.keep()
	if !line.latched || k != (kept{true, true}) {
		t.Errorf("latch %v, saved %+v", line.latched, k)
	}
}

// Where the latch will not set again the microphones are cut in software, still saved as the button's, and
// the next press that sets it is heard.
func TestALatchThatWillNotSetAfterARing(t *testing.T) {
	k := kept{true, true}
	w, line := watchLatch(&k, true)
	line.setErr = errors.New("latch did not set")
	w.tapLatch(line)
	w.press(false)
	w.keep()
	if !line.soft || line.latched || k != (kept{true, true}) {
		t.Fatalf("software mute %v, latch %v, saved %+v", line.soft, line.latched, k)
	}
	w.tapLatch(line)
	w.moved()
	if got := w.heard(); !slices.Equal(got, []bool{true}) {
		t.Errorf("published %v, want the press", got)
	}
}

// The latch put back at the start reports its move, which is no press.
func TestALatchPutBackAtTheStartIsNotHeard(t *testing.T) {
	for _, k := range []kept{{true, true}, {false, true}} { // the second as an older version saved it
		w, line := watchLatch(&k, false)
		w.moved()
		if !line.latched || !w.sw.Get() || len(w.heard()) != 0 {
			t.Errorf("latch %v, switch %v, published %v", line.latched, w.sw.Get(), w.heard())
		}
	}
}

// A move reported after its tap was dealt with doesn't count as the next press's.
func TestAMoveReportedAfterItsTap(t *testing.T) {
	k := kept{true, true}
	w, line := watchLatch(&k, true)
	w.press(true)
	w.press(false)
	w.Toggle()
	line.latched, line.soft = false, false
	w.moved() // live
	w.tapLatch(line)
	w.press(false)
	if w.beforePress() {
		t.Error("the microphones were live before the second press")
	}
}

// A hold at a ring sets the latch over a software mute with no tap to follow.
func TestAHoldAtARingOverASoftwareMuteIsSavedAsTheButtons(t *testing.T) {
	k := kept{muted: true}
	w, line := watchLatch(&k, false)
	w.tapLatch(line)
	w.press(false)
	w.looks(look{}, 3)
	if k != (kept{true, true}) {
		t.Errorf("saved %+v", k)
	}
}

// The latch's release can be heard before the button going down, and the hold that follows still puts it back.
func TestAMoveReportedBeforeItsPress(t *testing.T) {
	was := keepHoldFor
	keepHoldFor = time.Second
	t.Cleanup(func() { keepHoldFor = was })

	k := kept{true, true}
	w, line := watchLatch(&k, true)
	w.releaseThenHold(t, line, &k)
}

// releaseThenHold is a hold for something else on a latch that is on, whose release is heard before the button
// going down. The mute has to be the button's again after it.
func (w *watched) releaseThenHold(t *testing.T, line *latchLine, k *kept) {
	t.Helper()
	w.Mute.mu.Lock()
	line.latched, line.soft = false, false
	w.Mute.mu.Unlock()
	w.moved()
	w.press(true)
	w.KeepThroughHold("a test")
	w.press(false)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		w.Mute.mu.Lock()
		done := line.latched
		w.Mute.mu.Unlock()
		if done {
			break
		}
	}
	w.Mute.mu.Lock()
	defer w.Mute.mu.Unlock()
	if !line.latched || !w.sw.Get() || *k != (kept{true, true}) {
		t.Errorf("latch %v, switch %v, saved %+v", line.latched, w.sw.Get(), *k)
	}
}

// A tap that sets the latch, over a software mute or on live microphones, and right after it a hold whose
// release is heard before its press.
func TestAMoveReportedBeforeItsPressRightAfterATap(t *testing.T) {
	was := keepHoldFor
	keepHoldFor = time.Second
	t.Cleanup(func() { keepHoldFor = was })

	for _, soft := range []bool{true, false} {
		k := kept{muted: soft}
		w, line := watchLatch(&k, false)
		w.tapLatch(line)
		w.moved()
		w.press(false)
		w.Toggle()
		w.releaseThenHold(t, line, &k)
	}
}

// Where software can't set the latch, a button mute comes back from a power cut as a software one, and the next
// press over it is heard.
func TestAPressAfterAPowerCutWhereTheLatchCannotBeSet(t *testing.T) {
	line := &latchLine{}
	line.acts = true
	w := watch(line, false)
	w.moves = true
	w.store, w.storeButton = func(bool) {}, func(bool) {}
	w.sw.Set(w.restoreLine(false, config.Microphone{Muted: true, MutedByButton: true}))
	if !line.soft || line.latched {
		t.Fatalf("software mute %v, latch %v", line.soft, line.latched)
	}
	w.tapLatch(line)
	w.moved()
	if got := w.heard(); !slices.Equal(got, []bool{true}) {
		t.Errorf("published %v, want the press", got)
	}
}

// The release was published before the latch would not set again: the software mute that stands in for it is
// still saved as the button's, until the microphones are live.
func TestALatchThatWillNotSetAfterItsReleaseWasPublished(t *testing.T) {
	k := kept{true, true}
	w, line := watchLatch(&k, true)
	line.setErr = errors.New("latch did not set")
	w.tapLatch(line)
	w.moved()
	w.press(false)
	w.keep()
	if !line.soft || line.latched || !w.sw.Get() || k != (kept{true, true}) {
		t.Fatalf("software mute %v, latch %v, switch %v, saved %+v", line.soft, line.latched, w.sw.Get(), k)
	}
	w.Set(false)
	if k != (kept{}) {
		t.Fatalf("saved %+v once live", k)
	}
	w.Set(true)
	if k != (kept{muted: true}) {
		t.Errorf("saved %+v after a mute from Home Assistant", k)
	}
}

// The latch would not set at the start either: the press that sets it later is heard.
func TestALatchThatWillNotSetAtTheStart(t *testing.T) {
	line := &latchLine{canSet: true, setErr: errors.New("latch did not set")}
	line.acts = true
	w := watch(line, false)
	w.moves = true
	w.store, w.storeButton = func(bool) {}, func(bool) {}
	w.sw.Set(w.restoreLine(false, config.Microphone{Muted: true, MutedByButton: true}))
	w.tapLatch(line)
	w.moved()
	if got := w.heard(); !slices.Equal(got, []bool{true}) {
		t.Errorf("published %v, want the press", got)
	}
}
