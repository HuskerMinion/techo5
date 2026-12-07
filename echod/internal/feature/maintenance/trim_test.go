package maintenance

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func withStubTrimFS(t *testing.T, fn func(string) (uint64, error)) {
	t.Helper()
	old := trimFS
	trimFS = fn
	t.Cleanup(func() { trimFS = old })
}

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// Quiet hours (02:00-05:00 local), clock set, idle, and at most once per week.
func TestTrimDue(t *testing.T) {
	at := func(day, h, m int) time.Time {
		return time.Date(2026, 12, day, h, m, 0, 0, time.Local)
	}
	cases := []struct {
		now  time.Time
		last time.Time
		busy bool
		want bool
		why  string
	}{
		{at(7, 2, 0), time.Time{}, false, true, "window opens, never trimmed"},
		{at(7, 4, 59), time.Time{}, false, true, "window's last minute"},
		{at(7, 5, 0), time.Time{}, false, false, "window closed"},
		{at(7, 1, 59), time.Time{}, false, false, "before window"},
		{at(7, 14, 0), time.Time{}, false, false, "afternoon"},
		{time.Date(2010, 1, 1, 3, 0, 0, 0, time.Local), time.Time{}, false, false, "clock not set"},
		{at(7, 3, 0), time.Time{}, true, false, "device busy"},
		{at(7, 3, 15), at(7, 3, 0), false, false, "trimmed earlier tonight"},
		{at(14, 2, 59), at(7, 3, 0), false, false, "one minute short of a week"},
		{at(14, 3, 0), at(7, 3, 0), false, true, "one week later"},
		{at(7, 3, 0), at(8, 3, 0), false, true, "last trim in the future"},
		{at(7, 14, 0), at(8, 3, 0), false, false, "last trim in the future outside quiet hours"},
	}
	for _, c := range cases {
		if got := trimDue(c.now, c.last, c.busy); got != c.want {
			t.Errorf("%s: trimDue = %v, want %v", c.why, got, c.want)
		}
	}
}

// A busy device defers trim to a later tick the same night; once trimmed, it waits a full week
// before running again and logs bytes and duration.
func TestTrimmerRetriesWhenBusyThenWaitsAWeek(t *testing.T) {
	buf := captureSlog(t)

	now := time.Date(2026, 12, 7, 2, 0, 0, 0, time.Local)
	isBusy := true
	var calls int
	var gotPath string
	var saved []time.Time

	withStubTrimFS(t, func(path string) (uint64, error) {
		calls++
		gotPath = path
		now = now.Add(1120 * time.Millisecond)
		return 3_100_348_416, nil
	})

	tr := &trimmer{
		now:  func() time.Time { return now },
		busy: func(time.Time) bool { return isBusy },
		save: func(at time.Time) error { saved = append(saved, at); return nil },
		path: trimPath,
	}

	// Busy at 02:00 and 02:15: skipped, nothing saved.
	if tr.step() {
		t.Fatal("trimmed while busy at 02:00")
	}
	now = time.Date(2026, 12, 7, 2, 15, 0, 0, time.Local)
	if tr.step() {
		t.Fatal("trimmed while busy at 02:15")
	}
	if calls != 0 || len(saved) != 0 {
		t.Fatalf("while busy: calls=%d saved=%d, want 0", calls, len(saved))
	}

	// Idle at 02:30: trims once and persists the timestamp.
	isBusy = false
	runAt := time.Date(2026, 12, 7, 2, 30, 0, 0, time.Local)
	now = runAt
	if !tr.step() {
		t.Fatal("did not trim when idle at 02:30")
	}
	if calls != 1 || gotPath != "/data" {
		t.Fatalf("calls=%d path=%q, want 1 and /data", calls, gotPath)
	}
	if len(saved) != 1 || !saved[0].Equal(runAt) {
		t.Fatalf("saved = %v, want [%v]", saved, runAt)
	}
	line := buf.String()
	if !strings.Contains(line, "flash: trimmed the free space") ||
		!strings.Contains(line, "bytes=3100348416") ||
		!strings.Contains(line, "duration=1.12s") {
		t.Errorf("log = %q, want message with bytes and duration", line)
	}

	// Later that night, the next night, and 15 minutes shy of a week: skipped.
	for _, next := range []time.Time{
		time.Date(2026, 12, 7, 2, 45, 0, 0, time.Local),
		time.Date(2026, 12, 8, 3, 0, 0, 0, time.Local),
		time.Date(2026, 12, 14, 2, 15, 0, 0, time.Local),
	} {
		now = next
		if tr.step() {
			t.Errorf("trimmed again too soon at %v", next)
		}
	}
	if calls != 1 {
		t.Fatalf("calls before a week = %d, want 1", calls)
	}

	// Exactly a week later: trims again.
	now = time.Date(2026, 12, 14, 2, 30, 0, 0, time.Local)
	if !tr.step() || calls != 2 {
		t.Fatalf("one week later: calls=%d, want 2", calls)
	}
}

