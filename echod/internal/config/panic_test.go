package config

import (
	"path/filepath"
	"testing"
)

// A panic in an update's function lets go of the config, so the next update still runs.
func TestAPanickingUpdateLeavesTheConfigUnlocked(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	for name, update := range map[string]func(){
		"Update":       func() { _ = st.Update(func(*Config) { panic("boom") }) },
		"UpdateOrUndo": func() { _ = st.UpdateOrUndo(func(*Config) { panic("boom") }) },
		"UpdateChecked": func() {
			_ = st.UpdateChecked(func(*Config) error { panic("boom") })
		},
	} {
		func() {
			defer func() { _ = recover() }()
			update()
		}()
		done := make(chan struct{})
		go func() { _ = st.Update(func(c *Config) { c.Screen.Language = "de" }); close(done) }()
		select {
		case <-done:
		case <-t.Context().Done():
			t.Fatalf("%s: the config stayed locked after a panic", name)
		}
	}
}
