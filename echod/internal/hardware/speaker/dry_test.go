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
		at := start.Add(time.Duration(i) * 8 * time.Minute)
		l.rendered(at.Add(-2*time.Second), time.Duration(i+1)*time.Millisecond)
		l.rendered(at.Add(-time.Second), 0)
		since, longest, ok := l.underrun(at)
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

// A slow render long before an underrun is not said to be of it, whether or not others came between.
func TestAnOldSlowRenderIsNotTheUnderruns(t *testing.T) {
	start := time.Unix(1000, 0)
	var l dryLog
	l.rendered(start, time.Second)
	if _, longest, _ := l.underrun(start.Add(time.Hour)); longest != 0 {
		t.Errorf("nothing rendered since: %v", longest)
	}
	l = dryLog{}
	l.rendered(start, time.Second)
	l.rendered(start.Add(time.Hour), time.Millisecond)
	if _, longest, _ := l.underrun(start.Add(time.Hour)); longest != time.Millisecond {
		t.Errorf("longest %v, want the late 1ms", longest)
	}
}
