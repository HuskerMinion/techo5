package keywords

import (
	"slices"
	"testing"
)

func TestWords(t *testing.T) {
	got, ok := Words([]string{" COMPUTER", "ALEXA", "ECHO", "COMPUTER", ""})
	if !ok || !slices.Equal(got, []string{"COMPUTER", "ECHO"}) {
		t.Errorf("Words = %v, %v", got, ok)
	}
	for _, bad := range [][]string{{"computer"}, {"STOP"}, {"../ALEXA"}, {"_WAKEWORDFREE_"}} {
		if _, ok := Words(bad); ok {
			t.Errorf("Words(%q) accepted", bad)
		}
	}
	many := make([]string, MaxWords+1)
	for i := range many {
		many[i] = "W" + string(rune('A'+i))
	}
	if _, ok := Words(many); ok {
		t.Error("Words accepted more than MaxWords")
	}
}

func TestPick(t *testing.T) {
	src := map[Dir]bool{
		{"en-US", "ALEXA"}: true, {"en-US", "COMPUTER"}: true, {"en-US", "ECHO"}: true,
		{"es-ES", "ALEXA"}: true, {"es-ES", "ECHO"}: true,
		{"es-MX", "ECHO"}: true,
	}
	has := func(l, w string) bool { return src[Dir{l, w}] }

	got := Pick([]string{"COMPUTER", "ECHO", "AMAZON"}, []string{"es-ES", "es-MX", "en-US"}, has)
	want := []Dir{{"en-US", "ALEXA"}, {"es-ES", "ALEXA"}, {"en-US", "COMPUTER"}, {"es-ES", "ECHO"}}
	if !slices.Equal(got, want) {
		t.Errorf("Pick = %v, want %v", got, want)
	}
	// The first language that has the word wins, in the caller's order.
	got = Pick([]string{"ECHO"}, []string{"es-MX", "es-ES"}, has)
	want = []Dir{{"en-US", "ALEXA"}, {"es-ES", "ALEXA"}, {"es-MX", "ECHO"}}
	if !slices.Equal(got, want) {
		t.Errorf("Pick = %v, want %v", got, want)
	}
	if got := Pick(nil, nil, has); !slices.Equal(got, []Dir{{"en-US", "ALEXA"}}) {
		t.Errorf("Pick with nothing asked = %v", got)
	}
	if p := (Dir{"de-DE", "COMPUTER"}).Path(); p != "local/models/keyword/de-DE/COMPUTER" {
		t.Errorf("Path = %q", p)
	}
}
