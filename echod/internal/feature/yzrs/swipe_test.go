//go:build !dot && !spot

package yzrs

import (
	"testing"
	"time"

	core "github.com/HuskerMinion/techo5/echod/internal/yzrs"
)

// Phase 3A: swipes scroll only on the timeline, stay on their post when new posts
// arrive, and go back to the newest after a quiet minute.
func TestSwipeScrollsTheTimeline(t *testing.T) {
	now := time.Now()
	f := &Feature{sample: core.SampleTimeline(now)}
	if len(f.sample) < 5 {
		t.Fatalf("sample has %d posts", len(f.sample))
	}
	if f.Swipe(300, 200, 1) {
		t.Fatal("the clock took a swipe")
	}
	if !f.Swipe(700, 200, 1) || !f.Swipe(700, 200, 1) || f.scroll != 2 || f.scrollID != f.sample[2].ID {
		t.Fatalf("rail: scroll %d", f.scroll)
	}
	kept := f.scrollID
	f.sample = append([]core.Post{{ID: "NEW"}}, f.sample...)
	if got := core.ScrollIndex(f.sample, f.scrollID, f.scroll); f.sample[got].ID != kept {
		t.Fatal("a new post moved the timeline")
	}
	f.Swipe(700, 200, -1)
	if f.scrollID != f.sample[2].ID {
		t.Fatalf("down from the kept post: %q", f.scrollID)
	}
	f.Swipe(700, 200, -1)
	f.Swipe(700, 200, -1)
	if f.scroll != 0 || f.scrollID != "" {
		t.Fatalf("newest: %d %q", f.scroll, f.scrollID)
	}
	f.Swipe(700, 200, 1)
	f.scrolledAt = time.Now().Add(-scrollHold - time.Second)
	f.Swipe(700, 200, 1)
	if f.scroll != 1 {
		t.Fatalf("after a quiet minute the swipe starts from the newest: %d", f.scroll)
	}
	if scrollHold != 60*time.Second {
		t.Fatal("hold is not 60 seconds")
	}
	f.mode = core.ModeVoice
	if f.Swipe(700, 200, 1) {
		t.Fatal("VOICE took a swipe")
	}
	f.mode = core.ModeMuse
	if !f.Swipe(300, 200, 1) {
		t.Fatal("MUSE body refused")
	}
}
