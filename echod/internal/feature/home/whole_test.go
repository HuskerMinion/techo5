package home

import "testing"

// Home Assistant's readings are rounded for the clock, not cut (#904).
func TestWhole(t *testing.T) {
	for in, want := range map[string]string{
		"-1.8": "-2", "-0.4": "0", "72.9": "73", "72.4": "72", "21": "21", "0.5": "1", " 3.2 ": "3", "n/a": "n/a",
	} {
		if got := whole(in); got != want {
			t.Errorf("whole(%q) = %q, want %q", in, got, want)
		}
	}
}
