package media

import "testing"

func TestShownLeavesOutCredentialsAndQuery(t *testing.T) {
	for in, want := range map[string]string{
		"http://ha.local:8123/api/tts_proxy/abc.mp3?authSig=secret": "http://ha.local:8123/api/tts_proxy/abc.mp3?…",
		"http://user:pass@198.51.100.7/a.mp3":                       "http://198.51.100.7/a.mp3",
		"http://198.51.100.7/a.mp3":                                 "http://198.51.100.7/a.mp3",
	} {
		if got := Shown(in); got != want {
			t.Errorf("Shown(%q) = %q, want %q", in, got, want)
		}
	}
}
