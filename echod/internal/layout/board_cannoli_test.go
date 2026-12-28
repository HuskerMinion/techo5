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
	const (
		id   = "/proc/idme/device_type_id"
		tree = "/proc/device-tree/compatible"
	)
	for _, test := range []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{"the clock's product id", map[string]string{id: "A2DS1Q2TPDJ48U\x00"}, true},
		{"the clock's device tree", map[string]string{tree: "amzn,cheesecake-dvt\x00mediatek,mt8519\x00"}, true},
		{"the Dot without a clock", map[string]string{id: "A4ZXE0RM7LQ7A", tree: "amzn,cannoli-dvt\x00mediatek,mt8519\x00"}, false},
		{"nothing to read", nil, false},
	} {
		got := withClock(func(path string) ([]byte, error) {
			if s, ok := test.files[path]; ok {
				return []byte(s), nil
			}
			return nil, os.ErrNotExist
		})
		if got != test.want {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
	}
}
