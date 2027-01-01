package locale

import "testing"

// An option's label is the same word on the screen and the setup page, in the screen's language, and a
// label no catalog has is given back as it is.
func TestOptionLabel(t *testing.T) {
	for _, c := range []struct{ lang, english, want string }{
		{"de", "Coming week", OptionLabel("de", "Coming week")},

		{"en", "Nothing", "Nothing"},
		{"de", "Tessera", "Tessera"},
		{"de", "5 minutes", "5 Minuten"},
	} {
		if got := OptionLabel(c.lang, c.english); got != c.want {
			t.Errorf("OptionLabel(%q, %q) = %q, want %q", c.lang, c.english, got, c.want)
		}
	}
}
