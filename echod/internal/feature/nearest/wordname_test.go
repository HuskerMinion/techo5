package nearest

import "testing"

// Trial versions of one word are one word to the devices; anything else is as it was.
func TestWordName(t *testing.T) {
	for in, want := range map[string]string{
		"Hey Alfred v8test": "Hey Alfred", "hey_alfred_v7test": "hey_alfred", "Hey Alfred": "Hey Alfred",
		"okay_nabu_v2": "okay_nabu", "hey_jarvis": "hey_jarvis", "hey_jarvis_v0.1": "hey_jarvis_v0.1",
		"alexa": "alexa", "Marvin": "Marvin", "": "", "Hey Friday v3": "Hey Friday",
	} {
		if got := wordName(in); got != want {
			t.Errorf("wordName(%q) = %q, want %q", in, got, want)
		}
	}
}
