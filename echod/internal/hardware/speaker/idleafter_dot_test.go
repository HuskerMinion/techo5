//go:build dot && !donut && !cannoli

package speaker

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// Only the Echo 2nd gen, whose amplifier hisses while it is awake (techo5-dot#93), sleeps after 3 s; the
// Dot keeps the 10 s it was tried with.
func TestOnlyTheEcho2ndGenSleepsSooner(t *testing.T) {
	want := idleAfterDefault
	if layout.Radar() {
		want = idleAfterHiss
	}
	if idleAfter != want {
		t.Fatalf("idleAfter %v on board %q, want %v", idleAfter, layout.Board, want)
	}
}
