//go:build !dot && !spot

package yzrs

import (
	"testing"
	"time"

	core "github.com/HuskerMinion/techo5/echod/internal/yzrs"
)

// 2026-12-21: CLOCK and VOICE are the only tabs; the retired MUSE index (2) and
// anything else out of range selects nothing.
func TestSelectKnowsTwoTabs(t *testing.T) {
	f := &Feature{}
	if len(core.Modes) != 2 {
		t.Fatalf("%d tabs", len(core.Modes))
	}
	f.Select(core.ModeClock)
	for _, bad := range []int{2, 3, -1} {
		f.Select(bad)
		if f.mode != core.ModeClock {
			t.Fatalf("Select(%d) moved to %d", bad, f.mode)
		}
	}
	if frame := f.Frame(timeNowForTest()); frame.Mode != core.ModeClock {
		t.Fatalf("frame mode %d", frame.Mode)
	}
}

func timeNowForTest() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, core.JST) }
