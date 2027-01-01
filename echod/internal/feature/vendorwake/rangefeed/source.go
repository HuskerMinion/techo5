// Package rangefeed implements the device-driven byte-range channel used to read
// an owner-selected Fire OS backup or update file directly from the setup page
// without ever storing the whole file in RAM or on flash.
//
// Source wraps a message Transport in a bounded, concurrent-safe io.ReaderAt with
// an LRU block cache, sequential readahead, adjacent miss coalescing, per-request
// timeouts, and a total fetched-bytes cap. WSTransport and ServeConn carry that
// protocol over an authenticated gorilla/websocket connection.
package rangefeed

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
)

const (
	// DefaultBlockSize is the cache block granularity (256 KiB).
	DefaultBlockSize int64 = 256 << 10
	// DefaultMaxCoalesce is the largest single range request issued to a Transport (4 MiB).
	DefaultMaxCoalesce int64 = 4 << 20
	// DefaultCacheHigh is the block cache cap on units with at least LowMemoryThreshold free (64 MiB).
	DefaultCacheHigh int64 = 64 << 20
	// DefaultCacheLow is the block cache cap on units under LowMemoryThreshold free (32 MiB).
	DefaultCacheLow int64 = 32 << 20
	// LowMemoryThreshold is the available RAM threshold selecting DefaultCacheLow (1.5 GiB).
	LowMemoryThreshold int64 = 1536 << 20
	// MaxFileSize is the largest declared file size accepted (4 GiB).
	MaxFileSize int64 = 4 << 30
	// DefaultFetchMultiple bounds total fetched bytes to 5x the declared file size.
	DefaultFetchMultiple int64 = 5
	// DefaultRequestTimeout bounds a single Transport.Request call.
	DefaultRequestTimeout = 30 * time.Second
	// DefaultJobTimeout bounds an entire range-fed extraction job.
	DefaultJobTimeout = 20 * time.Minute
	// DefaultJobMaxTimeout is the hard end of a job still reading the file (ServeOptions.JobMaxTimeout).
	DefaultJobMaxTimeout = time.Hour
	// DefaultJobProgressWindow is how long a job past its JobTimeout may go without reading the file.
	DefaultJobProgressWindow = 3 * time.Minute

	// maxBlocksPerFetch caps the number of distinct blocks coalesced into one request
	// even if a caller configures a tiny custom BlockSize.
	maxBlocksPerFetch int64 = 4096
)

var (
	// ErrFormat is a malformed or protocol-violating message, argument, or reply.
	ErrFormat = extract.ErrFormat
	// ErrUnsupported is a valid message or option using an unsupported feature.
	ErrUnsupported = extract.ErrUnsupported
	// ErrLimit is a size, frame, cache, or total-bytes limit exceeded.
	ErrLimit = extract.ErrLimit
	// ErrNotFound is a missing resource.
	ErrNotFound = extract.ErrNotFound

	// ErrAuth is a missing or mismatched session token.
	ErrAuth = errors.New("rangefeed: invalid session token")
	// ErrClosed is a closed transport or connection.
	ErrClosed = errors.New("rangefeed: channel closed")
	// ErrTimeout is a per-request or handshake timeout waiting for the peer.
	ErrTimeout = errors.New("rangefeed: request timed out")
)

// Transport fetches a contiguous byte range [off, off+n) from the remote file.
// Implementations must honor ctx cancellation and deadlines.
type Transport interface {
	Request(ctx context.Context, off, n int64) ([]byte, error)
}

