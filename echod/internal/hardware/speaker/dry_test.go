package speaker

import (
	"testing"
	"time"
)

// Skips minutes apart are each in the log, a storm of them is a line a minute, and no underrun is left out
// of the counts.
func TestUnderrunsAreLoggedAtMostOnceAMinute(t *testing.T) {
	var l dryLog
	start := time.Unix(1000, 0)
	for i := range 5 {
		l.rendered(time.Duration(i+1) * time.Millisecond)
		l.rendered(0)
		since, longest, ok := l.underrun(start.Add(time.Duration(i) * 8 * time.Minute))
		if !ok || since != 1 || longest != time.Duration(i+1)*time.Millisecond {
			t.Fatalf("skip %d: logged %v, since %d, longest %v", i+1, ok, since, longest)
		}
	}

	start = start.Add(time.Hour)
	const each = 70 * time.Millisecond
	n, lines, counted := int(10*time.Minute/each), 0, 0
	for i := range n {
		if since, _, ok := l.underrun(start.Add(time.Duration(i) * each)); ok {
			lines++
			counted += since
		}
	}
	if lines != 10 {
		t.Errorf("%d lines for a 10 minute storm, want 10", lines)
	}
	if counted+l.since != n {
		t.Errorf("%d of %d underruns counted", counted+l.since, n)
	}
}
