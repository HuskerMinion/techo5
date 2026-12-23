package remind

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// With Send voice text off, a reminder stays out of the log, which goes into the diagnostics. With it on, it is
// logged.
func TestAReminderFollowsSendVoiceText(t *testing.T) {
	for _, kept := range []bool{true, false} {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Security().WordsKept(kept); err != nil {
			t.Fatal(err)
		}
		var logs bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		f, said, _ := fake(t)
		if err := config.Set().Security().WordsKept(kept); err != nil {
			t.Fatal(err)
		}
		f.show(Reminder{ID: "a", Label: "Dentist"}, dest{})
		next(t, said)
		slog.SetDefault(prev)
		if logs.Len() == 0 {
			t.Fatal("nothing was logged")
		}
		if got := strings.Contains(logs.String(), "Dentist"); got == kept {
			t.Errorf("words kept %v: logged %v, want %v:\n%s", kept, got, !kept, logs.String())
		}
	}
}
