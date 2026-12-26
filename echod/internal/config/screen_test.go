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

// Swipe face order, exclusions and auto-cycle dwell default to empty/off (omitted from JSON so
// existing configs stay unchanged), round-trip through disk, reject out-of-range dwells, and are
// cloned on Store.Get so callers cannot mutate stored slices.
func TestScreenSwipeRotationConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")

	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := st.Get().Screen
	if len(got.SwipeOrder) != 0 || len(got.SwipeExclude) != 0 || got.StyleCycleSeconds != 0 {
		t.Fatalf("unexpected defaults: order=%v exclude=%v cycle=%d", got.SwipeOrder, got.SwipeExclude, got.StyleCycleSeconds)
	}
	raw, err := json.Marshal(st.Get())
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"swipe_order", "swipe_exclude", "style_cycle_seconds", "style_cycle_minutes"} {
		if strings.Contains(string(raw), field) {
			t.Errorf("default JSON unexpectedly contained %q: %s", field, raw)
		}
	}

	order := []string{"big", ClassicSwipeKey, "addon:clock2"}
	exclude := []string{"binary", "words"}
	if err := st.Set().Screen().SwipeFaces(order, exclude); err != nil {
		t.Fatal(err)
	}
	if err := st.Set().Screen().StyleCycle(true, DefaultStyleCycleSeconds); err != nil {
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
	if !slices.Equal(sc.SwipeOrder, wantOrder) || !slices.Equal(sc.SwipeExclude, wantExclude) || sc.StyleCycleSeconds != DefaultStyleCycleSeconds {
		t.Fatalf("round-trip got order=%v exclude=%v cycle=%d", sc.SwipeOrder, sc.SwipeExclude, sc.StyleCycleSeconds)
	}

	// Store.Get must return cloned slices.
	sc.SwipeOrder[0], sc.SwipeExclude[0] = "mutated", "mutated"
	again := reloaded.Get().Screen
	if !slices.Equal(again.SwipeOrder, wantOrder) || !slices.Equal(again.SwipeExclude, wantExclude) {
		t.Fatalf("Store.Get shared backing slice: order=%v exclude=%v", again.SwipeOrder, again.SwipeExclude)
	}

	for _, s := range []int{MinStyleCycleSeconds, 30, 300, 1800, MaxStyleCycleSeconds} {
		if err := reloaded.Set().Screen().StyleCycle(true, s); err != nil {
			t.Fatal(err)
		}
		if got := reloaded.Get().Screen.StyleCycleSeconds; got != s {
			t.Errorf("StyleCycleSeconds(%d) stored %d", s, got)
		}
	}
	for _, bad := range []int{-5, 1, 9, MaxStyleCycleSeconds + 1} {
		if err := reloaded.Set().Screen().StyleCycle(true, bad); err == nil {
			t.Errorf("StyleCycleSeconds(%d) accepted, want refusal", bad)
		}
		if got := reloaded.Get().Screen.StyleCycleSeconds; got != MaxStyleCycleSeconds {
			t.Errorf("StyleCycleSeconds(%d) changed the stored dwell to %d", bad, got)
		}
	}

	// Clearing back to defaults omits the fields from JSON again. The dwell is not in that list:
	// once set it stays (auto-cycle off keeps the pace for the next time it is turned on), and no
	// writer unsets it.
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

// A config saved with the old auto-cycle interval in minutes comes up cycling at the same pace in
// seconds, and the minutes field is cleared so the migration runs once; a dwell already stored in
// seconds wins over a stale minutes field.
func TestStyleCycleMinutesMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")

	for _, tc := range []struct {
		json string
		want int
		on   bool
	}{
		{`{"screen":{"style_cycle_minutes":1}}`, 60, true},
		{`{"screen":{"style_cycle_minutes":2}}`, 120, true},
		{`{"screen":{"style_cycle_minutes":5}}`, 300, true},
		{`{"screen":{"style_cycle_minutes":10}}`, 600, true},
		{`{"screen":{"style_cycle_minutes":30}}`, 1800, true},
		{`{"screen":{"style_cycle_minutes":0}}`, 0, false},
		{`{"screen":{"style_cycle_minutes":3}}`, 0, false},          // never on offer: it did not cycle before
		{`{"screen":{"style_cycle_minutes":2000000000}}`, 0, false}, // seconds of it do not fit 32 bits
		{`{"screen":{"style_cycle_minutes":2,"style_cycle_seconds":45}}`, 45, true},
	} {
		if err := os.WriteFile(path, []byte(tc.json), 0o644); err != nil {
			t.Fatal(err)
		}
		st, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		sc := st.Get().Screen
		if sc.StyleCycleSeconds != tc.want || sc.StyleCycleMinutes != 0 {
			t.Errorf("%s: got seconds=%d minutes=%d, want seconds=%d minutes=0", tc.json, sc.StyleCycleSeconds, sc.StyleCycleMinutes, tc.want)
		}
		// A device that was cycling comes up still cycling: the minutes setting keeps its pace
		// and its on.
		if sc.StyleCycleOn != tc.on {
			t.Errorf("%s: got on=%v, want on=%v", tc.json, sc.StyleCycleOn, tc.on)
		}
		// Saving persists the migrated dwell and drops the minutes field for good.
		if sc.StyleCycleSeconds > 0 {
			if err := st.Set().Screen().StyleCycle(true, sc.StyleCycleSeconds); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if tc.want > 0 && strings.Contains(string(data), "style_cycle_minutes") {
			t.Errorf("%s: saved JSON kept style_cycle_minutes: %s", tc.json, data)
		}
	}
}

// Auto-cycle and its dwell are saved together, the dwell outlives the switch, and a dwell a hand-edited
// file holds outside what is accepted is not cycling, so that no switch shows on over a face that stays.
func TestStyleCycleIsOneSetting(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		on         bool
		seconds    int
		want       int
		wantActive bool
	}{{true, 45, 45, true}, {false, 0, 45, false}, {true, 0, 45, true}} {
		if err := st.Set().Screen().StyleCycle(c.on, c.seconds); err != nil {
			t.Fatal(err)
		}
		if sc := st.Get().Screen; sc.StyleCycleOn != c.on || sc.StyleCycleSeconds != c.want || sc.StyleCycleActive() != c.wantActive {
			t.Errorf("StyleCycle(%v, %d): on=%v seconds=%d active=%v", c.on, c.seconds, sc.StyleCycleOn, sc.StyleCycleSeconds, sc.StyleCycleActive())
		}
	}
	for _, s := range []int{0, MinStyleCycleSeconds - 1, MaxStyleCycleSeconds + 1, -30} {
		if (Screen{StyleCycleOn: true, StyleCycleSeconds: s}).StyleCycleActive() {
			t.Errorf("cycling at %d seconds", s)
		}
	}
}
