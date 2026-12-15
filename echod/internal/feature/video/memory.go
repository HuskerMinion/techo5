//go:build !dot && !panel

package video

import (
	"log/slog"
	"runtime"
	"runtime/debug"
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

// freeAfter is how long video must have stopped before its memory is handed back.
const freeAfter = 15 * time.Second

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

// freeIfIdle hands the heap's free memory back when no video plays.
func (f *Feature) freeIfIdle() {
	f.mu.Lock()
	idle := f.cur == nil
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
	slog.Info("video: memory handed back", "heap_in_use_mb", after.HeapInuse>>20,
		"held_before_mb", (before.HeapSys-before.HeapReleased)>>20, "held_after_mb", (after.HeapSys-after.HeapReleased)>>20)
}
