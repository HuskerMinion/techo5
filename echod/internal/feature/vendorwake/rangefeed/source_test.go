package rangefeed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
)

type reqRecord struct {
	off int64
	n   int64
}

type fakeTransport struct {
	data []byte

	mu   sync.Mutex
	reqs []reqRecord
	hook func(ctx context.Context, off, n int64) ([]byte, error)
}

func (f *fakeTransport) Request(ctx context.Context, off, n int64) ([]byte, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, reqRecord{off: off, n: n})
	hook := f.hook
	f.mu.Unlock()

	if hook != nil {
		return hook(ctx, off, n)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if off >= int64(len(f.data)) {
		return []byte{}, nil
	}
	end := off + n
	if end > int64(len(f.data)) {
		end = int64(len(f.data))
	}
	out := make([]byte, end-off)
	copy(out, f.data[off:end])
	return out, nil
}

func (f *fakeTransport) requests() []reqRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]reqRecord, len(f.reqs))
	copy(out, f.reqs)
	return out
}

func makeTestBytes(n int) []byte {
	out := make([]byte, n)
	var x uint64 = 0x9e3779b97f4a7c15
	for i := range out {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		out[i] = byte(x)
	}
	return out
}

func TestNewSourceValidation(t *testing.T) {
	tr := &fakeTransport{}

	if _, err := NewSource(context.Background(), nil, 100, Options{}); !errors.Is(err, ErrFormat) {
		t.Fatalf("nil transport: got %v, want ErrFormat", err)
	}
	if _, err := NewSource(context.Background(), tr, -1, Options{}); !errors.Is(err, ErrFormat) {
		t.Fatalf("negative size: got %v, want ErrFormat", err)
	}
	if _, err := NewSource(context.Background(), tr, MaxFileSize+1, Options{}); !errors.Is(err, ErrLimit) {
		t.Fatalf("size > MaxFileSize: got %v, want ErrLimit", err)
	}
	// Exactly 4 GiB must be accepted without allocating 4 GiB.
	big, err := NewSource(context.Background(), tr, MaxFileSize, Options{})
	if err != nil {
		t.Fatalf("size == MaxFileSize: unexpected error: %v", err)
	}
	if big.Size() != MaxFileSize {
		t.Fatalf("big.Size() = %d, want %d", big.Size(), MaxFileSize)
	}

	badOpts := []struct {
		name string
		opts Options
	}{
		{"negative block size", Options{BlockSize: -1}},
		{"negative max coalesce", Options{MaxCoalesce: -1}},
		{"negative cache bytes", Options{CacheBytes: -1}},
		{"negative max fetch", Options{MaxFetchBytes: -1}},
		{"negative max fetch multiple", Options{MaxFetchMultiple: -1}},
		{"overflowing max fetch multiple", Options{MaxFetchMultiple: math.MaxInt64}},
		{"negative timeout", Options{RequestTimeout: -time.Second}},
		{"block size > max coalesce limit", Options{BlockSize: DefaultMaxCoalesce + 1}},
		{"max coalesce > limit", Options{MaxCoalesce: DefaultMaxCoalesce + 1}},
		{"max coalesce < block size", Options{BlockSize: 8192, MaxCoalesce: 4096}},
		{"cache > DefaultCacheHigh", Options{CacheBytes: DefaultCacheHigh + 1}},
	}
	for _, tc := range badOpts {
		if _, err := NewSource(context.Background(), tr, 4096, tc.opts); !errors.Is(err, ErrLimit) {
			t.Errorf("%s: got %v, want ErrLimit", tc.name, err)
		}
	}

	// Zero-byte file never queries transport.
	empty, err := NewSource(context.Background(), tr, 0, Options{})
	if err != nil {
		t.Fatalf("zero-byte source: %v", err)
	}
	if empty.Size() != 0 {
		t.Fatalf("empty.Size() = %d, want 0", empty.Size())
	}
	buf := make([]byte, 8)
	n, err := empty.ReadAt(buf, 0)
	if n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("empty ReadAt: got (%d, %v), want (0, io.EOF)", n, err)
	}
	n, err = empty.ReadAt(nil, 0)
	if n != 0 || err != nil {
		t.Fatalf("empty zero-len ReadAt: got (%d, %v), want (0, nil)", n, err)
	}
	if _, err := empty.ReadAt(buf, -1); !errors.Is(err, ErrFormat) {
		t.Fatalf("negative offset: got %v, want ErrFormat", err)
	}
	if got := len(tr.requests()); got != 0 {
		t.Fatalf("zero-byte source issued %d requests, want 0", got)
	}

	// Nil receiver guards must not panic.
	var nilSrc *Source
	if nilSrc.Size() != 0 || nilSrc.Fetched() != 0 {
		t.Fatalf("nil Source reported non-zero stats")
	}
	if _, err := nilSrc.ReadAt(buf, 0); !errors.Is(err, ErrFormat) {
		t.Fatalf("nil Source ReadAt: got %v, want ErrFormat", err)
	}
}