// Options configures a Source. Zero fields select defaults; negative values are rejected
// with ErrLimit.
type Options struct {
	// BlockSize is the cache block granularity in bytes. Zero uses DefaultBlockSize.
	BlockSize int64
	// MaxCoalesce is the largest single range request sent to Transport.
	// Zero uses DefaultMaxCoalesce. Must be between BlockSize and DefaultMaxCoalesce.
	MaxCoalesce int64
	// CacheBytes caps the RAM held by cached blocks. Zero selects DefaultCacheHigh
	// (64 MiB), or DefaultCacheLow (32 MiB) when available memory is below 1.5 GiB
	// or cannot be read. Must not exceed DefaultCacheHigh.
	CacheBytes int64
	// MaxFetchBytes caps the cumulative bytes fetched from Transport.
	// Zero uses MaxFetchMultiple * size (or DefaultFetchMultiple * size when
	// MaxFetchMultiple is also zero).
	MaxFetchBytes int64
	// MaxFetchMultiple bounds cumulative fetched bytes to MaxFetchMultiple * size
	// when MaxFetchBytes is zero. Zero uses DefaultFetchMultiple (5).
	MaxFetchMultiple int64
	// RequestTimeout bounds each Transport.Request call.
	// Zero uses DefaultRequestTimeout (30 s).
	RequestTimeout time.Duration
	// OnFetch, if non-nil, is called after each successful Transport fetch with the
	// cumulative bytes fetched so far and the file's total size. It must not block
	// or call back into Source.
	OnFetch func(fetched, size int64)
}

type cacheEntry struct {
	block int64
	data  []byte
	prev  *cacheEntry
	next  *cacheEntry
}

type inflightBlock struct {
	done chan struct{}
	data []byte
	err  error
}

// Source implements io.ReaderAt over a Transport with a bounded LRU block cache,
// sequential readahead, adjacent miss coalescing, and total-bytes limits.
// It is safe for concurrent ReadAt calls.
type Source struct {
	ctx              context.Context
	tr               Transport
	size             int64
	blockSize        int64
	numBlocks        int64
	maxCoalesc       int64
	cacheCap         int64
	explicitMaxFetch bool
	maxFetch         int64
	reqTimeout       time.Duration
	onFetch          func(fetched, size int64)

	mu        sync.Mutex
	cache     map[int64]*cacheEntry
	lruHead   *cacheEntry
	lruTail   *cacheEntry
	cacheUsed int64
	inflight  map[int64]*inflightBlock
	fetched   int64

	hasLast bool
	lastEnd int64
	lastBlk int64
}

// availableMemory reports the system's available memory in bytes; replaced in tests.
var availableMemory = readProcMemAvailable

