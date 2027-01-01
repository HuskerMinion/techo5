package addonapi

import (
	"strings"
	"testing"
)

// What a browser calls a file becomes a sound's name, never a path; a name that is not a sound's is
// refused.
func TestUploadName(t *testing.T) {
	for in, want := range map[string]string{
		"Rain.wav":                       "rain.wav",
		"Thinking Sound #2.WAV":          "thinking-sound--2.wav",
		"../../../etc/evil.wav":          "evil.wav",
		`C:\Users\someone\ding.wav`:      "ding.wav",
		"__hidden.wav":                   "hidden.wav",
		strings.Repeat("a", 80) + ".wav": strings.Repeat("a", MaxUploadName-4) + ".wav",
	} {
		got, err := UploadName(in)
		if err != nil || got != want {
			t.Errorf("%q: %q %v, not %q", in, got, err, want)
		}
		if ValidUploadName(got) != nil {
			t.Errorf("%q: %q is not a valid name", in, got)
		}
	}
	for _, in := range []string{"rain.mp3", "rain", ".wav", "---.wav", "../", ""} {
		if got, err := UploadName(in); err == nil {
			t.Errorf("%q: taken as %q", in, got)
		}
	}
	for _, name := range []string{"rain.wav", "a.wav", "0-1_2.wav"} {
		if err := ValidUploadName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"Rain.wav", "-a.wav", "_a.wav", "a b.wav", "a/b.wav", "..wav", "a.wav.wav.", "é.wav"} {
		if ValidUploadName(name) == nil {
			t.Errorf("%q taken", name)
		}
	}
}