func TestSourceRandomAndSequentialReadahead(t *testing.T) {
	const blk = int64(4096)
	data := makeTestBytes(int(8*blk + 333))

	// Random reads across unaligned offsets, block boundaries, and EOF.
	rtr := &fakeTransport{data: data}
	rsrc, err := NewSource(context.Background(), rtr, int64(len(data)), Options{
		BlockSize:   blk,
		MaxCoalesce: 4 * blk,
		CacheBytes:  16 * blk,
	})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}

	offsets := []struct {
		off int64
		len int
	}{
		{int64(len(data)) - 50, 100}, // crosses EOF
		{17, 128},
		{4090, 20}, // crosses block 0->1
		{5*blk + 7, int(3*blk - 10)},
		{0, 1},
		{int64(len(data)), 16}, // at EOF
	}
	for _, tc := range offsets {
		got := make([]byte, tc.len)
		n, err := rsrc.ReadAt(got, tc.off)
		if tc.off >= int64(len(data)) {
			if n != 0 || !errors.Is(err, io.EOF) {
				t.Fatalf("ReadAt(%d, %d): got (%d, %v), want (0, io.EOF)", tc.off, tc.len, n, err)
			}
			continue
		}
		wantEnd := tc.off + int64(tc.len)
		wantEOF := false
		if wantEnd > int64(len(data)) {
			wantEnd = int64(len(data))
			wantEOF = true
		}
		want := data[tc.off:wantEnd]
		if n != len(want) {
			t.Fatalf("ReadAt(%d, %d): n=%d, want %d", tc.off, tc.len, n, len(want))
		}
		if wantEOF != errors.Is(err, io.EOF) {
			t.Fatalf("ReadAt(%d, %d): err=%v, wantEOF=%v", tc.off, tc.len, err, wantEOF)
		}
		if !bytes.Equal(got[:n], want) {
			t.Fatalf("ReadAt(%d, %d): data mismatch", tc.off, tc.len)
		}
	}

	// Sequential reads should trigger single-request readahead of the next block.
	str := &fakeTransport{data: data}
	ssrc, err := NewSource(context.Background(), str, int64(len(data)), Options{
		BlockSize:   blk,
		MaxCoalesce: 4 * blk,
		CacheBytes:  16 * blk,
	})
	if err != nil {
		t.Fatalf("NewSource seq: %v", err)
	}

	buf := make([]byte, blk)
	for i := int64(0); i < 4; i++ {
		n, err := ssrc.ReadAt(buf, i*blk)
		if err != nil || n != int(blk) {
			t.Fatalf("seq read %d: got (%d, %v)", i, n, err)
		}
		if !bytes.Equal(buf, data[i*blk:(i+1)*blk]) {
			t.Fatalf("seq read %d: data mismatch", i)
		}
	}

	// Expected requests:
	//   read 0 -> [0, 4096)        (first read, not sequential yet)
	//   read 1 -> [4096, 8192)     (block 1 + readahead block 2)
	//   read 2 -> cache hit!
	//   read 3 -> [12288, 8192)    (block 3 + readahead block 4)
	wantReqs := []reqRecord{
		{off: 0, n: blk},
		{off: blk, n: 2 * blk},
		{off: 3 * blk, n: 2 * blk},
	}
	gotReqs := str.requests()
	if len(gotReqs) != len(wantReqs) {
		t.Fatalf("seq requests = %+v, want %+v", gotReqs, wantReqs)
	}
	for i := range wantReqs {
		if gotReqs[i] != wantReqs[i] {
			t.Fatalf("seq request[%d] = %+v, want %+v", i, gotReqs[i], wantReqs[i])
		}
	}
}

