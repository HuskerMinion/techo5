package mic

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"
)

// An open that fails the same way every 30 s is a warning once an hour, and another trouble in between
// is still said at once.
func TestOpeningTroubleIsAWarningOnceAnHour(t *testing.T) {
	at := time.Unix(1000, 0)
	var got []slog.Level
	o := opening{now: func() time.Time { return at },
		log: func(_ context.Context, l slog.Level, _ string, _ ...any) { got = append(got, l) }}
	for range 120 { // an hour, short of its last try
		o.warn("refused", "rate", 48000, "err", errors.New("busy"))
		at = at.Add(30 * time.Second)
	}
	if n := count(got, slog.LevelWarn); n != 1 || len(got) != 120 {
		t.Fatalf("%d warnings in %d lines, want 1 in 120", n, len(got))
	}
	got = nil
	o.warn("refused", "rate", 48000, "err", errors.New("busy")) // the hour is over
	o.warn("refused", "rate", 16000, "err", errors.New("busy"))
	o.error("mixer", "err", errors.New("gone"))
	o.error("mixer", "err", errors.New("gone"))
	if want := []slog.Level{slog.LevelWarn, slog.LevelWarn, slog.LevelError, slog.LevelDebug}; !slices.Equal(got, want) {
		t.Fatalf("levels %v, want %v", got, want)
	}
	at = at.Add(2 * openLogEvery)
	o.warn("new")
	if len(o.told) != 1 {
		t.Fatalf("%d lines remembered, want only the new one", len(o.told))
	}
}

func count(l []slog.Level, want slog.Level) (n int) {
	for _, v := range l {
		if v == want {
			n++
		}
	}
	return n
}

// Android's audio service is stopped for the capture device once an hour at most, however often the
// start is tried.
func TestAndroidsAudioIsStoppedOnceAnHour(t *testing.T) {
	s, at, stops := New(), time.Unix(1000, 0), 0
	for range 240 { // two hours of tries
		if s.stopDue(at) {
			stops++
		}
		at = at.Add(30 * time.Second)
	}
	if stops != 2 {
		t.Fatalf("stopped %d times in two hours, want 2", stops)
	}
}
