//go:build !dot

package display

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// The row counts down from the moment a length is chosen, so the choice marked is the shortest one
// that covers what is left: the one just chosen, not the next shorter.
func TestSleepIndexMarksTheChoiceInForce(t *testing.T) {
	t.Cleanup(media.Get().Sleep().Cancel)

	for i, d := range sleepChoices {
		chooseSleep(i)
		if got := sleepIndex(); got != i {
			t.Errorf("chose %v: marked %v", d, sleepChoices[got])
		}
	}

	for _, tt := range []struct{ left, want time.Duration }{
		{5 * time.Minute, 15 * time.Minute},
		{20 * time.Minute, 30 * time.Minute},
		{61 * time.Minute, 90 * time.Minute},
		{3 * time.Hour, 2 * time.Hour}, // longer than any on the list
	} {
		media.Get().Sleep().Set(tt.left)
		if got := sleepChoices[sleepIndex()]; got != tt.want {
			t.Errorf("%v left: marked %v, want %v", tt.left, got, tt.want)
		}
	}
}
