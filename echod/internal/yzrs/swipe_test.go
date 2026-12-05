package yzrs

import "testing"

// Phase 3A: a vertical swipe scrolls the timeline only where the timeline is.
func TestTimelineAt(t *testing.T) {
	for _, tc := range []struct {
		mode, x, y int
		want       bool
	}{
		{ModeClock, 700, 200, true},  // right rail
		{ModeClock, 300, 200, false}, // the clock
		{ModeClock, 700, 440, false}, // the newer / older buttons
		{ModeMuse, 300, 200, true},   // MUSE body
		{ModeMuse, 300, 440, false},  // tabs and buttons
		{ModeVoice, 700, 200, false}, // VOICE has no timeline
	} {
		if got := TimelineAt(tc.mode, tc.x, tc.y); got != tc.want {
			t.Fatalf("mode %d at %d,%d: %v, want %v", tc.mode, tc.x, tc.y, got, tc.want)
		}
	}
}

// A scrolled-back timeline stays on its post when new posts arrive on top.
func TestScrollIndexFollowsTheAnchor(t *testing.T) {
	posts := func(ids ...string) []Post {
		out := make([]Post, len(ids))
		for i, id := range ids {
			out[i] = Post{ID: id}
		}
		return out
	}
	old := posts("p0", "p1", "p2", "p3")
	if got := ScrollIndex(old, "p2", 2); got != 2 {
		t.Fatalf("got %d", got)
	}
	newer := posts("n1", "n0", "p0", "p1", "p2", "p3")
	if got := ScrollIndex(newer, "p2", 2); got != 4 {
		t.Fatalf("after two new posts: %d, want 4", got)
	}
	// The anchored post is gone: the old index stays, within the list.
	if got := ScrollIndex(posts("a", "b", "c"), "p2", 2); got != 2 {
		t.Fatalf("gone: %d", got)
	}
	if got := ScrollIndex(posts("a"), "p2", 5); got != 0 {
		t.Fatalf("clamped: %d", got)
	}
	if got := ScrollIndex(nil, "", 3); got != 0 {
		t.Fatalf("empty: %d", got)
	}
}
