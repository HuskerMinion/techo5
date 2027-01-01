package detect

import "testing"

func TestCallWord(t *testing.T) {
	for id, want := range map[string]string{
		"vendor_alexa":      "alexa",
		"alexa":             "alexa",
		"alexa_v2_extra":    "alexa",
		"alexa_v3test":      "alexa",
		"hey_jarvis":        "hey_jarvis",
		"hey_alfred_v8test": "hey_alfred",
	} {
		if got := callWord(id); got != want {
			t.Errorf("callWord(%q) = %q, want %q", id, got, want)
		}
	}
}
