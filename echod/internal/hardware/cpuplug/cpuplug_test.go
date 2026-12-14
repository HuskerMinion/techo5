//go:build linux && !dot && !spot

package cpuplug

import "testing"

func TestBusy(t *testing.T) {
	a := stat{"cpu0": {100, 1000}, "cpu1": {0, 1000}}
	b := stat{"cpu0": {190, 1100}, "cpu1": {10, 1100}, "cpu2": {5, 10}}
	if got := busy(a, b); got != 0.5 {
		t.Fatalf("busy %v, want 0.5 (cpu2 came up between and is left out)", got)
	}
	if busy(b, b) != 0 {
		t.Fatal("no time passed, yet busy")
	}
}

func TestOptedIn(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		want bool
	}{
		{"", false},
		{"console=ttyS0 lcm=1-x", false},
		{"techo5.cpuplug=0", false},
		{"a techo5.cpuplug=1 b", true},
		{"xtecho5.cpuplug=1", false},
	} {
		if got := optedIn(c.cmd); got != c.want {
			t.Errorf("optedIn(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}
