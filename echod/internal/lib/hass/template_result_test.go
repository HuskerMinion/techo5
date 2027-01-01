package hass

import "testing"

// Home Assistant sends what a template comes to as its own type: a word stays one, while true and false come
// as JSON's, so a template asked a yes or no question should answer in words.
func TestATemplatesResultIsSentAsItsOwnType(t *testing.T) {
	for raw, want := range map[string]string{
		`{"result":"yes"}`: "yes",
		`{"result":true}`:  "true",
		`{"result":12.5}`:  "12.5",
	} {
		if got, ok := templateResult([]byte(raw)); !ok || got != want {
			t.Errorf("%s: %q, %v, want %q", raw, got, ok, want)
		}
	}
}
