package serve

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"
)

// feed holds a slow-changing value's event state, under its own mu: at most one event each every,
// the latest of that stretch held back and sent when it passes, and one the same as the last sent
// skipped.
type feed[T any] struct {
	mu   sync.Mutex
	last []byte // the value last sent
	at   time.Time
	held *T // the latest since, waiting for the pause to pass
	wait *time.Timer
	gen  uint64 // the timer's own number: one that fired after it was stopped finds another and does nothing
}

// changed sends v now, holds it until every has passed since the last send, or skips it when it is
// the same as what was last sent.
func (f *feed[T]) changed(v T, every time.Duration, now func() time.Time, emit func(T)) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	t := now()
	f.mu.Lock()
	if f.held == nil && bytes.Equal(b, f.last) {
		f.mu.Unlock()
		return
	}
	if f.wait == nil && (f.at.IsZero() || t.Sub(f.at) >= every) {
		f.last, f.at = b, t
		f.mu.Unlock()
		emit(v)
		return
	}
	held := v
	f.held = &held
	if f.wait == nil {
		f.gen++
		gen := f.gen
		f.wait = time.AfterFunc(max(every-t.Sub(f.at), 0), func() { f.flush(gen, now, emit) })
	}
	f.mu.Unlock()
}

// flush sends the value held back for the pause, unless it came back to what was sent or this wait
// was replaced after forget.
func (f *feed[T]) flush(gen uint64, now func() time.Time, emit func(T)) {
	f.mu.Lock()
	if f.wait == nil || f.gen != gen {
		// stopped by forget after it fired, perhaps with another wait armed since: that one is not ours
		f.mu.Unlock()
		return
	}
	held := f.held
	f.held, f.wait = nil, nil
	if held == nil {
		f.mu.Unlock()
		return
	}
	b, err := json.Marshal(*held)
	if err != nil || bytes.Equal(b, f.last) {
		f.mu.Unlock()
		return
	}
	f.last, f.at = b, now()
	f.mu.Unlock()
	emit(*held)
}

// forget drops the value last sent and cancels any waiting timer.
func (f *feed[T]) forget() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last, f.at = nil, time.Time{}
	f.held = nil
	if f.wait != nil {
		f.wait.Stop()
		f.wait = nil
	}
}
