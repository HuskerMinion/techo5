package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A device saved when ca held the Valencian catalog wakes up as ca-valencia, once: the flag says the
// file has been seen, so a ca chosen after the move is the Central Catalan it now means and stays.
// A device that never chose ca is left alone, and a new device is born with the look already done.
func TestLanguageMovesOnce(t *testing.T) {
	dir := t.TempDir()

	old := filepath.Join(dir, "valencian.json")
	if err := os.WriteFile(old, []byte(`{"screen":{"language":"ca"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Load(old)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Screen; got.Language != "ca-valencia" || !got.LanguageMoved || st.announceLang != "Català" {
		t.Errorf("a saved ca came back as %+v", got)
	}
	Use(old)
	if LanguageAnnounce() != "Català" {
		t.Error("the start-up cannot tell what the move added to the menu")
	}

	// The move goes to disk with the next change, and after it a chosen ca means what it now says.
	if err := st.Update(func(c *Config) { c.Screen.Language = "ca" }); err != nil {
		t.Fatal(err)
	}
	after, err := Load(old)
	if err != nil {
		t.Fatal(err)
	}
	if got := after.Get().Screen; got.Language != "ca" || !got.LanguageMoved || after.announceLang != "" {
		t.Errorf("a ca chosen after the move came back as %+v", got)
	}

	// Somebody who never chose ca keeps exactly what they had.
	other := filepath.Join(dir, "other.json")
	if err := os.WriteFile(other, []byte(`{"screen":{"language":"de"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err = Load(other)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Screen; got.Language != "de" || !got.LanguageMoved || st.announceLang != "" {
		t.Errorf("a German device was moved: %+v", got)
	}

	fresh, err := Load(filepath.Join(dir, "none.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.Get().Screen.LanguageMoved {
		t.Error("a new device has a move still to do")
	}
}

// Swipe face order, exclusions and auto-cycle interval default to empty/off (omitted from JSON so
// existing configs stay unchanged), round-trip through disk, reject unknown intervals, and are
// cloned on Store.Get so callers cannot mutate stored slices.
func TestScreenSwipeRotationConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")

	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := st.Get().Screen
	if len(got.SwipeOrder) != 0 || len(got.SwipeExclude) != 0 || got.StyleCycleMinutes != 0 {
		t.Fatalf("unexpected defaults: order=%v exclude=%v cycle=%d", got.SwipeOrder, got.SwipeExclude, got.StyleCycleMinutes)
	}
	raw, err := json.Marshal(st.Get())
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"swipe_order", "swipe_exclude", "style_cycle_minutes"} {
		if strings.Contains(string(raw), field) {
			t.Errorf("default JSON unexpectedly contained %q: %s", field, raw)
		}
	}

	order := []string{"big", ClassicSwipeKey, "addon:clock2"}
	exclude := []string{"binary", "words"}
	if err := st.Set().Screen().SwipeFaces(order, exclude); err != nil {
		t.Fatal(err)
	}
	if err := st.Set().Screen().StyleCycleMinutes(DefaultStyleCycleMinutes); err != nil {
		t.Fatal(err)
	}
	// Mutating inputs after save must not affect stored state.
	order[0], exclude[0] = "changed", "changed"

	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	sc := reloaded.Get().Screen
	wantOrder := []string{"big", ClassicSwipeKey, "addon:clock2"}
	wantExclude := []string{"binary", "words"}
	if !slices.Equal(sc.SwipeOrder, wantOrder) || !slices.Equal(sc.SwipeExclude, wantExclude) || sc.StyleCycleMinutes != 2 {
		t.Fatalf("round-trip got order=%v exclude=%v cycle=%d", sc.SwipeOrder, sc.SwipeExclude, sc.StyleCycleMinutes)
	}

	// Store.Get must return cloned slices.
	sc.SwipeOrder[0], sc.SwipeExclude[0] = "mutated", "mutated"
	again := reloaded.Get().Screen
	if !slices.Equal(again.SwipeOrder, wantOrder) || !slices.Equal(again.SwipeExclude, wantExclude) {
		t.Fatalf("Store.Get shared backing slice: order=%v exclude=%v", again.SwipeOrder, again.SwipeExclude)
	}

	for _, m := range StyleCycleIntervals {
		if err := reloaded.Set().Screen().StyleCycleMinutes(m); err != nil {
			t.Fatal(err)
		}
		if got := reloaded.Get().Screen.StyleCycleMinutes; got != m {
			t.Errorf("StyleCycleMinutes(%d) stored %d", m, got)
		}
	}
	for _, bad := range []int{-5, 3, 15, 60} {
		if err := reloaded.Set().Screen().StyleCycleMinutes(bad); err != nil {
			t.Fatal(err)
		}
		if got := reloaded.Get().Screen.StyleCycleMinutes; got != 0 {
			t.Errorf("StyleCycleMinutes(%d) stored %d, want 0", bad, got)
		}
	}

	// Clearing back to defaults omits the fields from JSON again.
	if err := reloaded.Set().Screen().SwipeFaces(nil, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"swipe_order", "swipe_exclude", "style_cycle_minutes"} {
		if strings.Contains(string(data), field) {
			t.Errorf("cleared JSON unexpectedly contained %q: %s", field, data)
		}
	}
}
