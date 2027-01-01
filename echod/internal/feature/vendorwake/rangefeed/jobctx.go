package rangefeed

import (
	"context"
	"sync"
	"time"
)

// A job's time is up at its JobTimeout only when it has stopped reading the file. One still reading
// goes on, a JobProgressWindow at a time, while each window brings more bytes, up to JobMaxTimeout:
// an Echo Show's block-based update file is read through a few times, about 2.5 GB for a 1.2 GB file,
// which over a slow Wi-Fi takes longer than 20 minutes though it never stalls (#866).

// jobContext is a job's context: it ends as a timeout (context.DeadlineExceeded) when its time is up,
// as canceled when cancel is called, and as its parent does. Deadline is its hard end.
type jobContext struct {
	context.Context // the parent, bounded by the hard end

	done chan struct{}
	mu   sync.Mutex
	err  error
}

func (c *jobContext) Done() <-chan struct{} { return c.done }

func (c *jobContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *jobContext) end(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = err
		close(c.done)
	}
}

// newJobContext starts a job's clock: base is its time, max its hard end (no longer than base when
// smaller), window how often it must have read more of the file (fetched, a running total) to go on
// past base.
func newJobContext(parent context.Context, base, max, window time.Duration, fetched func() int64) (context.Context, context.CancelFunc) {
	if max <= base || window <= 0 || fetched == nil {
		return context.WithTimeout(parent, base)
	}
	hard, hardCancel := context.WithTimeout(parent, max)
	c := &jobContext{Context: hard, done: make(chan struct{})}
	start := time.Now()
	go func() {
		defer hardCancel()
		tick := time.NewTicker(window)
		defer tick.Stop()
		last := fetched()
		for {
			select {
			case <-c.done:
				return
			case <-hard.Done():
				c.end(hard.Err())
				return
			case <-tick.C:
				now := fetched()
				moved := now != last
				last = now
				if time.Since(start) >= base && !moved {
					c.end(context.DeadlineExceeded)
					return
				}
			}
		}
	}()
	return c, func() { c.end(context.Canceled) }
}
