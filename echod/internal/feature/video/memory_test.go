//go:build !dot && !panel

package video

import (
	"sync/atomic"
	"testing"
	"time"
)

// Video's memory goes back once video has stopped for freeAfter, once for a run of ends, and not
// while a video plays.
func TestFreeAfterVideoStops(t *testing.T) {
	var n atomic.Int32
	f := &Feature{freeAfter: 50 * time.Millisecond, freeOS: func() { n.Add(1) }}
	f.scheduleFree()
	f.scheduleFree() // a seek's end and the next: one wait
	time.Sleep(10 * time.Millisecond)
	f.scheduleFree()
	time.Sleep(300 * time.Millisecond)
	if got := n.Load(); got != 1 {
		t.Fatalf("handed back %d times, want 1", got)
	}

	f.mu.Lock()
	f.cur = &session{}
	f.mu.Unlock()
	f.scheduleFree()
	time.Sleep(300 * time.Millisecond)
	if got := n.Load(); got != 1 {
		t.Fatalf("handed back while a video plays (%d)", got)
	}
}
