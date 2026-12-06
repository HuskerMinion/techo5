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

// The clock's temperature has one decimal in Celsius and none in Fahrenheit (#904).
func TestReadingTemp(t *testing.T) {
	for _, c := range []struct {
		in   string
		f    bool
		want string
	}{
		{"-1.8", false, "-1.8°"}, {"-0.04", false, "0.0°"}, {"21", false, "21.0°"}, {"21.46", false, "21.5°"},
		{"72.4", true, "72°"}, {"-0.4", true, "0°"}, {"35.6", true, "36°"}, {"n/a", false, "n/a°"},
	} {
		if got := readingTemp(c.in, c.f); got != c.want {
			t.Errorf("readingTemp(%q, %v) = %q, want %q", c.in, c.f, got, c.want)
		}
	}
}