// NewSource creates a range-backed Source for a file of declared length size.
func NewSource(ctx context.Context, tr Transport, size int64, opts Options) (*Source, error) {
	if tr == nil {
		return nil, fmt.Errorf("%w: nil transport", ErrFormat)
	}
	if size < 0 {
		return nil, fmt.Errorf("%w: negative file size %d", ErrFormat, size)
	}
	if size > MaxFileSize {
		return nil, fmt.Errorf("%w: file size %d exceeds %d-byte limit", ErrLimit, size, MaxFileSize)
	}
	if opts.BlockSize < 0 || opts.MaxCoalesce < 0 || opts.CacheBytes < 0 ||
		opts.MaxFetchBytes < 0 || opts.MaxFetchMultiple < 0 || opts.RequestTimeout < 0 {
		return nil, fmt.Errorf("%w: negative source option", ErrLimit)
	}

	blockSize := opts.BlockSize
	if blockSize == 0 {
		blockSize = DefaultBlockSize
	}
	if blockSize > DefaultMaxCoalesce {
		return nil, fmt.Errorf("%w: block size %d exceeds %d-byte limit", ErrLimit, blockSize, DefaultMaxCoalesce)
	}

	maxCoalesce := opts.MaxCoalesce
	if maxCoalesce == 0 {
		maxCoalesce = DefaultMaxCoalesce
	}
	if maxCoalesce > DefaultMaxCoalesce {
		return nil, fmt.Errorf("%w: max coalesce %d exceeds %d-byte limit", ErrLimit, maxCoalesce, DefaultMaxCoalesce)
	}
	if maxCoalesce < blockSize {
		return nil, fmt.Errorf("%w: max coalesce %d smaller than block size %d", ErrLimit, maxCoalesce, blockSize)
	}

	cacheCap := opts.CacheBytes
	if cacheCap == 0 {
		cacheCap = defaultCacheCap()
	}
	if cacheCap > DefaultCacheHigh {
		return nil, fmt.Errorf("%w: cache cap %d exceeds %d-byte limit", ErrLimit, cacheCap, DefaultCacheHigh)
	}

	explicitMaxFetch := opts.MaxFetchBytes > 0
	maxFetch := opts.MaxFetchBytes
	if !explicitMaxFetch {
		mult := opts.MaxFetchMultiple
		if mult == 0 {
			mult = DefaultFetchMultiple
		}
		if size > 0 && mult > math.MaxInt64/size {
			return nil, fmt.Errorf("%w: fetch multiple %d overflows for size %d", ErrLimit, mult, size)
		}
		maxFetch = size * mult
	}

	reqTimeout := opts.RequestTimeout
	if reqTimeout == 0 {
		reqTimeout = DefaultRequestTimeout
	}

	if ctx == nil {
		ctx = context.Background()
	}

	var numBlocks int64
	if size > 0 {
		numBlocks = (size-1)/blockSize + 1
	}

	return &Source{
		ctx:              ctx,
		tr:               tr,
		size:             size,
		blockSize:        blockSize,
		numBlocks:        numBlocks,
		maxCoalesc:       maxCoalesce,
		cacheCap:         cacheCap,
		explicitMaxFetch: explicitMaxFetch,
		maxFetch:         maxFetch,
		reqTimeout:       reqTimeout,
		onFetch:          opts.OnFetch,
		cache:            make(map[int64]*cacheEntry),
		inflight:         make(map[int64]*inflightBlock),
	}, nil
}

// Size returns the declared total file size in bytes.
func (s *Source) Size() int64 {
	if s == nil {
		return 0
	}
	return s.size
}

// Fetched returns the cumulative number of bytes currently accounted as fetched
// from the underlying Transport.
func (s *Source) Fetched() int64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fetched
}

// MaxFetchBytes returns the cumulative fetch cap currently in effect in bytes.
func (s *Source) MaxFetchBytes() int64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxFetch
}

// SetMaxFetchMultiple updates the cumulative fetch cap to mult * Size() when
// the Source was not constructed with an explicit Options.MaxFetchBytes cap.
// It is safe for concurrent use with ReadAt.
func (s *Source) SetMaxFetchMultiple(mult int64) error {
	if s == nil {
		return fmt.Errorf("%w: nil source", ErrFormat)
	}
	if mult <= 0 {
		return fmt.Errorf("%w: non-positive fetch multiple %d", ErrLimit, mult)
	}
	if s.size > 0 && mult > math.MaxInt64/s.size {
		return fmt.Errorf("%w: fetch multiple %d overflows for size %d", ErrLimit, mult, s.size)
	}
	newCap := s.size * mult
	s.mu.Lock()
	if !s.explicitMaxFetch {
		s.maxFetch = newCap
	}
	s.mu.Unlock()
	return nil
}

// ReadAt reads len(p) bytes from the remote file starting at byte offset off.
// It satisfies io.ReaderAt and is safe for concurrent use.
func (s *Source) ReadAt(p []byte, off int64) (int, error) {
	if s == nil {
		return 0, fmt.Errorf("%w: nil source", ErrFormat)
	}
	return s.ReadAtContext(s.ctx, p, off)
}

