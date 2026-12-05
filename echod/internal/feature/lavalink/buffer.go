package lavalink

import (
	"io"
	"sync"
)

// mostBuffered is how far the download may run ahead of the decoder. A song fits whole, so a long
// pause cannot cost it its connection; a longer mix waits for room.
const mostBuffered = 32 << 20

// buffer takes a download as fast as it comes and hands it on as fast as it is played.
type buffer struct {
	mu     sync.Mutex
	more   *sync.Cond
	data   []byte
	err    error // why no more is coming
	closed bool
}

// fill reads from in until it ends, in a goroutine of its own, and closes it.
func fill(in io.ReadCloser) *buffer {
	b := &buffer{}
	b.more = sync.NewCond(&b.mu)
	go func() {
		defer in.Close()
		part := make([]byte, 64<<10)
		for {
			n, err := in.Read(part)
			b.mu.Lock()
			for len(b.data) > mostBuffered && !b.closed {
				b.more.Wait()
			}
			if b.closed {
				b.mu.Unlock()
				return
			}
			b.data = append(b.data, part[:n]...)
			b.err = err
			b.more.Broadcast()
			b.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return b
}

func (b *buffer) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for len(b.data) == 0 && b.err == nil && !b.closed {
		b.more.Wait()
	}
	switch {
	case b.closed:
		return 0, io.ErrClosedPipe
	case len(b.data) == 0:
		return 0, b.err
	}
	n := copy(p, b.data)
	b.data = b.data[n:]
	b.more.Broadcast()
	return n, nil
}

// Close lets go of the download and of whoever waits on it.
func (b *buffer) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed, b.data = true, nil
	b.more.Broadcast()
	return nil
}
