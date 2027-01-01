//go:build dot && !donut && !cannoli && !lidar && !iris && !octave

package speaker

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// Only the Echo 2nd gen, whose amplifier hisses while it is awake (techo5-dot#93), sleeps after 3 s; the
// Dot keeps the 10 s it was tried with. The jack sleeps after 10 s on both.
func TestOnlyTheEcho2ndGenSleepsSooner(t *testing.T) {
	defer func(b string) { layout.Board = b }(layout.Board)
	for board, want := range map[string]time.Duration{"radar": 3 * time.Second, "biscuit": 10 * time.Second} {
		layout.Board = board
		if got := ampIdleAfter(); got != want {
			t.Errorf("ampIdleAfter %v on board %q, want %v", got, board, want)
		}
		if jackIdleAfter != 10*time.Second {
			t.Errorf("jackIdleAfter %v on board %q, want 10s", jackIdleAfter, board)
		}
	}
}