// ReadAtContext behaves like ReadAt and also aborts promptly if ctx is
// canceled, without canceling the Source's own lifetime context.
func (s *Source) ReadAtContext(ctx context.Context, p []byte, off int64) (int, error) {
	if s == nil {
		return 0, fmt.Errorf("%w: nil source", ErrFormat)
	}
	if ctx == nil {
		ctx = s.ctx
	}
	if off < 0 {
		return 0, fmt.Errorf("%w: negative offset %d", ErrFormat, off)
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= s.size {
		return 0, io.EOF
	}
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	want := len(p)
	eof := false
	if rem := s.size - off; int64(want) > rem {
		want = int(rem)
		eof = true
	}

	firstBlk := off / s.blockSize
	lastBlk := (off + int64(want) - 1) / s.blockSize

	s.mu.Lock()
	seq := s.hasLast && (off == s.lastEnd || firstBlk == s.lastBlk+1)
	s.hasLast = true
	s.lastEnd = off + int64(want)
	s.lastBlk = lastBlk
	s.mu.Unlock()

	done := 0
	for curBlk := firstBlk; curBlk <= lastBlk; {
		if err := s.ctx.Err(); err != nil {
			return done, err
		}
		if err := ctx.Err(); err != nil {
			return done, err
		}

		data, wait, fetchStart, fetchCount, fetchBytes, inflights, err := s.planBlock(curBlk, lastBlk, seq)
		if err != nil {
			return done, err
		}

		if data != nil {
			done += s.copyFromBlock(p[done:want], off+int64(done), curBlk, data)
			curBlk++
			continue
		}

		if wait != nil {
			select {
			case <-wait.done:
			case <-s.ctx.Done():
				return done, s.ctx.Err()
			case <-ctx.Done():
				return done, ctx.Err()
			}
			if wait.err != nil {
				return done, wait.err
			}
			done += s.copyFromBlock(p[done:want], off+int64(done), curBlk, wait.data)
			curBlk++
			continue
		}

		if err := s.executeFetch(ctx, fetchStart, fetchCount, fetchBytes, inflights); err != nil {
			return done, err
		}

		for i := int64(0); i < fetchCount && curBlk <= lastBlk; i++ {
			done += s.copyFromBlock(p[done:want], off+int64(done), curBlk, inflights[i].data)
			curBlk++
		}
	}

	if eof {
		return done, io.EOF
	}
	return done, nil
}

func (s *Source) blockLen(blk int64) int64 {
	start := blk * s.blockSize
	if start >= s.size {
		return 0
	}
	rem := s.size - start
	if rem > s.blockSize {
		return s.blockSize
	}
	return rem
}

func (s *Source) copyFromBlock(dst []byte, fileOff, blk int64, blkData []byte) int {
	blkStart := blk * s.blockSize
	inBlk := int(fileOff - blkStart)
	if inBlk < 0 || inBlk >= len(blkData) {
		return 0
	}
	return copy(dst, blkData[inBlk:])
}

// planBlock inspects curBlk under lock: returning cached bytes on a hit, an
// existing inflightBlock to wait on, or a newly reserved coalesced miss run
// (including optional sequential readahead of the next block).
func (s *Source) planBlock(curBlk, lastBlk int64, seq bool) (
	cached []byte,
	wait *inflightBlock,
	fetchStart int64,
	fetchCount int64,
	fetchBytes int64,
	inflights []*inflightBlock,
	err error,
) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if e, ok := s.cache[curBlk]; ok {
		s.moveToFrontLocked(e)
		return e.data, nil, 0, 0, 0, nil, nil
	}
	if ib, ok := s.inflight[curBlk]; ok {
		return nil, ib, 0, 0, 0, nil, nil
	}

	var count, totalBytes int64
	for b := curBlk; b <= lastBlk && count < maxBlocksPerFetch; b++ {
		if _, ok := s.cache[b]; ok {
			break
		}
		if _, ok := s.inflight[b]; ok {
			break
		}
		bLen := s.blockLen(b)
		if count > 0 && totalBytes+bLen > s.maxCoalesc {
			break
		}
		totalBytes += bLen
		count++
	}

	// On sequential access, coalesce one readahead block when it fits within
	// MaxCoalesce, the cache cap, and the remaining fetch budget.
	if seq && curBlk+count-1 == lastBlk && count < maxBlocksPerFetch {
		raBlk := curBlk + count
		if raBlk < s.numBlocks && s.cacheCap >= 2*s.blockSize {
			_, inCache := s.cache[raBlk]
			_, inFlight := s.inflight[raBlk]
			if !inCache && !inFlight {
				raLen := s.blockLen(raBlk)
				withRA := totalBytes + raLen
				if withRA <= s.maxCoalesc && withRA <= s.maxFetch && s.fetched <= s.maxFetch-withRA {
					totalBytes = withRA
					count++
				}
			}
		}
	}

	if totalBytes > s.maxFetch || s.fetched > s.maxFetch-totalBytes {
		return nil, nil, 0, 0, 0, nil, fmt.Errorf("%w: fetch of %d bytes would exceed %d-byte limit", ErrLimit, totalBytes, s.maxFetch)
	}
	s.fetched += totalBytes

	inflights = make([]*inflightBlock, count)
	for i := int64(0); i < count; i++ {
		ib := &inflightBlock{done: make(chan struct{})}
		s.inflight[curBlk+i] = ib
		inflights[i] = ib
	}
	return nil, nil, curBlk, count, totalBytes, inflights, nil
}

