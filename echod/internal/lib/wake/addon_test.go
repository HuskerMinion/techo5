package wake

import (
	"context"
	"strings"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"
)

// Uploaded wake words and Home Assistant custom_wake_words offers cannot use the reserved addon_
// prefix.
func TestAddonPrefixReserved(t *testing.T) {
	dir := t.TempDir()
	lib := NewLibrary(dir)

	// Offered ignores addon_* entries.
	lib.Offered([]esphome.ExternalWakeWord{
		{ID: "addon_fake_word", Phrase: "Fake Word", TrainedLanguages: []string{"en"}},
		{ID: "custom_word", Phrase: "Custom Word", TrainedLanguages: []string{"en"}},
	})
	words, _ := lib.Advertise()
	if len(words) != 1 || words[0].ID != "custom_word" {
		t.Fatalf("Advertise after Offered = %+v, want only custom_word", words)
	}

	// Have and Adopt refuse addon_* ids.
	o := esphome.ExternalWakeWord{ID: "addon_fake_word", URL: "http://198.51.100.1/model.json"}
	if Have(dir, o) {
		t.Error("Have accepted addon_ id")
	}
	if _, err := Adopt(context.Background(), dir, o); err == nil || !strings.Contains(err.Error(), AddonPrefix) {
		t.Errorf("Adopt(addon_ id) = %v, want error naming %q", err, AddonPrefix)
	}

	// CheckOwn refuses a phrase whose OwnID starts with addon_.
	if got := OwnID("Addon jarvis"); !strings.HasPrefix(got, AddonPrefix) {
		t.Fatalf("OwnID(\"Addon jarvis\") = %q, want %q prefix", got, AddonPrefix)
	}
	man := `{"type":"micro","wake_word":"Addon jarvis","trained_languages":["en"],"micro":{"sliding_window_size":5,"feature_step_size":10}}`
	if _, err := CheckOwn([]byte(man), []byte("not-even-read")); err == nil || !strings.Contains(err.Error(), AddonPrefix) {
		t.Errorf("CheckOwn(Addon jarvis) = %v, want error naming %q", err, AddonPrefix)
	}
}

// Live add-on wake words appear in Advertise, AssistantModels, OnDisk, and Ensure, while Ours stays
// disk-only so stop/hangup/command selectors and cache purge never see them.
func TestAddonModelsInLibrary(t *testing.T) {
	dir := t.TempDir()
	lib := NewLibrary(dir)

	v0 := lib.Version()
	lib.SetAddonWords([]Model{
		{
			ID:        "addon_porcupine_jarvis",
			Phrase:    "Hey Jarvis (Porcupine)",
			Languages: []string{"en"},
			Kind:      KindAddon,
			Addon:     "porcupine",
			Tail:      true,
		},
		{
			ID:        "addon_alpha_computer",
			Phrase:    "Computer (Alpha)",
			Languages: []string{"en", "de"},
			Kind:      KindAddon,
			Addon:     "alpha",
		},
	})
	if lib.Version() == v0 {
		t.Fatal("Version did not advance after SetAddonWords")
	}

	// Ours stays empty (disk-only).
	if ours := lib.Ours(); len(ours) != 0 {
		t.Fatalf("Ours() returned add-on words: %+v", ours)
	}

	// AddonModels and AssistantModels are sorted by global id.
	got := lib.AssistantModels()
	if len(got) != 2 || got[0].ID != "addon_alpha_computer" || got[1].ID != "addon_porcupine_jarvis" {
		t.Fatalf("AssistantModels() = %+v", got)
	}
	if !got[1].Tail || got[1].Addon != "porcupine" || got[1].Kind != KindAddon {
		t.Fatalf("add-on model metadata lost: %+v", got[1])
	}

	// OnDisk and Ensure include live add-on models without touching HA downloads.
	if onDisk := lib.OnDisk([]string{"addon_porcupine_jarvis"}); len(onDisk) != 2 {
		t.Fatalf("OnDisk = %+v, want 2 models", onDisk)
	}
	if ensured := lib.Ensure([]string{"addon_porcupine_jarvis"}); len(ensured) != 2 {
		t.Fatalf("Ensure = %+v, want 2 models", ensured)
	}

	// Advertise lists add-on words and does not let HA offers shadow them.
	lib.Offered([]esphome.ExternalWakeWord{
		{ID: "ha_same_phrase", Phrase: "Computer (Alpha)", TrainedLanguages: []string{"en"}},
		{ID: "ha_other", Phrase: "Other Word", TrainedLanguages: []string{"en"}},
	})
	adv, shadowed := lib.Advertise()
	if shadowed != 1 {
		t.Fatalf("shadowed = %d, want 1", shadowed)
	}
	if len(adv) != 3 || adv[0].ID != "addon_alpha_computer" || adv[1].ID != "addon_porcupine_jarvis" || adv[2].ID != "ha_other" {
		t.Fatalf("Advertise = %+v", adv)
	}

	// Setting identical words does not bump Version.
	v1 := lib.Version()
	lib.SetAddonWords(lib.AddonModels())
	if lib.Version() != v1 {
		t.Error("Version bumped on identical SetAddonWords")
	}

	// Clearing add-on words removes them immediately.
	lib.SetAddonWords(nil)
	if len(lib.AddonModels()) != 0 || len(lib.AssistantModels()) != 0 {
		t.Fatalf("after clear: addons=%+v assistant=%+v", lib.AddonModels(), lib.AssistantModels())
	}
}
