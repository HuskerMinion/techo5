package config

import (
	"os"
	"path/filepath"
	"testing"
)

// The same wake word in two slots is named, so the device can warn about it; an empty slot repeated is
// not a word (#344).
func TestRepeatedWord(t *testing.T) {
	for _, c := range []struct {
		ids  []string
		want string
	}{
		{nil, ""},
		{[]string{"hey_google"}, ""},
		{[]string{"okay_nabu", "hey_google"}, ""},
		{[]string{"", ""}, ""},
		{[]string{"hey_google", "hey_google"}, "hey_google"},
	} {
		var w Wake
		for _, id := range c.ids {
			w.Words = append(w.Words, WakeWord{ID: id})
		}
		if got := w.RepeatedWord(); got != c.want {
			t.Errorf("%q: got %q, want %q", c.ids, got, c.want)
		}
	}
}

// The threshold for room sound is the normal one until it is set, whichever word the slot holds, so
// Room sound changes nothing by itself. Once set it stays where it was put.
func TestRoomThresholdFollowsTheNormalOneUntilSet(t *testing.T) {
	for _, tc := range []struct {
		word WakeWord
		want float64
	}{
		{WakeWord{Threshold: 0.85}, 0.85},
		{WakeWord{Threshold: 0.95}, 0.95},
		{WakeWord{ID: "home_assistant", Threshold: 0.85}, HomeAssistantDefaultThreshold},
		{WakeWord{ID: "home_assistant", Threshold: 0.85, ThresholdChosen: true}, 0.85},
	} {
		if got := tc.word.RoomThresholdAt(); got != tc.want {
			t.Errorf("%+v: got %v, want %v", tc.word, got, tc.want)
		}
	}
	w := WakeWord{Threshold: 0.85, RoomThreshold: 0.93}
	if got := w.RoomThresholdAt(); got != 0.93 {
		t.Errorf("explicit threshold = %v, want 0.93", got)
	}
	w.Threshold = 0.91
	if got := w.RoomThresholdAt(); got != 0.93 {
		t.Errorf("changing the normal threshold changed the explicit room sound threshold to %v", got)
	}
	if got := w.PlayingThresholdAt(); got-0.81 > 1e-9 || 0.81-got > 1e-9 {
		t.Errorf("the room sound threshold moved the playing one to %v, want 0.81", got)
	}
}

func TestPlayingThresholdFallback(t *testing.T) {
	for _, tc := range []struct{ threshold, want float64 }{
		{0.85, 0.75}, {0.95, 0.85}, {0.52, 0.50},
	} {
		w := WakeWord{Threshold: tc.threshold}
		if got := w.PlayingThresholdAt(); got-tc.want > 1e-9 || tc.want-got > 1e-9 {
			t.Errorf("threshold %v: got %v, want %v", tc.threshold, got, tc.want)
		}
	}
	w := WakeWord{Threshold: 0.85, PlayingThreshold: 0.93}
	if got := w.PlayingThresholdAt(); got != 0.93 {
		t.Errorf("explicit threshold = %v, want 0.93", got)
	}
	w.Threshold = 0.91
	if got := w.PlayingThresholdAt(); got != 0.93 {
		t.Errorf("changing the normal threshold changed the explicit playing threshold to %v", got)
	}
}