func (s *Source) executeFetch(callerCtx context.Context, startBlk, count, reqBytes int64, inflights []*inflightBlock) (retErr error) {
	completed := false
	defer func() {
		if !completed {
			err := retErr
			if err == nil {
				err = fmt.Errorf("%w: transport panic", ErrFormat)
			}
			s.failFetch(startBlk, reqBytes, inflights, err)
		}
	}()

	reqOff := startBlk * s.blockSize
	reqCtx, cancel := context.WithTimeout(s.ctx, s.reqTimeout)
	defer cancel()
	if callerCtx != nil && callerCtx != s.ctx {
		if err := callerCtx.Err(); err != nil {
			retErr = err
			return retErr
		}
		stop := context.AfterFunc(callerCtx, cancel)
		defer stop()
	}

	raw, err := s.tr.Request(reqCtx, reqOff, reqBytes)
	if err != nil {
		// Accept io.EOF only when every requested byte arrived right at EOF.
		if !(errors.Is(err, io.EOF) && int64(len(raw)) == reqBytes && reqOff+reqBytes == s.size) {
			if callerCtx != nil && callerCtx.Err() != nil && s.ctx.Err() == nil {
				retErr = callerCtx.Err()
			} else if errors.Is(reqCtx.Err(), context.DeadlineExceeded) && s.ctx.Err() == nil &&
				!errors.Is(err, ErrFormat) && !errors.Is(err, ErrLimit) {
				retErr = fmt.Errorf("%w: %w", ErrTimeout, context.DeadlineExceeded)
			} else {
				retErr = err
			}
			return retErr
		}
	}

	if int64(len(raw)) > reqBytes {
		retErr = fmt.Errorf("%w: reply length %d exceeds requested %d at offset %d", ErrFormat, len(raw), reqBytes, reqOff)
		return retErr
	}
	if int64(len(raw)) < reqBytes {
		retErr = fmt.Errorf("%w: short reply at offset %d: got %d, want %d", ErrFormat, reqOff, len(raw), reqBytes)
		return retErr
	}

	// Copy blocks into independent backing arrays so evicting one block from the
	// LRU releases its memory rather than pinning a multi-megabyte coalesced buffer.
	blocks := make([][]byte, count)
	pos := int64(0)
	for i := int64(0); i < count; i++ {
		bLen := s.blockLen(startBlk + i)
		chunk := raw[pos : pos+bLen]
		if count == 1 && cap(raw) <= int(bLen) {
			blocks[i] = chunk
		} else {
			cp := make([]byte, bLen)
			copy(cp, chunk)
			blocks[i] = cp
		}
		pos += bLen
	}

	s.mu.Lock()
	for i := int64(0); i < count; i++ {
		blk := startBlk + i
		s.putBlockLocked(blk, blocks[i])
		ib := inflights[i]
		ib.data = blocks[i]
		delete(s.inflight, blk)
		close(ib.done)
	}
	fetched := s.fetched
	s.mu.Unlock()
	completed = true

	if s.onFetch != nil {
		s.onFetch(fetched, s.size)
	}
	return nil
}

