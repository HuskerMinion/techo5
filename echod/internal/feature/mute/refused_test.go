package mute

import (
	"errors"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
)

// latchedLine is a Show whose button holds the latch: an unmute from Home Assistant or the screen is
// refused as the button's alone.
type latchedLine struct{ fakeLine }

func (l *latchedLine) Set(muted bool) error {
	if !muted {
		return privacy.ErrButtonOnly
	}
	return l.fakeLine.Set(muted)
}

// An unmute the button alone can give is refused, and the switch is published back as muted at once,
// quietly (nothing saved, no chime), rather than left to Home Assistant to take back its own optimistic
// flip of the switch.
func TestARefusedUnmutePublishesTheStateBack(t *testing.T) {
	line := &latchedLine{fakeLine{muted: true, acts: true}}
	w := watch(line, true)
	var asked []bool
	w.announce = func(muted, a bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.published = append(w.published, muted)
		asked = append(asked, a)
	}

	w.Set(false)

	if w.count() != 1 || !w.published[0] || !w.sw.Get() {
		t.Fatalf("published %v, switch %v: want muted, published back once", w.published, w.sw.Get())
	}
	if asked[0] {
		t.Error("a refusal was announced as a change somebody asked for")
	}
}

// Any other failure publishes nothing, as before: there is nothing new to say.
func TestAFailedSetOtherwisePublishesNothing(t *testing.T) {
	line := &failingLine{fakeLine{muted: true}}
	w := watch(line, true)
	w.Set(false)
	if w.count() != 0 {
		t.Fatalf("published %v after a failure that was not a refusal", w.published)
	}
}

type failingLine struct{ fakeLine }

func (l *failingLine) Set(bool) error { return errors.New("the line cannot be reached") }
