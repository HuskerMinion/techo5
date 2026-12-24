package mute

import (
	"errors"
	"slices"
	"testing"
	"time"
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