// An unsupported or failing ioctl logs once and waits a full week rather than retrying in a loop.
func TestTrimmerErrorLogsOnceAndWaitsAWeek(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"EOPNOTSUPP", unix.EOPNOTSUPP},
		{"ENOTTY", unix.ENOTTY},
		{"EINVAL", unix.EINVAL},
		{"generic", errors.New("i/o error")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			buf := captureSlog(t)

			now := time.Date(2026, 12, 7, 2, 0, 0, 0, time.Local)
			var calls int
			var saved []time.Time

			withStubTrimFS(t, func(string) (uint64, error) {
				calls++
				return 0, c.err
			})

			tr := &trimmer{
				now:  func() time.Time { return now },
				busy: func(time.Time) bool { return false },
				save: func(at time.Time) error { saved = append(saved, at); return nil },
				path: trimPath,
			}

			if !tr.step() {
				t.Fatal("first attempt did not run")
			}
			if calls != 1 || len(saved) != 1 {
				t.Fatalf("first attempt: calls=%d saved=%d, want 1 each", calls, len(saved))
			}
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			if len(lines) != 1 || lines[0] == "" {
				t.Fatalf("expected 1 log line, got %q", buf.String())
			}

			// Later ticks the same night and subsequent nights within the week must not retry.
			for _, next := range []time.Time{
				time.Date(2026, 12, 7, 2, 15, 0, 0, time.Local),
				time.Date(2026, 12, 7, 4, 45, 0, 0, time.Local),
				time.Date(2026, 12, 8, 2, 0, 0, 0, time.Local),
				time.Date(2026, 12, 13, 4, 0, 0, 0, time.Local),
			} {
				now = next
				if tr.step() {
					t.Errorf("retried after error at %v", next)
				}
			}
			if calls != 1 {
				t.Fatalf("calls within a week of error = %d, want 1", calls)
			}
			if got := strings.Split(strings.TrimSpace(buf.String()), "\n"); len(got) != 1 {
				t.Fatalf("logged again within the week: %q", buf.String())
			}

			// Next week it tries again.
			now = time.Date(2026, 12, 14, 2, 0, 0, 0, time.Local)
			if !tr.step() || calls != 2 {
				t.Fatalf("one week after error: calls=%d, want 2", calls)
			}
		})
	}
}

// Even if persisting the last trim timestamp fails, the in-memory timestamp still holds off the
// next attempt for a week so the job never loops.
func TestTrimmerDoesNotLoopWhenSaveFails(t *testing.T) {
	_ = captureSlog(t)

	now := time.Date(2026, 12, 7, 2, 0, 0, 0, time.Local)
	var calls int
	withStubTrimFS(t, func(string) (uint64, error) {
		calls++
		return 1024, nil
	})

	tr := &trimmer{
		now:  func() time.Time { return now },
		busy: func(time.Time) bool { return false },
		save: func(time.Time) error { return errors.New("read-only") },
		path: trimPath,
	}

	if !tr.step() || calls != 1 {
		t.Fatalf("first attempt: calls=%d, want 1", calls)
	}
	now = time.Date(2026, 12, 7, 2, 15, 0, 0, time.Local)
	if tr.step() || calls != 1 {
		t.Fatalf("retried 15m later despite in-memory last: calls=%d", calls)
	}
	now = time.Date(2026, 12, 14, 2, 0, 0, 0, time.Local)
	if !tr.step() || calls != 2 {
		t.Fatalf("one week later: calls=%d, want 2", calls)
	}
}
