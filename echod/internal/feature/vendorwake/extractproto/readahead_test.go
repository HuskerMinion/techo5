package extractproto

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"net"
	"sync"
	"testing"
)

type countingSource struct {
	r     io.ReaderAt
	mu    sync.Mutex
	calls int
	bytes int64
	fail  error // returned for any read at or past failAt
	at    int64
}

func (c *countingSource) ReadAt(p []byte, off int64) (int, error) {
	c.mu.Lock()
	c.calls++
	c.bytes += int64(len(p))
	c.mu.Unlock()
	if c.fail != nil && off+int64(len(p)) > c.at {
		return 0, c.fail
	}
	return c.r.ReadAt(p, off)
}

func readAheadTestData(n int) []byte {
	data := make([]byte, n)
	rng := rand.New(rand.NewSource(1))
	rng.Read(data)
	return data
}

func TestReadAheadMatchesSource(t *testing.T) {
	// Not a multiple of the block size, so the last block is short.
	data := readAheadTestData(5*readAheadBlockSize + 12345)
	size := int64(len(data))
	ra := NewReadAheadReaderAt(&countingSource{r: bytes.NewReader(data)}, size)

	rng := rand.New(rand.NewSource(2))
	for i := 0; i < 5000; i++ {
		off := rng.Int63n(size + 100)
		n := rng.Intn(3*readAheadBlockSize) + 1
		got := make([]byte, n)
		gotN, gotErr := ra.ReadAt(got, off)

		want := make([]byte, n)
		wantN, wantErr := bytes.NewReader(data).ReadAt(want, off)
		if gotN != wantN || !bytes.Equal(got[:gotN], want[:wantN]) {
			t.Fatalf("ReadAt(len %d, off %d) = %d bytes, want %d (or bytes differ)", n, off, gotN, wantN)
		}
		if (gotErr == nil) != (wantErr == nil) || (wantErr != nil && !errors.Is(gotErr, io.EOF)) {
			t.Fatalf("ReadAt(len %d, off %d) err = %v, want %v", n, off, gotErr, wantErr)
		}
	}
}

// A sequential scan in 4 KiB reads, as the block update reader does, takes a handful of range
// requests per MiB instead of 256, and fetches little more than it reads.
func TestReadAheadSequentialScanFewRequests(t *testing.T) {
	data := readAheadTestData(64 << 20)
	src := &countingSource{r: bytes.NewReader(data)}
	ra := NewReadAheadReaderAt(src, int64(len(data)))

	for pass := 0; pass < 2; pass++ {
		buf := make([]byte, 4096)
		for off := int64(0); off < int64(len(data)); off += int64(len(buf)) {
			if _, err := ra.ReadAt(buf, off); err != nil {
				t.Fatalf("pass %d ReadAt(%d): %v", pass, off, err)
			}
			if !bytes.Equal(buf, data[off:off+int64(len(buf))]) {
				t.Fatalf("pass %d bytes differ at %d", pass, off)
			}
		}
	}
	// 128 MiB read: 32768 reads of 4 KiB; with 1 MiB runs that is about 128 requests.
	if src.calls > 160 {
		t.Fatalf("range requests = %d for two 64 MiB scans, want at most 160", src.calls)
	}
	if src.bytes > 2*int64(len(data))+readAheadMaxRun*readAheadBlockSize {
		t.Fatalf("fetched %d bytes for %d read", src.bytes, 2*len(data))
	}
}

// Scattered reads fetch one block each, never a full run.
func TestReadAheadScatteredReadsFetchOneBlock(t *testing.T) {
	data := readAheadTestData(256 * readAheadBlockSize)
	src := &countingSource{r: bytes.NewReader(data)}
	ra := NewReadAheadReaderAt(src, int64(len(data)))

	buf := make([]byte, 512)
	for i := int64(0); i < 100; i++ {
		off := ((i * 37) % 256) * readAheadBlockSize * 2 % int64(len(data))
		if _, err := ra.ReadAt(buf, off+100); err != nil {
			t.Fatalf("ReadAt: %v", err)
		}
	}
	if src.bytes > int64(src.calls)*readAheadBlockSize {
		t.Fatalf("scattered reads fetched %d bytes in %d requests, want at most one block each", src.bytes, src.calls)
	}
}