func TestSourceCoalescing(t *testing.T) {
	const blk = int64(4096)
	data := makeTestBytes(int(8 * blk))

	// A single 6-block read with MaxCoalesce=4*blk splits into [0, 4*blk) + [4*blk, 2*blk).
	tr1 := &fakeTransport{data: data}
	src1, err := NewSource(context.Background(), tr1, int64(len(data)), Options{
		BlockSize:   blk,
		MaxCoalesce: 4 * blk,
		CacheBytes:  16 * blk,
	})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	got := make([]byte, 6*blk)
	if n, err := src1.ReadAt(got, 0); err != nil || n != len(got) {
		t.Fatalf("ReadAt 6 blocks: got (%d, %v)", n, err)
	}
	if !bytes.Equal(got, data[:6*blk]) {
		t.Fatalf("6-block read mismatch")
	}
	want1 := []reqRecord{
		{off: 0, n: 4 * blk},
		{off: 4 * blk, n: 2 * blk},
	}
	if gotReqs := tr1.requests(); len(gotReqs) != len(want1) || gotReqs[0] != want1[0] || gotReqs[1] != want1[1] {
		t.Fatalf("coalesced requests = %+v, want %+v", gotReqs, want1)
	}

	// Pre-caching block 2 forces a 0..4 read to skip block 2 instead of re-fetching it.
	tr2 := &fakeTransport{data: data}
	src2, err := NewSource(context.Background(), tr2, int64(len(data)), Options{
		BlockSize:   blk,
		MaxCoalesce: 4 * blk,
		CacheBytes:  16 * blk,
	})
	if err != nil {
		t.Fatalf("NewSource 2: %v", err)
	}
	one := make([]byte, blk)
	if _, err := src2.ReadAt(one, 2*blk); err != nil {
		t.Fatalf("pre-cache block 2: %v", err)
	}
	five := make([]byte, 5*blk)
	if _, err := src2.ReadAt(five, 0); err != nil {
		t.Fatalf("read blocks 0..4: %v", err)
	}
	if !bytes.Equal(five, data[:5*blk]) {
		t.Fatalf("blocks 0..4 mismatch")
	}
	want2 := []reqRecord{
		{off: 2 * blk, n: blk},
		{off: 0, n: 2 * blk},
		{off: 3 * blk, n: 2 * blk},
	}
	got2 := tr2.requests()
	if len(got2) != len(want2) {
		t.Fatalf("split-around-cache requests = %+v, want %+v", got2, want2)
	}
	for i := range want2 {
		if got2[i] != want2[i] {
			t.Fatalf("split-around-cache request[%d] = %+v, want %+v", i, got2[i], want2[i])
		}
	}
}

