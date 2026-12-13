package wakeword

import "testing"

func TestSharedName(t *testing.T) {
	for _, c := range []struct{ id, want string }{
		{"alexa", "alexa"},
		{"vendor_alexa", "alexa"},
		{"hey_alfred_v8test", "hey_alfred"},
		{"hey_jarvis", "hey_jarvis"},
		{"addon_pulse:vendor_alexa", "addon_pulse:vendor_alexa"},
	} {
		if got := SharedName(c.id); got != c.want {
			t.Errorf("SharedName(%q) = %q, want %q", c.id, got, c.want)
		}
	}
}
