package led

import (
	"context"
	"testing"
	"time"
)

func shownColor(ring *Ring) Color {
	ring.mu.Lock()
	defer ring.mu.Unlock()
	if len(ring.last) < 3 {
		return Color{}
	}
	return Color{R: ring.last[0], G: ring.last[1], B: ring.last[2]}
}

func TestAdaptiveScalesEachFrameAndRedrawsAStillOne(t *testing.T) {
	ring := &Ring{absent: true}
	if err := ring.SetAdaptive(true, 0.5); err != nil {
		t.Fatal(err)
	}
	if err := ring.SetAll(Color{R: 200, G: 100}); err != nil {
		t.Fatal(err)
	}
	if got, want := shownColor(ring), (Color{R: 100, G: 50}); got != want {
		t.Errorf("at 0.5: %v, want %v", got, want)
	}
	for _, change := range []struct {
		on    bool
		level float64
		want  Color
	}{
		{true, 0.1, Color{R: 20, G: 10}},
		{true, 1, Color{R: 200, G: 100}},
		{false, 0.1, Color{R: 200, G: 100}},
	} {
		if err := ring.SetAdaptive(change.on, change.level); err != nil {
			t.Fatal(err)
		}
		if got := shownColor(ring); got != change.want {
			t.Errorf("on %v at %v: %v, want %v", change.on, change.level, got, change.want)
		}
	}
}

func TestAdaptiveKeepsALitSegmentLitAndADarkOneDark(t *testing.T) {
	ring := &Ring{absent: true}
	if err := ring.SetAdaptive(true, 0.04); err != nil {
		t.Fatal(err)
	}
	for _, segment := range []struct{ in, want Color }{
		{Color{R: 10, G: 5}, Color{R: 1}},
		{Color{G: 4, B: 9}, Color{B: 1}},
		{Color{}, Color{}},
	} {
		if err := ring.SetAll(segment.in); err != nil {
			t.Fatal(err)
		}
		if got := shownColor(ring); got != segment.want {
			t.Errorf("%v shows %v, want %v", segment.in, got, segment.want)
		}
	}
}

// Quiet hours do not dim an adaptive ring again, and content with its own brightness is not scaled.
func TestAdaptiveReplacesQuietHoursExceptForOwnBrightness(t *testing.T) {
	ring := &Ring{absent: true}
	driver := NewDriver(ring)
	driver.quiet = func() bool { return true }
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() { defer close(finished); _ = driver.Run(ctx) }()
	defer func() { cancel(); <-finished }()

	shows := func(what string, want Color) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for shownColor(ring) != want {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %v, want %v", what, shownColor(ring), want)
			}
			time.Sleep(time.Millisecond)
		}
	}

	if err := driver.SetAdaptive(true, 0.5); err != nil {
		t.Fatal(err)
	}
	notice := driver.Claim(PriorityNotice)
	notice.Paint(Solid(Color{R: 200}))
	shows("a notice in quiet hours", Color{R: 100})

	notice.Show(Content{Frame: Solid(Color{B: 200}), OwnBrightness: true})
	shows("own brightness", Color{B: 200})

	notice.Paint(Solid(Color{G: 200}))
	shows("adaptive again", Color{G: 100})
}
