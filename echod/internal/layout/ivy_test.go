//go:build !dot && !spot && !panel

package layout

import (
	"strings"
	"testing"
)

// The Smart Display's pin table is the clock's, and its switch is pin 105: these are the lines a unit
// printed on each side of the switch (2026-12-24), beside the pins that did not move.
func TestTheSmartDisplaySwitchIsReadFromItsPinTable(t *testing.T) {
	for _, c := range []struct {
		name, line string
		on         bool
	}{
		{"microphones on", " 105: 000111100 01", true},
		{"muted", " 105: 000011100 01", false},
	} {
		table := "PIN: [MODE] [DIR] [DOUT] [DIN] [PULL_EN] [PULL_SEL] [IES] [SMT] [DRIVE] ( [R1] [R0] )\n" +
			"  23: 000010101 01\n  42: 100111100 01\n  52: 10010010ffffffff\n" + c.line + "\n"
		got, err := sparrowPinLevels(strings.NewReader(table), 42, IvyMicPin)
		if err != nil {
			t.Fatal(err)
		}
		if got[IvyMicPin] != c.on || !got[42] {
			t.Errorf("%s: %v, want 105 %v and 42 high", c.name, got, c.on)
		}
	}
}

// The shutter is pin 109, in the lines a unit printed with the lens uncovered and covered (2026-12-24).
func TestTheSmartDisplayShutterIsReadFromItsPinTable(t *testing.T) {
	for line, open := range map[string]bool{" 109: 100011100 01": true, " 109: 100111100 01": false} {
		got, err := sparrowPinLevels(strings.NewReader(line+"\n"), IvyShutterPin)
		if err != nil {
			t.Fatal(err)
		}
		if (got[IvyShutterPin] == IvyShutterOpen) != open {
			t.Errorf("%q read open=%v, want %v", line, !open, open)
		}
	}
}
