package video

import (
	"testing"
	"time"
)

func TestPTSSeen(t *testing.T) {
	p := newPTSSeen()
	ms := func(v int) time.Duration { return time.Duration(v) * time.Millisecond }
	// B-frame order: times out of order but each new.
	for _, v := range []int{0, 100, 33, 66, 200, 133, 166} {
		if p.repeat(ms(v)) {
			t.Fatalf("%d ms taken for a repeat", v)
		}
	}
	// An overlapping re-append: the same times again go.
	for _, v := range []int{133, 166, 200} {
		if !p.repeat(ms(v)) {
			t.Fatalf("%d ms not taken for a repeat", v)
		}
	}
	if p.repeat(ms(233)) {
		t.Fatal("a new time taken for a repeat")
	}
	// Old times are forgotten past ptsSeenKeep, and the set stays bounded.
	for i := 0; i < 2*ptsSeenKeep; i++ {
		p.repeat(ms(1000 + i))
	}
	if p.repeat(ms(0)) {
		t.Fatal("a time long past is still remembered")
	}
	if len(p.set) > ptsSeenKeep || p.n != ptsSeenKeep {
		t.Fatalf("set %d, n %d: not bounded", len(p.set), p.n)
	}
}
