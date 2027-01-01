package zigbee

import (
	"sync"
	"time"
)

// budget keeps a kind of log line to so many in a window, whatever knocks on the port or however often a
// client comes and goes: the log is on the device's flash.
type budget struct {
	most   int
	window time.Duration

	mu    sync.Mutex
	since time.Time
	said  int
	held  int
}

// take is whether to log now, and how many lines were held back before this one.
func (b *budget) take() (ok bool, held int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if b.since.IsZero() || now.Sub(b.since) >= b.window {
		b.since, b.said = now, 0
	}
	if b.said >= b.most {
		b.held++
		return false, 0
	}
	b.said++
	held, b.held = b.held, 0
	return true, held
}
