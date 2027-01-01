package alarm

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// With Send voice text off, an alarm's name stays out of the log, which goes into the diagnostics. With it on, it is
// logged.
func TestAnAlarmsNameFollowsSendVoiceText(t *testing.T) {
	for _, kept := range []bool{true, false} {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Security().WordsKept(kept); err != nil {
			t.Fatal(err)
		}
		var logs bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		a := build()
		a.fire(source{key: "a", label: "Dentist", silent: true}, time.Now())
		slog.SetDefault(prev)
		if logs.Len() == 0 {
			t.Fatal("nothing was logged")
		}
		if got := strings.Contains(logs.String(), "Dentist"); got == kept {
			t.Errorf("words kept %v: logged %v, want %v:\n%s", kept, got, !kept, logs.String())
		}
	}
}
