package libraries

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// A dial still connecting when its library is dropped (edited or removed) is closed, not pooled: it
// used the old settings. The caller is told to try again, and the next acquire dials afresh.
func TestPoolDropDiscardsDialInFlight(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var dials, closed atomic.Int32
	conn := fakeConnector{connect: func(ctx context.Context, lib Library) (Share, error) {
		if dials.Add(1) == 1 {
			close(entered)
			<-release
		}
		return &fakeShare{close: func() error { closed.Add(1); return nil }}, nil
	}}
	p := newConnPool(conn, time.Minute, nil)
	defer p.closeAll()
	lib := Library{ID: "lib1", Host: "old.example", Share: "media"}

	errc := make(chan error, 1)
	go func() {
		e, err := p.acquire(context.Background(), lib)
		if err == nil {
			p.release(e, false)
		}
		errc <- err
	}()
	<-entered
	p.drop(lib.ID)
	close(release)

	if err := <-errc; !errors.Is(err, errLibraryChanged) {
		t.Fatalf("acquire across a drop = %v, want errLibraryChanged", err)
	}
	if got := closed.Load(); got != 1 {
		t.Fatalf("stale connections closed = %d, want 1", got)
	}
	p.mu.Lock()
	_, pooled := p.conns[lib.ID]
	p.mu.Unlock()
	if pooled {
		t.Fatal("a connection dialed before the drop was pooled")
	}

	lib.Host = "new.example"
	e, err := p.acquire(context.Background(), lib)
	if err != nil {
		t.Fatalf("acquire after the drop: %v", err)
	}
	p.release(e, false)
	if got := dials.Load(); got != 2 {
		t.Fatalf("dials = %d, want 2", got)
	}
}
