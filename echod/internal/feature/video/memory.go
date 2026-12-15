//go:build !dot && !panel

package video

import (
	"log/slog"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"time"
)

// Handing a video's memory back once video has stopped.
//
// A video's frames (about 2 MB each at the panel's size) and the demuxer's packets come from Go's
// heap, which keeps what it grew to: echod sat at about 210 MB after a hardware video against 121 MB
// after a restart (desk unit, 2026-12-14), which left the Browser add-on under its start check. Once
// no video has played for freeAfter, the collector runs and what it frees goes back to the system
// at once instead of when the runtime gets to it. Every seek and tap ends a session, so the wait
// starts again at each end, and nothing runs while a video plays.
//
// Handed back is not kept back: idle, the collector lets the heap grow to twice what it holds before
// it collects, and returns the rest only slowly, so echod crept from 46 MB held after a hand-back to
// 106 MB with no video at all (desk unit, 2026-12-15), and the Browser's start check looks at what
// is free. So the hand-back also sets a soft memory limit of what echod holds then plus idleHeadroom,
// and the next video to start lifts it before its first frame: playback has all the room it had.

// freeAfter is how long video must have stopped before its memory is handed back.
const freeAfter = 15 * time.Second

// idleHeadroom is how far above what it holds after a hand-back echod's memory may grow while no
// video plays before the collector works to keep it there. Soft: past it the collector runs more
// often (at most half the cores' time, the runtime's own cap), nothing fails.
const idleHeadroom = 24 << 20

// idleCheckEvery is how often, while the idle limit holds, it is measured again and raised if what
// echod really uses has grown into it (an add-on starting, speech, Home Assistant), so the collector
// is never left running flat out to hold a limit below what is live.
const idleCheckEvery = 30 * time.Second

// scheduleFree (re)starts the wait after a session ends.
func (f *Feature) scheduleFree() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.freeTimer != nil {
		f.freeTimer.Stop()
	}
	after := freeAfter
	if f.freeAfter > 0 {
		after = f.freeAfter
	}
	f.freeTimer = time.AfterFunc(after, f.freeIfIdle)
}

// freeIfIdle hands the heap's free memory back when no video plays. A seek's wait for its next stream
// is video still playing: the stream comes within seconds and would lift the limit at once, so nothing
// is handed back until the wait has ended (StopID schedules the hand-back again) or a stream after it.
func (f *Feature) freeIfIdle() {
	f.mu.Lock()
	idle := f.cur == nil && f.wait == nil
	free := f.freeOS
	f.mu.Unlock()
	if !idle {
		return // its end schedules another
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if free == nil {
		free = debug.FreeOSMemory
	}
	free()
	runtime.ReadMemStats(&after)
	// What the limit counts: all the runtime has mapped and not given back, stacks and its own
	// bookkeeping too, not just the heap.
	limit := int64(after.Sys-after.HeapReleased) + idleHeadroom
	f.mu.Lock()
	capped := f.cur == nil && f.wait == nil // a video that started meanwhile keeps its room
	if capped && !f.capped {
		f.capPrev = f.setLimit()(-1) // -1 reads it
	}
	if capped && f.capPrev <= limit {
		capped = false // a limit set otherwise (GOMEMLIMIT) is as tight already: it stays
		f.liftIdleLimit()
	}
	if capped {
		f.setLimit()(limit)
		f.capped, f.capLimit, f.capGCs = true, limit, gcCycles()
		f.capGen++
		f.armIdleCheck(f.capGen)
	}
	f.mu.Unlock()
	limitMB := int64(0) // none: a video started meanwhile
	if capped {
		limitMB = limit >> 20
	}
	slog.Info("video: memory handed back", "heap_in_use_mb", after.HeapInuse>>20,
		"held_before_mb", (before.HeapSys-before.HeapReleased)>>20, "held_after_mb", (after.HeapSys-after.HeapReleased)>>20,
		"idle_limit_mb", limitMB)
}

// liftIdleLimit puts back the memory limit there was before a hand-back set one, for a video about to
// start. Under f.mu, as the hand-back sets it, so a start cannot be capped after it.
func (f *Feature) liftIdleLimit() {
	if !f.capped {
		return
	}
	f.setLimit()(f.capPrev)
	f.capped = false
	f.capGen++ // a check under way finds the limit gone
	if f.capCheck != nil {
		f.capCheck.Stop()
	}
	// How hard the collector worked to hold the limit, to size idleHeadroom from the log.
	slog.Info("video: idle memory limit lifted", "collections_while_limited", gcCycles()-f.capGCs)
}

// armIdleCheck runs the next check of idle limit gen. Under f.mu.
func (f *Feature) armIdleCheck(gen uint64) {
	if f.capCheck != nil {
		f.capCheck.Stop()
	}
	every := idleCheckEvery
	if f.capEvery > 0 {
		every = f.capEvery
	}
	f.capCheck = time.AfterFunc(every, func() { f.checkIdleLimit(gen) })
}

// checkIdleLimit raises idle limit gen to what echod now uses plus idleHeadroom if that has grown
// past it, and checks again later; a limit lifted or replaced meanwhile is left alone.
func (f *Feature) checkIdleLimit(gen uint64) {
	need := idleNeed() + idleHeadroom
	if f.needNow != nil {
		need = f.needNow()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.capped || f.capGen != gen {
		return
	}
	if need > f.capLimit {
		if need >= f.capPrev {
			f.liftIdleLimit() // grown past the limit there was before: that one again
			return
		}
		f.setLimit()(need)
		f.capLimit = need
		slog.Info("video: idle memory limit raised", "limit_mb", need>>20, "collections_while_limited", gcCycles()-f.capGCs)
	}
	f.armIdleCheck(gen)
}

// idleNeed is what the runtime holds that the limit counts if the heap held only what is live: all
// it has mapped and not given back, less the heap's spans, plus the live heap.
func idleNeed() int64 {
	s := []metrics.Sample{
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/unused:bytes"},
		{Name: "/memory/classes/heap/free:bytes"},
		{Name: "/gc/heap/live:bytes"},
	}
	metrics.Read(s)
	var v [6]int64
	for i := range s {
		if s[i].Value.Kind() != metrics.KindUint64 {
			return 0 // unknown: never raises
		}
		v[i] = int64(s[i].Value.Uint64())
	}
	return v[0] - v[1] - v[2] - v[3] - v[4] + v[5]
}

// setLimit is debug.SetMemoryLimit, or the tests' stand-in.
func (f *Feature) setLimit() func(int64) int64 {
	if f.setMemLimit != nil {
		return f.setMemLimit
	}
	return memLimit
}

// memLimit sets the process's memory limit; the tests put a stand-in here so a hand-back in one
// test's Feature never limits the rest of the test binary.
var memLimit = debug.SetMemoryLimit

// gcCycles is how many collections have run, without stopping the world as ReadMemStats does.
func gcCycles() uint64 {
	s := []metrics.Sample{{Name: "/gc/cycles/total:gc-cycles"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return s[0].Value.Uint64()
}