func TestReadAheadCacheIsBounded(t *testing.T) {
	data := readAheadTestData(200 * readAheadBlockSize)
	ra := NewReadAheadReaderAt(&countingSource{r: bytes.NewReader(data)}, int64(len(data)))
	buf := make([]byte, 4096)
	for off := int64(0); off < int64(len(data)); off += 4096 {
		if _, err := ra.ReadAt(buf, off); err != nil {
			t.Fatalf("ReadAt: %v", err)
		}
		if ra.lru.Len() > readAheadCacheBlocks || len(ra.blocks) != ra.lru.Len() {
			t.Fatalf("cache holds %d blocks (map %d), want at most %d", ra.lru.Len(), len(ra.blocks), readAheadCacheBlocks)
		}
	}
}

func TestReadAheadErrors(t *testing.T) {
	data := readAheadTestData(4 * readAheadBlockSize)
	boom := errors.New("range channel closed")

	t.Run("source error passes through and is not cached", func(t *testing.T) {
		src := &countingSource{r: bytes.NewReader(data), fail: boom, at: 2 * readAheadBlockSize}
		ra := NewReadAheadReaderAt(src, int64(len(data)))
		buf := make([]byte, 100)
		if _, err := ra.ReadAt(buf, 0); err != nil {
			t.Fatalf("ReadAt(0): %v", err)
		}
		if _, err := ra.ReadAt(buf, 3*readAheadBlockSize); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want the source's error", err)
		}
		src.fail = nil
		if _, err := ra.ReadAt(buf, 3*readAheadBlockSize); err != nil {
			t.Fatalf("ReadAt after the source recovers: %v", err)
		}
	})

	t.Run("short source is not padded", func(t *testing.T) {
		// The source claims more bytes than it has.
		ra := NewReadAheadReaderAt(bytes.NewReader(data[:readAheadBlockSize]), int64(len(data)))
		buf := make([]byte, 100)
		if _, err := ra.ReadAt(buf, 2*readAheadBlockSize); !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			t.Fatalf("err = %v, want an EOF error", err)
		}
	})

	t.Run("negative offset", func(t *testing.T) {
		ra := NewReadAheadReaderAt(bytes.NewReader(data), int64(len(data)))
		if _, err := ra.ReadAt(make([]byte, 1), -1); !errors.Is(err, ErrProtocol) {
			t.Fatalf("err = %v, want ErrProtocol", err)
		}
	})

	t.Run("unknown size reads straight through", func(t *testing.T) {
		src := &countingSource{r: bytes.NewReader(data)}
		ra := NewReadAheadReaderAt(src, -1)
		buf := make([]byte, 10)
		if n, err := ra.ReadAt(buf, 5); n != 10 || err != nil || !bytes.Equal(buf, data[5:15]) {
			t.Fatalf("ReadAt = %d, %v", n, err)
		}
		if src.bytes != 10 {
			t.Fatalf("fetched %d bytes, want 10", src.bytes)
		}
	})
}

// End to end over the real channel: a 4 KiB sequential scan of a source far larger than
// DefaultMaxTotalRequests reads would allow stays well inside the parent's request cap.
func TestReadAheadOverRangeChannelStaysUnderRequestCap(t *testing.T) {
	data := readAheadTestData(96 << 20)
	parentEnd, childEnd := net.Pipe()
	defer parentEnd.Close()
	defer childEnd.Close()

	const maxReqs = 512
	srvErr := make(chan error, 1)
	go func() {
		srvErr <- ServeRangesWithOptions(t.Context(), parentEnd, bytes.NewReader(data), int64(len(data)), nil, ServeRangesOptions{
			MaxTotalRequests:    maxReqs,
			MaxTotalServedBytes: 4 * int64(len(data)),
		})
	}()

	ra := NewReadAheadReaderAt(NewRangeClient(childEnd, int64(len(data))), int64(len(data)))
	buf := make([]byte, 4096)
	for off := int64(0); off < int64(len(data)); off += 4096 {
		if _, err := ra.ReadAt(buf, off); err != nil {
			t.Fatalf("ReadAt(%d): %v (24576 reads of 4 KiB against a %d request cap)", off, err, maxReqs)
		}
	}
	_ = childEnd.Close()
	if err := <-srvErr; err != nil {
		t.Fatalf("ServeRanges: %v", err)
	}
}

// A cached block owns its bytes: it does not keep the run buffer it was read with alive.
func TestReadAheadBlocksOwnTheirBytes(t *testing.T) {
	src := bytes.Repeat([]byte{7}, 4*readAheadBlockSize)
	c := NewReadAheadReaderAt(bytes.NewReader(src), int64(len(src)))
	b, err := c.block(0)
	if err != nil {
		t.Fatal(err)
	}
	if cap(b.data) != len(b.data) || len(b.data) > readAheadBlockSize {
		t.Fatalf("block holds %d bytes with capacity %d, want its own %d", len(b.data), cap(b.data), readAheadBlockSize)
	}
}
