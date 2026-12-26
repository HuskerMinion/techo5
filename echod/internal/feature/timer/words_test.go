package timer

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"

	esphome "github.com/ygelfand/go-esphome-device"
)

// With Send voice text off, a timer's name stays out of the log, which goes into the diagnostics. With it on, it is
// logged.
func TestATimersNameFollowsSendVoiceText(t *testing.T) {
	for _, kept := range []bool{true, false} {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Security().WordsKept(kept); err != nil {
			t.Fatal(err)
		}
		var logs bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		ts := build()
		id := ts.Start("Dentist", time.Minute)
		if err := ts.Pause(id); err != nil {
			t.Fatal(err)
		}
		ts.Stop()
		ts.Event(esphome.TimerEvent{TimerID: "a", Name: "Dentist", SecondsLeft: 60, TotalSeconds: 60, IsActive: true})
		slog.SetDefault(prev)
		if logs.Len() == 0 {
			t.Fatal("nothing was logged")
		}
		if got := strings.Contains(logs.String(), "Dentist"); got == kept {
			t.Errorf("words kept %v: logged %v, want %v:\n%s", kept, got, !kept, logs.String())
		}
		// The log over the API gives label= as a length, and name= as it is (feature/remote).
		if strings.Contains(logs.String(), "name=Dentist") {
			t.Errorf("the timer's name is not under label:\n%s", logs.String())
		}
	}
}
