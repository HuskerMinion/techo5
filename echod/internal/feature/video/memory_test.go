//go:build !dot && !panel

package video

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Video's memory goes back once video has stopped for freeAfter, once for a run of ends, and not
// while a video plays.
func TestFreeAfterVideoStops(t *testing.T) {
	var n atomic.Int32
	f := &Feature{freeAfter: 50 * time.Millisecond, freeOS: func() { n.Add(1) }, setMemLimit: func(int64) int64 { return 0 }}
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

// The hand-back sets an idle memory limit; a video's start puts back the one from before, once, and a
// second hand-back before any start keeps that one as the one to put back.
func TestIdleLimitLiftedByStart(t *testing.T) {
	const before = int64(1) << 40
	cur := before
	var sets []int64
	f := &Feature{freeOS: func() {}, capEvery: time.Hour, setMemLimit: func(n int64) int64 {
		prev := cur
		if n >= 0 {
			cur = n
			sets = append(sets, n)
		}
		return prev
	}}
	f.freeIfIdle()
	f.freeIfIdle()
	if cur == before || cur < idleHeadroom || len(sets) != 2 {
		t.Fatalf("after hand-backs: limit %d, sets %v", cur, sets)
	}
	f.mu.Lock()
	f.liftIdleLimit()
	f.liftIdleLimit() // a second start: nothing more
	f.mu.Unlock()
	if cur != before || len(sets) != 3 {
		t.Fatalf("after a start: limit %d, want %d; sets %v", cur, before, sets)
	}

	// A video that started before the hand-back took the lock keeps its room.
	f.mu.Lock()
	f.cur = &session{}
	f.mu.Unlock()
	f.freeIfIdle()
	if cur != before || len(sets) != 3 {
		t.Fatalf("limited while a video plays: limit %d, sets %v", cur, sets)
	}
}

// While idle the limit follows what echod really uses: raised when that grows into it, the one from
// before once it would pass that, and a tighter limit set otherwise is never loosened.
func TestIdleLimitFollowsUse(t *testing.T) {
	var mu sync.Mutex
	cur := int64(1) << 40
	limit := func(n int64) int64 {
		mu.Lock()
		defer mu.Unlock()
		prev := cur
		if n >= 0 {
			cur = n
		}
		return prev
	}
	get := func() int64 { mu.Lock(); defer mu.Unlock(); return cur }
	var need atomic.Int64
	f := &Feature{freeOS: func() {}, capEvery: 20 * time.Millisecond, needNow: need.Load, setMemLimit: limit}
	f.freeIfIdle()
	set := get()
	if set >= 1<<40 {
		t.Fatal("no idle limit")
	}
	need.Store(set + 8<<20)
	waitFor(t, func() bool { return get() == set+8<<20 }, "raised to what is used")
	need.Store(1 << 41)
	waitFor(t, func() bool { return get() == 1<<40 }, "the limit from before, once use passes it")
	f.mu.Lock()
	capped := f.capped
	f.mu.Unlock()
	if capped {
		t.Fatal("still limited after the lift")
	}

	limit(1 << 20) // tighter than any idle limit, set otherwise
	f.freeIfIdle()
	if got := get(); got != 1<<20 {
		t.Fatalf("a tighter limit was loosened to %d", got)
	}
}

// The measure reads: the runtime knows every class it asks for.
func TestIdleNeedReads(t *testing.T) {
	if n := idleNeed(); n <= 0 {
		t.Fatalf("idleNeed = %d", n)
	}
}

func waitFor(t *testing.T, ok func() bool, what string) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never " + what)
}

// A seek's wait for its next stream is still video: nothing is handed back or limited while it waits,
// and the wait ending without a stream hands back after freeAfter.
func TestNoHandBackDuringSeekWait(t *testing.T) {
	var n atomic.Int32
	var sets atomic.Int32
	f := &Feature{freeAfter: 30 * time.Millisecond, freeOS: func() { n.Add(1) }, capEvery: time.Hour,
		setMemLimit: func(v int64) int64 {
			if v >= 0 {
				sets.Add(1)
			}
			return 1 << 40
		}}
	f.mu.Lock()
	f.wait = &streamWait{id: 7}
	f.mu.Unlock()
	f.freeIfIdle()
	if n.Load() != 0 || sets.Load() != 0 {
		t.Fatalf("during a seek's wait: handed back %d, limits set %d", n.Load(), sets.Load())
	}
	f.StopID(7)
	time.Sleep(300 * time.Millisecond)
	if n.Load() != 1 || sets.Load() != 1 {
		t.Fatalf("after the wait ended: handed back %d, limits set %d", n.Load(), sets.Load())
	}
	f.mu.Lock()
	f.liftIdleLimit()
	f.mu.Unlock()
}
