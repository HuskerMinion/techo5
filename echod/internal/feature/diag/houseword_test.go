package diag

import (
	"path/filepath"
	"strings"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The sensor follows the word as it is set and cleared, and is a diagnostic.
func TestHouseWordFollowsSetAndClear(t *testing.T) {
	h := newHouseWord()
	if h.sensor.Category != esphome.CategoryDiagnostic {
		t.Errorf("category %q, not diagnostic", h.sensor.Category)
	}

	h.follow("", true)
	if got := h.sensor.Get(); got != houseWordNotSet {
		t.Errorf("no word: %q, want %q", got, houseWordNotSet)
	}
	h.follow("Lighthouse", false)
	if got := h.sensor.Get(); got != houseWordSet {
		t.Errorf("a word: %q, want %q", got, houseWordSet)
	}
	h.follow("", false)
	if got := h.sensor.Get(); got != houseWordNotSet {
		t.Errorf("cleared: %q, want %q", got, houseWordNotSet)
	}
}

// What the setup page saves reaches the shared sensor through HouseWordChanged.
func TestHouseWordChangedReadsTheSettings(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	d := Get()

	if err := config.Set().Home().HouseWord("Lighthouse"); err != nil {
		t.Fatal(err)
	}
	HouseWordChanged()
	if got := d.house.sensor.Get(); got != houseWordSet {
		t.Errorf("after saving a word: %q, want %q", got, houseWordSet)
	}

	if err := config.Set().Home().HouseWord(""); err != nil {
		t.Fatal(err)
	}
	HouseWordChanged()
	if got := d.house.sensor.Get(); got != houseWordNotSet {
		t.Errorf("after clearing it: %q, want %q", got, houseWordNotSet)
	}
}

// Nothing about the word is in the entity: every word, short or long, gives the same state, and the
// word is in none of the entity's fields.
func TestHouseWordSaysNothingAboutTheWord(t *testing.T) {
	words := []string{"a", "Lighthouse", "lighthouse", strings.Repeat("x", 64), "two words here", "Σπίτι"}
	for _, w := range words {
		h := newHouseWord()
		h.follow(w, true)
		if got := h.sensor.Get(); got != houseWordSet {
			t.Errorf("word %q: state %q, want %q", w, got, houseWordSet)
		}
		for _, field := range []string{h.sensor.Get(), h.sensor.Name, h.sensor.ObjectID, h.sensor.Icon, h.sensor.DeviceClass} {
			if strings.Contains(strings.ToLower(field), strings.ToLower(w)) {
				t.Errorf("word %q shows in %q", w, field)
			}
		}
	}
	if houseWordState("a") != houseWordState(strings.Repeat("y", 200)) {
		t.Error("the state depends on the word's length")
	}
}
