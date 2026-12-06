package assistant

import (
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/lavalink"
)

func TestCloseMatches(t *testing.T) {
	found := []lavalink.Track{
		{Title: "Younger", Author: "Someone"},
		{Title: "Ooh!", Author: "Another"},
		{Title: "XAN", Author: "Youngest Moonstar"},
		{Title: "XAN (Official Video)", Author: "Youngest Moonstar"},
	}
	got := closeMatches("XAN Youngest Moonstar", found)
	if len(got) != 2 || got[0].Title != "XAN" {
		t.Fatalf("matches = %v, want the two XAN songs, the first first", got)
	}
	if got := closeMatches("Bohemian Rhapsody Queen", found); len(got) != 0 {
		t.Fatalf("an unrelated query matched %v", got)
	}
	if got := closeMatches("la canzone", found); len(got) != len(found) {
		t.Fatalf("a query of filler words kept %d of %d", len(got), len(found))
	}
}

func TestNoMatchSaid(t *testing.T) {
	said := noMatchSaid("XAN", []lavalink.Track{{Title: "Younger", Author: "Someone"}})
	if !strings.Contains(said, "nothing was played") || !strings.Contains(said, `"Younger" by "Someone"`) {
		t.Fatalf("said = %q", said)
	}
}