func (s *Source) failFetch(startBlk, reqBytes int64, inflights []*inflightBlock, err error) {
	s.mu.Lock()
	s.fetched -= reqBytes
	if s.fetched < 0 {
		s.fetched = 0
	}
	for i, ib := range inflights {
		ib.err = err
		delete(s.inflight, startBlk+int64(i))
		close(ib.done)
	}
	s.mu.Unlock()
}

func (s *Source) removeLocked(e *cacheEntry) {
	if e.prev != nil {
		e.prev.next = e.next
	} else {
		s.lruHead = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else {
		s.lruTail = e.prev
	}
	e.prev, e.next = nil, nil
}

func (s *Source) pushFrontLocked(e *cacheEntry) {
	e.prev = nil
	e.next = s.lruHead
	if s.lruHead != nil {
		s.lruHead.prev = e
	} else {
		s.lruTail = e
	}
	s.lruHead = e
}

func (s *Source) moveToFrontLocked(e *cacheEntry) {
	if e == s.lruHead {
		return
	}
	s.removeLocked(e)
	s.pushFrontLocked(e)
}

func (s *Source) evictTailLocked() {
	e := s.lruTail
	if e == nil {
		return
	}
	s.removeLocked(e)
	delete(s.cache, e.block)
	s.cacheUsed -= int64(len(e.data))
}

func (s *Source) putBlockLocked(blk int64, data []byte) {
	n := int64(len(data))
	if s.cacheCap <= 0 || n > s.cacheCap {
		return
	}
	if existing, ok := s.cache[blk]; ok {
		s.cacheUsed -= int64(len(existing.data))
		existing.data = data
		s.cacheUsed += n
		s.moveToFrontLocked(existing)
		for s.lruTail != nil && s.cacheUsed > s.cacheCap {
			s.evictTailLocked()
		}
		return
	}
	for s.lruTail != nil && n > s.cacheCap-s.cacheUsed {
		s.evictTailLocked()
	}
	if n > s.cacheCap-s.cacheUsed {
		return
	}
	e := &cacheEntry{block: blk, data: data}
	s.cache[blk] = e
	s.pushFrontLocked(e)
	s.cacheUsed += n
}

func defaultCacheCap() int64 {
	if avail, ok := availableMemory(); ok && avail >= LowMemoryThreshold {
		return DefaultCacheHigh
	}
	return DefaultCacheLow
}

func readProcMemAvailable() (int64, bool) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	defer f.Close()
	return parseMeminfoAvailable(f)
}

func parseMeminfoAvailable(r io.Reader) (int64, bool) {
	var (
		memAvail int64
		hasAvail bool
		memFree  int64
		hasFree  bool
	)
	sc := bufio.NewScanner(io.LimitReader(r, 64<<10))
	for lines := 0; lines < 256 && sc.Scan(); lines++ {
		line := sc.Text()
		if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			if kb, ok := parseMeminfoKB(rest); ok {
				memAvail, hasAvail = kb, true
				break
			}
		} else if rest, ok := strings.CutPrefix(line, "MemFree:"); ok {
			if kb, ok := parseMeminfoKB(rest); ok {
				memFree, hasFree = kb, true
			}
		}
	}
	if hasAvail {
		if memAvail > math.MaxInt64>>10 {
			return math.MaxInt64, true
		}
		return memAvail << 10, true
	}
	if hasFree {
		if memFree > math.MaxInt64>>10 {
			return math.MaxInt64, true
		}
		return memFree << 10, true
	}
	return 0, false
}

func parseMeminfoKB(s string) (int64, bool) {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
