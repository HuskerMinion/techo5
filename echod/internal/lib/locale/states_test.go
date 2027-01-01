package locale

import "testing"

// Every key a state is said by is in the English catalog, and a state the catalog has none for is
// left to the caller.
func TestStateWords(t *testing.T) {
	for _, k := range stateKeys {
		if _, ok := uiEnglish[k]; !ok {
			t.Errorf("%s is not in the catalog", k)
		}
	}
	for _, m := range domainStateKeys {
		for _, k := range m {
			if _, ok := uiEnglish[k]; !ok {
				t.Errorf("%s is not in the catalog", k)
			}
		}
	}
	for _, c := range []struct{ lang, domain, state, want string }{
		{"de", "cover", "open", "Offen"}, {"", "cover", "open", "Open"}, {"de", "person", "not_home", "Abwesend"},
		{"de", "light", "on", "An"},
	} {
		if got, ok := State(c.lang, c.domain, c.state); !ok || got != c.want {
			t.Errorf("%s %s %s: %q, want %q", c.lang, c.domain, c.state, got, c.want)
		}
	}
	if _, ok := State("de", "vacuum", "stuck_halfway"); ok {
		t.Error("a state of an integration's own has a word")
	}
}