func TestSourceLRUEviction(t *testing.T) {
	const blk = int64(4096)
	data := makeTestBytes(int(4 * blk))
	tr := &fakeTransport{data: data}
	src, err := NewSource(context.Background(), tr, int64(len(data)), Options{
		BlockSize:   blk,
		MaxCoalesce: 4 * blk,
		CacheBytes:  2 * blk, // holds 2 blocks
	})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}

	buf := make([]byte, blk)
	readBlk := func(b int64) {
		t.Helper()
		if _, err := src.ReadAt(buf, b*blk); err != nil {
			t.Fatalf("ReadAt block %d: %v", b, err)
		}
		if !bytes.Equal(buf, data[b*blk:(b+1)*blk]) {
			t.Fatalf("block %d mismatch", b)
		}
	}

	readBlk(0) // miss -> cache: [0]
	readBlk(2) // miss (non-seq) -> cache: [2, 0]
	readBlk(0) // hit -> promotes 0 -> cache: [0, 2]
	readBlk(3) // miss (non-seq because lastBlk was 0) -> evicts 2 -> cache: [3, 0]
	readBlk(0) // hit!
	readBlk(2) // miss (was evicted) -> evicts 3 -> cache: [2, 0]

	want := []reqRecord{
		{off: 0, n: blk},
		{off: 2 * blk, n: blk},
		{off: 3 * blk, n: blk},
		{off: 2 * blk, n: blk},
	}
	got := tr.requests()
	if len(got) != len(want) {
		t.Fatalf("LRU requests = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("LRU request[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSourceDefaultCacheCapMemory(t *testing.T) {
	orig := availableMemory
	t.Cleanup(func() { availableMemory = orig })

	tr := &fakeTransport{}

	availableMemory = func() (int64, bool) { return 2 << 30, true }
	sHigh, err := NewSource(context.Background(), tr, 4096, Options{})
	if err != nil {
		t.Fatalf("NewSource high: %v", err)
	}
	if sHigh.cacheCap != DefaultCacheHigh {
		t.Fatalf("high mem cacheCap = %d, want %d", sHigh.cacheCap, DefaultCacheHigh)
	}

	availableMemory = func() (int64, bool) { return LowMemoryThreshold - 1, true }
	sLow, err := NewSource(context.Background(), tr, 4096, Options{})
	if err != nil {
		t.Fatalf("NewSource low: %v", err)
	}
	if sLow.cacheCap != DefaultCacheLow {
		t.Fatalf("low mem cacheCap = %d, want %d", sLow.cacheCap, DefaultCacheLow)
	}

	availableMemory = func() (int64, bool) { return 0, false }
	sUnknown, err := NewSource(context.Background(), tr, 4096, Options{})
	if err != nil {
		t.Fatalf("NewSource unknown: %v", err)
	}
	if sUnknown.cacheCap != DefaultCacheLow {
		t.Fatalf("unknown mem cacheCap = %d, want %d", sUnknown.cacheCap, DefaultCacheLow)
	}

	// Verify /proc/meminfo parsing directly.
	cases := []struct {
		name   string
		input  string
		want   int64
		wantOK bool
	}{
		{
			name:   "MemAvailable preferred",
			input:  "MemTotal:        2048000 kB\nMemFree:          100000 kB\nMemAvailable:    1600000 kB\n",
			want:   1600000 << 10,
			wantOK: true,
		},
		{
			name:   "MemFree fallback",
			input:  "MemTotal:        1024000 kB\nMemFree:          500000 kB\n",
			want:   500000 << 10,
			wantOK: true,
		},
		{
			name:   "malformed",
			input:  "MemAvailable:    notanumber kB\n",
			want:   0,
			wantOK: false,
		},
		{
			name:   "empty",
			input:  "",
			want:   0,
			wantOK: false,
		},
	}
	for _, tc := range cases {
		got, ok := parseMeminfoAvailable(strings.NewReader(tc.input))
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("%s: got (%d, %v), want (%d, %v)", tc.name, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestSourceShortReplies(t *testing.T) {
	const blk = int64(4096)
	data := makeTestBytes(int(2*blk + 100))

	// Mid-file short reply is a protocol error.
	trShort := &fakeTransport{
		data: data,
		hook: func(ctx context.Context, off, n int64) ([]byte, error) {
			return data[off : off+n-1], nil
		},
	}
	srcShort, err := NewSource(context.Background(), trShort, int64(len(data)), Options{BlockSize: blk})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	if _, err := srcShort.ReadAt(make([]byte, 16), 0); !errors.Is(err, ErrFormat) {
		t.Fatalf("mid-file short reply: got %v, want ErrFormat", err)
	}
	if srcShort.Fetched() != 0 {
		t.Fatalf("failed fetch should roll back Fetched, got %d", srcShort.Fetched())
	}

	// EOF-tail short reply (fewer bytes than declared size) is also a protocol error.
	trShortEOF := &fakeTransport{
		data: data,
		hook: func(ctx context.Context, off, n int64) ([]byte, error) {
			return data[off : off+n-10], nil
		},
	}
	srcShortEOF, err := NewSource(context.Background(), trShortEOF, int64(len(data)), Options{BlockSize: blk})
	if err != nil {
		t.Fatalf("NewSource EOF short: %v", err)
	}
	if _, err := srcShortEOF.ReadAt(make([]byte, 100), 2*blk); !errors.Is(err, ErrFormat) {
		t.Fatalf("EOF short reply: got %v, want ErrFormat", err)
	}

	// Exact-length tail reply paired with io.EOF is valid at EOF.
	trExactEOF := &fakeTransport{
		data: data,
		hook: func(ctx context.Context, off, n int64) ([]byte, error) {
			out := make([]byte, n)
			copy(out, data[off:off+n])
			return out, io.EOF
		},
	}
	srcExactEOF, err := NewSource(context.Background(), trExactEOF, int64(len(data)), Options{BlockSize: blk})
	if err != nil {
		t.Fatalf("NewSource exact EOF: %v", err)
	}
	tail := make([]byte, 100)
	n, err := srcExactEOF.ReadAt(tail, 2*blk)
	if err != nil || n != 100 || !bytes.Equal(tail, data[2*blk:]) {
		t.Fatalf("exact tail with io.EOF: got (%d, %v)", n, err)
	}
	// The same io.EOF mid-file must NOT be ignored.
	if _, err := srcExactEOF.ReadAt(make([]byte, 16), 0); !errors.Is(err, io.EOF) {
		t.Fatalf("mid-file io.EOF: got %v, want io.EOF", err)
	}
}

func TestSourceOversizeReply(t *testing.T) {
	const blk = int64(4096)
	data := makeTestBytes(int(2 * blk))
	tr := &fakeTransport{
		data: data,
		hook: func(ctx context.Context, off, n int64) ([]byte, error) {
			return make([]byte, n+1), nil
		},
	}
	src, err := NewSource(context.Background(), tr, int64(len(data)), Options{BlockSize: blk})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	if _, err := src.ReadAt(make([]byte, 16), 0); !errors.Is(err, ErrFormat) {
		t.Fatalf("oversize reply: got %v, want ErrFormat", err)
	}
	if src.Fetched() != 0 {
		t.Fatalf("oversize reply should roll back Fetched, got %d", src.Fetched())
	}
}

func TestSourceFetchLimit(t *testing.T) {
	const blk = int64(4096)
	data := makeTestBytes(int(4 * blk)) // 16 KiB -> default 5x limit = 80 KiB (20 blocks)
	tr := &fakeTransport{data: data}
	src, err := NewSource(context.Background(), tr, int64(len(data)), Options{
		BlockSize:   blk,
		MaxCoalesce: 4 * blk,
		CacheBytes:  blk, // 1 block -> alternating reads always miss
	})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}

	buf := make([]byte, 64)
	for i := 0; i < 20; i++ {
		off := int64(0)
		if i%2 == 1 {
			off = 2 * blk
		}
		if _, err := src.ReadAt(buf, off); err != nil {
			t.Fatalf("read %d unexpectedly failed: %v", i, err)
		}
	}
	if src.Fetched() != 20*blk {
		t.Fatalf("Fetched() = %d, want %d", src.Fetched(), 20*blk)
	}
	_, err = src.ReadAt(buf, 0)
	if !errors.Is(err, ErrLimit) || !errors.Is(err, extract.ErrLimit) {
		t.Fatalf("21st read: got %v, want ErrLimit (shared with extract.ErrLimit)", err)
	}

	// Sequential readahead must not trip ErrLimit when the demanded block fits.
	trRA := &fakeTransport{data: data}
	srcRA, err := NewSource(context.Background(), trRA, int64(len(data)), Options{
		BlockSize:     blk,
		MaxCoalesce:   4 * blk,
		CacheBytes:    4 * blk,
		MaxFetchBytes: 2 * blk,
	})
	if err != nil {
		t.Fatalf("NewSource RA budget: %v", err)
	}
	if _, err := srcRA.ReadAt(make([]byte, blk), 0); err != nil {
		t.Fatalf("block 0: %v", err)
	}
	if _, err := srcRA.ReadAt(make([]byte, blk), blk); err != nil {
		t.Fatalf("block 1 should fit budget without speculative readahead tripping ErrLimit: %v", err)
	}
}

func TestSourceSlowAndHungReply(t *testing.T) {
	const blk = int64(4096)
	var fetchedCalls atomic.Int32
	tr := &fakeTransport{
		hook: func(ctx context.Context, off, n int64) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	src, err := NewSource(context.Background(), tr, 2*blk, Options{
		BlockSize:      blk,
		RequestTimeout: 40 * time.Millisecond,
		OnFetch: func(fetched, size int64) {
			fetchedCalls.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}

	_, err = src.ReadAt(make([]byte, 32), 0)
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hung reply: got %v, want ErrTimeout wrapping context.DeadlineExceeded", err)
	}
	if fetchedCalls.Load() != 0 {
		t.Fatalf("OnFetch should not fire on failed fetch, got %d calls", fetchedCalls.Load())
	}
}

func TestSourceCancel(t *testing.T) {
	const blk = int64(4096)
	started := make(chan struct{})
	tr := &fakeTransport{
		hook: func(ctx context.Context, off, n int64) ([]byte, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	src, err := NewSource(ctx, tr, 2*blk, Options{
		BlockSize:      blk,
		RequestTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := src.ReadAt(make([]byte, 16), 0)
		errCh <- err
	}()

	<-started
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled ReadAt: got %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadAt did not return after context cancellation")
	}

	// Subsequent ReadAt fails immediately without invoking transport.
	before := len(tr.requests())
	if _, err := src.ReadAt(make([]byte, 16), 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("post-cancel ReadAt: got %v, want context.Canceled", err)
	}
	if len(tr.requests()) != before {
		t.Fatalf("post-cancel ReadAt should not issue transport request")
	}
}

func TestSourceConcurrentReadAt(t *testing.T) {
	const blk = int64(4096)
	data := makeTestBytes(int(16*blk + 777))

	// First verify in-flight deduplication: 8 callers racing on block 0 trigger 1 fetch.
	gate := make(chan struct{})
	entered := make(chan struct{}, 8)
	dedupTr := &fakeTransport{
		data: data,
		hook: func(ctx context.Context, off, n int64) ([]byte, error) {
			entered <- struct{}{}
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			out := make([]byte, n)
			copy(out, data[off:off+n])
			return out, nil
		},
	}
	dedupSrc, err := NewSource(context.Background(), dedupTr, int64(len(data)), Options{
		BlockSize:   blk,
		MaxCoalesce: 4 * blk,
		CacheBytes:  4 * blk,
	})
	if err != nil {
		t.Fatalf("NewSource dedup: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			buf := make([]byte, 512)
			off := int64(id * 128)
			if _, err := dedupSrc.ReadAt(buf, off); err != nil {
				errs <- err
				return
			}
			if !bytes.Equal(buf, data[off:off+512]) {
				errs <- errors.New("data mismatch")
			}
		}(g)
	}
	<-entered
	// Give sibling goroutines a moment to queue onto inflight[0].
	time.Sleep(15 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("dedup concurrent ReadAt: %v", err)
	}
	if reqs := dedupTr.requests(); len(reqs) != 1 {
		t.Fatalf("dedup issued %d transport requests, want 1 (%+v)", len(reqs), reqs)
	}

	// Stress concurrent overlapping reads with a tight cache that continuously evicts.
	var lastFetched atomic.Int64
	stressTr := &fakeTransport{
		data: data,
		hook: func(ctx context.Context, off, n int64) ([]byte, error) {
			time.Sleep(time.Millisecond)
			out := make([]byte, n)
			copy(out, data[off:off+n])
			return out, nil
		},
	}
	stressSrc, err := NewSource(context.Background(), stressTr, int64(len(data)), Options{
		BlockSize:   blk,
		MaxCoalesce: 4 * blk,
		CacheBytes:  4 * blk,
		// The cache is kept tiny on purpose, so blocks are fetched again and again; how often depends
		// on scheduling. The cap is not what this part tests: allow every read (12 x 25) up to 16 blocks.
		MaxFetchBytes: 12 * 25 * 16 * blk,
		OnFetch: func(fetched, size int64) {
			if size != int64(len(data)) {
				t.Errorf("OnFetch size = %d, want %d", size, len(data))
			}
			for {
				prev := lastFetched.Load()
				if fetched <= prev || lastFetched.CompareAndSwap(prev, fetched) {
					break
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("NewSource stress: %v", err)
	}

	stressErrs := make(chan error, 12)
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			x := uint64(seed + 1)
			for i := 0; i < 25; i++ {
				x = x*6364136223846793005 + 1442695040888963407
				off := int64(x % uint64(len(data)))
				wantLen := int((x>>16)%uint64(3*blk)) + 1
				buf := make([]byte, wantLen)
				n, err := stressSrc.ReadAt(buf, off)
				expLen := len(data) - int(off)
				expEOF := false
				if expLen > wantLen {
					expLen = wantLen
				} else if expLen < wantLen {
					expEOF = true
				}
				if n != expLen || (expEOF != errors.Is(err, io.EOF)) || (!expEOF && err != nil) {
					stressErrs <- fmt.Errorf("unexpected ReadAt result: off=%d len=%d n=%d err=%v", off, wantLen, n, err)
					return
				}
				if !bytes.Equal(buf[:n], data[off:off+int64(n)]) {
					stressErrs <- errors.New("concurrent data mismatch")
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(stressErrs)
	for err := range stressErrs {
		t.Fatalf("stress ReadAt: %v", err)
	}
	if lastFetched.Load() <= 0 || stressSrc.Fetched() <= 0 {
		t.Fatalf("expected positive fetched byte count, got %d / %d", lastFetched.Load(), stressSrc.Fetched())
	}
}

func TestSourceMaxFetchMultiple(t *testing.T) {
	const blk = int64(4096)
	data := makeTestBytes(int(2 * blk))
	size := int64(len(data))

	// Default multiple stays 5.
	trDefault := &fakeTransport{data: data}
	srcDefault, err := NewSource(context.Background(), trDefault, size, Options{BlockSize: blk})
	if err != nil {
		t.Fatalf("NewSource default: %v", err)
	}
	if got, want := srcDefault.MaxFetchBytes(), size*DefaultFetchMultiple; got != want {
		t.Fatalf("default MaxFetchBytes = %d, want %d", got, want)
	}

	// Custom Options.MaxFetchMultiple sets the cap directly.
	trCustom := &fakeTransport{data: data}
	srcCustom, err := NewSource(context.Background(), trCustom, size, Options{
		BlockSize:        blk,
		MaxFetchMultiple: 11,
	})
	if err != nil {
		t.Fatalf("NewSource custom multiple: %v", err)
	}
	if got, want := srcCustom.MaxFetchBytes(), size*11; got != want {
		t.Fatalf("custom MaxFetchBytes = %d, want %d", got, want)
	}

	// SetMaxFetchMultiple raises the cap so additional full-file passes succeed,
	// while still enforcing the new bound.
	trRaise := &fakeTransport{data: data}
	srcRaise, err := NewSource(context.Background(), trRaise, size, Options{
		BlockSize:        blk,
		MaxCoalesce:      blk,
		CacheBytes:       blk, // 1-block cache forces re-fetches across passes
		MaxFetchMultiple: 2,
	})
	if err != nil {
		t.Fatalf("NewSource raise: %v", err)
	}
	buf := make([]byte, blk)
	for pass := 0; pass < 2; pass++ {
		if _, err := srcRaise.ReadAt(buf, 0); err != nil {
			t.Fatalf("pass %d blk 0: %v", pass, err)
		}
		if _, err := srcRaise.ReadAt(buf, blk); err != nil {
			t.Fatalf("pass %d blk 1: %v", pass, err)
		}
	}
	if _, err := srcRaise.ReadAt(buf, 0); !errors.Is(err, ErrLimit) {
		t.Fatalf("third pass before raise: got %v, want ErrLimit", err)
	}
	if err := srcRaise.SetMaxFetchMultiple(4); err != nil {
		t.Fatalf("SetMaxFetchMultiple(4): %v", err)
	}
	if got, want := srcRaise.MaxFetchBytes(), size*4; got != want {
		t.Fatalf("raised MaxFetchBytes = %d, want %d", got, want)
	}
	for pass := 2; pass < 4; pass++ {
		if _, err := srcRaise.ReadAt(buf, 0); err != nil {
			t.Fatalf("pass %d blk 0: %v", pass, err)
		}
		if _, err := srcRaise.ReadAt(buf, blk); err != nil {
			t.Fatalf("pass %d blk 1: %v", pass, err)
		}
	}
	if _, err := srcRaise.ReadAt(buf, 0); !errors.Is(err, ErrLimit) {
		t.Fatalf("fifth pass after raise to 4x: got %v, want ErrLimit", err)
	}

	// Explicit MaxFetchBytes is preserved by SetMaxFetchMultiple.
	srcExplicit, err := NewSource(context.Background(), &fakeTransport{data: data}, size, Options{
		BlockSize:     blk,
		MaxFetchBytes: 12345,
	})
	if err != nil {
		t.Fatalf("NewSource explicit: %v", err)
	}
	if err := srcExplicit.SetMaxFetchMultiple(11); err != nil {
		t.Fatalf("SetMaxFetchMultiple explicit: %v", err)
	}
	if got := srcExplicit.MaxFetchBytes(); got != 12345 {
		t.Fatalf("explicit MaxFetchBytes changed to %d, want 12345", got)
	}

	// Invalid arguments and nil receiver rejected cleanly.
	if err := srcRaise.SetMaxFetchMultiple(0); !errors.Is(err, ErrLimit) {
		t.Fatalf("SetMaxFetchMultiple(0): got %v, want ErrLimit", err)
	}
	if err := srcRaise.SetMaxFetchMultiple(-3); !errors.Is(err, ErrLimit) {
		t.Fatalf("SetMaxFetchMultiple(-3): got %v, want ErrLimit", err)
	}
	if err := srcRaise.SetMaxFetchMultiple(math.MaxInt64); !errors.Is(err, ErrLimit) {
		t.Fatalf("SetMaxFetchMultiple(MaxInt64): got %v, want ErrLimit", err)
	}
	var nilSrc *Source
	if nilSrc.MaxFetchBytes() != 0 {
		t.Fatalf("nil Source.MaxFetchBytes() = %d, want 0", nilSrc.MaxFetchBytes())
	}
	if err := nilSrc.SetMaxFetchMultiple(5); !errors.Is(err, ErrFormat) {
		t.Fatalf("nil SetMaxFetchMultiple: got %v, want ErrFormat", err)
	}
}

func TestSourceReadAtContextCancelsWithoutCancelingSource(t *testing.T) {
	const blk = int64(4096)
	started := make(chan struct{})
	tr := &fakeTransport{
		hook: func(ctx context.Context, off, n int64) ([]byte, error) {
			select {
			case <-started:
			default:
				close(started)
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	srcCtx, srcCancel := context.WithCancel(context.Background())
	defer srcCancel()
	src, err := NewSource(srcCtx, tr, 2*blk, Options{
		BlockSize:      blk,
		RequestTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}

	reqCtx, reqCancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, rerr := src.ReadAtContext(reqCtx, make([]byte, 32), 0)
		errCh <- rerr
	}()

	<-started
	reqCancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ReadAtContext after caller cancel: got %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadAtContext hung after caller context cancellation")
	}
	if srcCtx.Err() != nil {
		t.Fatalf("Source lifetime context was unexpectedly canceled: %v", srcCtx.Err())
	}
}