func TestHomeAssistantWordDefaults(t *testing.T) {
	for _, id := range []string{"", "alexa", "okay_nabu", "computer", "marvin"} {
		if got := DefaultThresholdFor(id); got != DefaultThreshold {
			t.Errorf("DefaultThresholdFor(%q) = %v, want %v", id, got, DefaultThreshold)
		}
		if got := DefaultPlayingThresholdFor(id); got != 0.75 {
			t.Errorf("DefaultPlayingThresholdFor(%q) = %v, want 0.75", id, got)
		}
	}
	if got := DefaultThresholdFor("home_assistant"); got != HomeAssistantDefaultThreshold {
		t.Errorf("DefaultThresholdFor(home_assistant) = %v, want %v", got, HomeAssistantDefaultThreshold)
	}
	if got := DefaultPlayingThresholdFor("home_assistant"); got != HomeAssistantDefaultPlayingThreshold {
		t.Errorf("DefaultPlayingThresholdFor(home_assistant) = %v, want %v", got, HomeAssistantDefaultPlayingThreshold)
	}

	// Untouched slot saved with the old default threshold (0.85) follows the selected word.
	w := WakeWord{ID: "home_assistant", Threshold: DefaultThreshold}
	if got := w.ThresholdAt(); got != HomeAssistantDefaultThreshold {
		t.Errorf("home_assistant quiet = %v, want %v", got, HomeAssistantDefaultThreshold)
	}
	if got := w.PlayingThresholdAt(); got != HomeAssistantDefaultPlayingThreshold {
		t.Errorf("home_assistant playing = %v, want %v", got, HomeAssistantDefaultPlayingThreshold)
	}
	for _, other := range []string{"computer", "marvin"} {
		w.ID = other
		if got := w.ThresholdAt(); got != DefaultThreshold {
			t.Errorf("%s quiet = %v, want %v", other, got, DefaultThreshold)
		}
		if got := w.PlayingThresholdAt(); got != 0.75 {
			t.Errorf("%s playing = %v, want 0.75", other, got)
		}
	}
	w.ID = "home_assistant"
	if got := w.ThresholdAt(); got != HomeAssistantDefaultThreshold {
		t.Errorf("back to home_assistant quiet = %v, want %v", got, HomeAssistantDefaultThreshold)
	}
	if got := w.PlayingThresholdAt(); got != HomeAssistantDefaultPlayingThreshold {
		t.Errorf("back to home_assistant playing = %v, want %v", got, HomeAssistantDefaultPlayingThreshold)
	}

	// An add-on word sharing a built-in ID does not inherit the built-in default.
	addon := WakeWord{ID: "home_assistant", Addon: "myaddon", Threshold: DefaultThreshold}
	if got := addon.ThresholdAt(); got != DefaultThreshold {
		t.Errorf("add-on quiet = %v, want %v", got, DefaultThreshold)
	}
	if got := addon.PlayingThresholdAt(); got != 0.75 {
		t.Errorf("add-on playing = %v, want 0.75", got)
	}

	// Hang-up word shares the per-word default when unset, and keeps any explicit value.
	if got := (Hangup{ID: "home_assistant"}).ThresholdAt(); got != HomeAssistantDefaultThreshold {
		t.Errorf("hangup home_assistant unset = %v, want %v", got, HomeAssistantDefaultThreshold)
	}
	if got := (Hangup{ID: "computer"}).ThresholdAt(); got != DefaultThreshold {
		t.Errorf("hangup computer unset = %v, want %v", got, DefaultThreshold)
	}
	if got := (Hangup{ID: "home_assistant", Threshold: 0.85}).ThresholdAt(); got != 0.85 {
		t.Errorf("hangup home_assistant explicit 0.85 = %v, want 0.85", got)
	}
}

