//go:build dot && cannoli && !brownie && !churro

package layout

import (
	"os"
	"testing"
)

// The Echo Dot 5th gen's build runs as it on any unit: none of the other Dots can run it.
func TestTheDot5BuildIsTheDot5(t *testing.T) {
	if Board != boardCannoli || Model != "Echo Dot 5 (cannoli)" || DefaultName != "Echo Dot" {
		t.Fatalf("board %q, model %q, name %q", Board, Model, DefaultName)
	}
	if !Cannoli() || Donut() || Cupcake() || Radar() {
		t.Errorf("Cannoli() %v, Donut() %v, Cupcake() %v, Radar() %v", Cannoli(), Donut(), Cupcake(), Radar())
	}
}

func TestWithClock(t *testing.T) {
	for _, test := range []struct {
		name, tree string
		want       bool
	}{
		{"the clock's device tree", "amzn,cheesecake-dvt\x00mediatek,mt8519\x00", true},
		{"the Dot without a clock", "amzn,cannoli-dvt-aluminum\x00mediatek,mt8519\x00", false},
		{"nothing to read", "", false},
	} {
		got := withClock(func(string) ([]byte, error) {
			if test.tree == "" {
				return nil, os.ErrNotExist
			}
			return []byte(test.tree), nil
		})
		if got != test.want {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
	}
}
