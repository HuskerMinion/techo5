package api

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	proto "github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/android/logd"
)

type sentLog struct {
	level proto.LogLevel
	text  string
}

type fakeLogs struct {
	mu   sync.Mutex
	sent []sentLog
}

func (f *fakeLogs) LogsSubscribed() bool { return true }

func (f *fakeLogs) Log(level proto.LogLevel, line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentLog{level, line})
}

func (f *fakeLogs) snapshot() []sentLog {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentLog(nil), f.sent...)
}

// A full buffer waiting for its first subscriber arrives as one INFO line of drops and then the lines,
// with no warning per line (#871); a gap after that is still a warning.
func TestBacklogDropsAreOneInfoLine(t *testing.T) {
	lines := make(chan logd.Line, 300)
	for i := 0; i < 256; i++ {
		lines <- logd.Line{Level: slog.LevelInfo, Text: "line", Dropped: 1}
	}
	f := &fakeLogs{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go pipeLines(ctx, lines, func() logSender { return f })

	waitFor(t, func() bool { return len(f.snapshot()) >= 257 })
	sent := f.snapshot()
	if sent[0].level != proto.LogLevel_LOG_LEVEL_INFO || !strings.HasPrefix(sent[0].text, "256 older log lines") {
		t.Fatalf("first line = %v %q, want one INFO line counting 256 drops", sent[0].level, sent[0].text)
	}
	for _, s := range sent[1:] {
		if s.level == proto.LogLevel_LOG_LEVEL_WARN {
			t.Fatalf("a warning in the backlog: %q", s.text)
		}
	}

	lines <- logd.Line{Level: slog.LevelInfo, Text: "live", Dropped: 3}
	waitFor(t, func() bool { return len(f.snapshot()) >= 259 })
	sent = f.snapshot()
	if got := sent[257]; got.level != proto.LogLevel_LOG_LEVEL_WARN || got.text != "3 log lines dropped" {
		t.Fatalf("live gap = %v %q, want a warning", got.level, got.text)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
