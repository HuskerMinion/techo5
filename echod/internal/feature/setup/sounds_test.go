package setup

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// Every sound that takes a recording has its row's words: without them the row has no name, and its
// upload and Play are refused.
func TestEveryOwnSoundHasItsWords(t *testing.T) {
	for _, name := range speaker.OwnSounds() {
		title, ok := soundTitles[name]
		if !ok {
			t.Errorf("%s has no words on the page", name)
			continue
		}
		for _, key := range title {
			if text := locale.Text("en", key); text == "" || text == key {
				t.Errorf("%s: %q has no text", name, key)
			}
		}
	}
	if got, want := len(soundTitles), len(speaker.OwnSounds()); got != want {
		t.Errorf("the page names %d sounds, the device has %d", got, want)
	}
}
