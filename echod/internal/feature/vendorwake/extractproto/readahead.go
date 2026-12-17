package extractproto

import (
	"container/list"
	"errors"
	"fmt"
	"io"
	"sync"
)

// Child-side read cache for the range channel.
//
// The readers in package extract ask for small pieces (a block update file is read 4 KiB at a
// time, in passes over the whole system.new.dat), and every RangeClient.ReadAt is at least one
// round trip on fd 3 that counts against the parent's request cap. A Show 5 2nd gen's 1.4 GB
// update took over half a million 4 KiB reads, far past DefaultMaxTotalRequests, so the confined
// helper failed where the in-process path (behind rangefeed's own cache) succeeded.
//
// ReadAheadReaderAt keeps a small LRU of aligned blocks and, when misses run in order, fetches
// a growing run of blocks in one request (64 KiB doubling to 1 MiB). Scattered reads cost at
// most one block each. Memory is bounded at readAheadCacheBlocks blocks (2 MiB).
const (
	readAheadBlockSize   = 64 << 10
	readAheadMaxRun      = 16 // blocks in one sequential fetch (1 MiB)
	readAheadCacheBlocks = 32 // blocks kept (2 MiB); at least readAheadMaxRun
)

// ReadAheadReaderAt is an io.ReaderAt over r (size bytes) with a bounded block cache and
// sequential read-ahead. It is safe for concurrent use; reads are serialized.
type ReadAheadReaderAt struct {
	r    io.ReaderAt
	size int64

	mu       sync.Mutex
	blocks   map[int64]*list.Element
	lru      *list.List // front = most recent; values are *readAheadBlock
	lastMiss int64      // last block index fetched by the previous miss
	run      int        // blocks fetched by the previous miss
}

type readAheadBlock struct {
	idx  int64
	data []byte
}

// NewReadAheadReaderAt wraps r, a source of size bytes. A negative size disables caching and
// every read goes straight to r.
func NewReadAheadReaderAt(r io.ReaderAt, size int64) *ReadAheadReaderAt {
	return &ReadAheadReaderAt{
		r:        r,
		size:     size,
		blocks:   make(map[int64]*list.Element, readAheadCacheBlocks),
		lru:      list.New(),
		lastMiss: -2,
	}
}

// ReadAt implements io.ReaderAt.
func (c *ReadAheadReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("%w: negative read offset %d", ErrProtocol, off)
	}
	if c.size < 0 {
		return c.r.ReadAt(p, off)
	}
	if len(p) == 0 {
		return 0, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	total := 0
	for total < len(p) {
		cur := off + int64(total)
		if cur >= c.size {
			return total, io.EOF
		}
		idx := cur / readAheadBlockSize
		blk, err := c.block(idx)
		if err != nil {
			return total, err
		}
		inBlk := cur - idx*readAheadBlockSize
		if inBlk >= int64(len(blk.data)) {
			// Only the file's last block is short, and cur < size keeps us inside it.
			return total, io.ErrUnexpectedEOF
		}
		total += copy(p[total:], blk.data[inBlk:])
	}
	return total, nil
}

func (c *ReadAheadReaderAt) block(idx int64) (*readAheadBlock, error) {
	if el, ok := c.blocks[idx]; ok {
		c.lru.MoveToFront(el)
		return el.Value.(*readAheadBlock), nil
	}

	run := 1
	if idx == c.lastMiss+1 && c.run > 0 {
		run = c.run * 2
		if run > readAheadMaxRun {
			run = readAheadMaxRun
		}
	}
	start := idx * readAheadBlockSize
	end := start + int64(run)*readAheadBlockSize
	if end > c.size {
		end = c.size
	}
	buf := make([]byte, end-start)
	n, err := c.r.ReadAt(buf, start)
	if n < len(buf) {
		if err == nil || errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	// A full read may still report io.EOF at the end of the source.
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}

	got := int((end - start + readAheadBlockSize - 1) / readAheadBlockSize)
	c.lastMiss = idx + int64(got) - 1
	c.run = run

	var first *readAheadBlock
	for i := 0; i < got; i++ {
		lo := i * readAheadBlockSize
		hi := lo + readAheadBlockSize
		if hi > len(buf) {
			hi = len(buf)
		}
		// A copy, not a subslice: a surviving block must not keep its whole run's buffer (up to
		// 1 MiB) alive, or the cache's byte cap would not hold.
		b := &readAheadBlock{idx: idx + int64(i), data: append([]byte(nil), buf[lo:hi]...)}
		if i == 0 {
			first = b
		}
		if el, ok := c.blocks[b.idx]; ok {
			c.lru.Remove(el)
		}
		c.blocks[b.idx] = c.lru.PushFront(b)
	}
	// Keep the requested block most recent so eviction below never drops it first.
	c.lru.MoveToFront(c.blocks[idx])
	for c.lru.Len() > readAheadCacheBlocks {
		old := c.lru.Back()
		c.lru.Remove(old)
		delete(c.blocks, old.Value.(*readAheadBlock).idx)
	}
	return first, nil
}
