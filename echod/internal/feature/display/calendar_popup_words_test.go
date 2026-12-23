//go:build !dot && !spot

package display

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// With Send voice text off, an event's name stays out of the log, which goes into the diagnostics, and still comes up
// on the screen. With it on, it is logged.
func TestAnEventsNameFollowsSendVoiceText(t *testing.T) {
	for _, kept := range []bool{true, false} {
		d := popupTestDisplay(t)
		if err := config.Set().Security().WordsKept(kept); err != nil {
			t.Fatal(err)
		}
		var logs bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		start := time.Date(2026, 9, 26, 15, 0, 0, 0, time.Local)
		d.popupQueue = []hass.Event{{Calendar: "calendar.family", Summary: "Dentist", Start: start, End: start.Add(time.Hour)}}
		d.popupTick(start.Add(-10 * time.Minute))
		slog.SetDefault(prev)
		if up := d.popupUp(); up == nil || up.Summary != "Dentist" {
			t.Fatalf("words kept %v: %v came up, want Dentist", kept, up)
		}
		if !strings.Contains(logs.String(), "calendar: pop-up") {
			t.Fatal("the pop-up was not logged")
		}
		if got := strings.Contains(logs.String(), "Dentist"); got == kept {
			t.Errorf("words kept %v: logged %v, want %v:\n%s", kept, got, !kept, logs.String())
		}
	}
}