func TestCustomThresholdsSurviveWordSwitchesAndUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	legacy := `{
  "wake": {
    "words": [
      {"id": "home_assistant", "threshold": 0.85},
      {"id": "home_assistant", "threshold": 0.82}
    ]
  }
}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Wake.Slot(0).ThresholdAt(); got != HomeAssistantDefaultThreshold {
		t.Errorf("slot 0 legacy default quiet = %v, want %v", got, HomeAssistantDefaultThreshold)
	}
	if got := st.Get().Wake.Slot(0).PlayingThresholdAt(); got != HomeAssistantDefaultPlayingThreshold {
		t.Errorf("slot 0 legacy default playing = %v, want %v", got, HomeAssistantDefaultPlayingThreshold)
	}
	if got := st.Get().Wake.Slot(1).ThresholdAt(); got != 0.82 {
		t.Errorf("slot 1 legacy custom quiet = %v, want 0.82", got)
	}
	if got := st.Get().Wake.Slot(1).PlayingThresholdAt(); got-0.72 > 1e-9 || 0.72-got > 1e-9 {
		t.Errorf("slot 1 legacy custom playing = %v, want 0.72", got)
	}

	// Pre-update Home Assistant / touchscreen commands wrote float64(float32(0.85)), not exact 0.85.
	f32 := WakeWord{ID: "home_assistant", Threshold: float64(float32(0.85))}
	if got := f32.ThresholdAt(); got != float64(float32(0.85)) {
		t.Errorf("legacy float32 0.85 quiet = %v, want %v", got, float64(float32(0.85)))
	}
	if got := f32.PlayingThresholdAt(); got-0.75 > 1e-6 || 0.75-got > 1e-6 {
		t.Errorf("legacy float32 0.85 playing = %v, want ~0.75", got)
	}

	// Fresh store: switching slot 0 and slot 1 moves defaults cleanly.
	freshPath := filepath.Join(t.TempDir(), "fresh.json")
	st, err = Load(freshPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Set().Wake(0).Choice("home_assistant", ""); err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Wake.Slot(0).ThresholdAt(); got != HomeAssistantDefaultThreshold {
		t.Errorf("slot 0 home_assistant quiet = %v, want %v", got, HomeAssistantDefaultThreshold)
	}
	if err := st.Set().Wake(0).Choice("marvin", ""); err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Wake.Slot(0).ThresholdAt(); got != DefaultThreshold {
		t.Errorf("slot 0 marvin quiet = %v, want %v", got, DefaultThreshold)
	}
	if err := st.Set().Wake(0).Choice("home_assistant", ""); err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Wake.Slot(0).ThresholdAt(); got != HomeAssistantDefaultThreshold {
		t.Errorf("slot 0 back to home_assistant quiet = %v, want %v", got, HomeAssistantDefaultThreshold)
	}

	// Explicitly setting 0.85 records ThresholdChosen and survives reload.
	if err := st.Set().Wake(0).Threshold(0.85); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(freshPath)
	if err != nil {
		t.Fatal(err)
	}
	slot0 := reloaded.Get().Wake.Slot(0)
	if !slot0.ThresholdChosen {
		t.Fatal("ThresholdChosen was not saved when setting 0.85 explicitly")
	}
	if got := slot0.ThresholdAt(); got != 0.85 {
		t.Errorf("explicit 0.85 quiet = %v, want 0.85", got)
	}
	if got := slot0.PlayingThresholdAt(); got != 0.75 {
		t.Errorf("explicit 0.85 playing = %v, want 0.75", got)
	}

	// Explicit playing threshold is never overwritten by word defaults.
	if err := st.Set().Wake(1).Choice("home_assistant", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Set().Wake(1).PlayingThreshold(0.78); err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Wake.Slot(1).ThresholdAt(); got != HomeAssistantDefaultThreshold {
		t.Errorf("slot 1 home_assistant quiet = %v, want %v", got, HomeAssistantDefaultThreshold)
	}
	if got := st.Get().Wake.Slot(1).PlayingThresholdAt(); got != 0.78 {
		t.Errorf("slot 1 home_assistant playing = %v, want 0.78", got)
	}
	if err := st.Set().Wake(1).Choice("computer", ""); err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Wake.Slot(1).ThresholdAt(); got != DefaultThreshold {
		t.Errorf("slot 1 computer quiet = %v, want %v", got, DefaultThreshold)
	}
	if got := st.Get().Wake.Slot(1).PlayingThresholdAt(); got != 0.78 {
		t.Errorf("slot 1 computer playing = %v, want 0.78", got)
	}
}
