package api

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// With Send voice text off, what a reminder or an announcement says stays out of the log, which goes into the diagnostics. With it on, it is
// logged.
func TestAnActionsMessageFollowsSendVoiceText(t *testing.T) {
	for _, kept := range []bool{true, false} {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Security().WordsKept(kept); err != nil {
			t.Fatal(err)
		}
		var logs bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		data := map[string]string{"entity_id": "assist_satellite.office", "message": "Dentist", "name": "Dentist"}
		slog.Info("called", "data", loggable(data))
		if data["message"] != "Dentist" || data["name"] != "Dentist" || !strings.Contains(logs.String(), "assist_satellite.office") {
			t.Fatalf("the action itself changed, or lost its entity: %v\n%s", data, logs.String())
		}
		slog.SetDefault(prev)
		if logs.Len() == 0 {
			t.Fatal("nothing was logged")
		}
		if got := strings.Contains(logs.String(), "Dentist"); got == kept {
			t.Errorf("words kept %v: logged %v, want %v:\n%s", kept, got, !kept, logs.String())
		}
	}
}
