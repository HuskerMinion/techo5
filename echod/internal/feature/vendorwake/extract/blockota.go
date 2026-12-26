package extract

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	brotli "github.com/HuskerMinion/techo5/echod/third_party/brotlidec"
)

const (
	// BlockOTABlockSize is the fixed block size (4 KiB) used by Android block-based updates.
	BlockOTABlockSize int64 = 4096

	// blockOTARangeEntryBytes is the conservative memory cost accounted per parsed BlockRange.
	blockOTARangeEntryBytes int64 = 16

	// blockOTAZeroEntryBytes accounts for post-new zero/erase tracking and overlap-check working memory.
	blockOTAZeroEntryBytes int64 = 48

	blockOTAMaxHeaderLine = 128
	blockOTAMaxTokenLen   = 64
)

// ErrNeedPass is returned by MultiPass.ReadAt when one or more requested blocks are not yet cached.
var ErrNeedPass = errors.New("extract: block not cached, another stream pass is needed")

// BlockRange is a half-open range of 4096-byte image blocks [Start, End).
type BlockRange struct {
	Start int64
	End   int64
}

// TransferList holds the parsed metadata of a full block-based update's system.transfer.list.
type TransferList struct {
	Version     int
	TotalBlocks int64
	NewRanges   []BlockRange
}

type blockOTAZeroRange struct {
	start    int64
	end      int64
	afterNew int
}

// ParseTransferList parses a non-A/B block OTA transfer list (versions 1-4). Only full updates
// using "new", "zero", and "erase" are accepted; incremental commands return ErrUnsupported.
func ParseTransferList(r io.Reader, lim Limits) (*TransferList, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil transfer list reader", ErrFormat)
	}
	lim, err := otaNormalizeLimits(lim)
	if err != nil {
		return nil, err
	}

	var bytesRead int64
	lr := &otaLimitReader{
		r:    r,
		used: &bytesRead,
		max:  lim.MaxMetadata,
		what: "transfer list",
	}
	br := bufio.NewReaderSize(lr, 4096)

	wrapReadErr := func(err error) error {
		if errors.Is(err, ErrLimit) {
			return err
		}
		return fmt.Errorf("%w: read transfer list: %v", ErrFormat, err)
	}

	readHeaderLine := func() (string, bool, error) {
		var buf [blockOTAMaxHeaderLine]byte
		n := 0
		for {
			b, err := br.ReadByte()
			if err == io.EOF {
				if n == 0 {
					return "", false, nil
				}
				return strings.TrimSpace(string(buf[:n])), true, nil
			}
			if err != nil {
				return "", false, wrapReadErr(err)
			}
			if b == '\n' {
				return strings.TrimSpace(string(buf[:n])), true, nil
			}
			if n >= len(buf) {
				return "", false, fmt.Errorf("%w: transfer list header line too long", ErrFormat)
			}
			buf[n] = b
			n++
		}
	}

	line1, ok, err := readHeaderLine()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: empty transfer list", ErrFormat)
	}
	ver64, err := strconv.ParseInt(line1, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid transfer list version %q", ErrFormat, line1)
	}
	if ver64 < 1 || ver64 > 4 {
		return nil, fmt.Errorf("%w: transfer list version %d", ErrUnsupported, ver64)
	}
	version := int(ver64)

	line2, ok, err := readHeaderLine()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: missing transfer list block count", ErrFormat)
	}
	headerBlocks, err := strconv.ParseInt(line2, 10, 64)
	if err != nil || headerBlocks < 0 || headerBlocks > math.MaxInt64/BlockOTABlockSize {
		return nil, fmt.Errorf("%w: invalid transfer list block count %q", ErrFormat, line2)
	}

	if version >= 2 {
		// Version 2+ includes two header lines: simultaneous stash entries and max stashed blocks.
		for i := 0; i < 2; i++ {
			sline, ok, err := readHeaderLine()
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, fmt.Errorf("%w: truncated transfer list stash header", ErrFormat)
			}
			v, err := strconv.ParseInt(sline, 10, 64)
			if err != nil || v < 0 {
				return nil, fmt.Errorf("%w: invalid transfer list stash line %q", ErrFormat, sline)
			}
		}
	}

	tl := &TransferList{
		Version:     version,
		TotalBlocks: headerBlocks,
	}
	maxBlock := headerBlocks
	var totalNewBlocks int64
	var metaUsed int64
	var postZero []blockOTAZeroRange

	for {
		var cmdBuf [blockOTAMaxTokenLen]byte
		cmdLen := 0
		var delim byte
		hitEOF := false

		for {
			b, err := br.ReadByte()
			if err == io.EOF {
				hitEOF = true
				break
			}
			if err != nil {
				return nil, wrapReadErr(err)
			}
			if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
				continue
			}
			cmdBuf[0] = b
			cmdLen = 1
			break
		}
		if hitEOF && cmdLen == 0 {
			break
		}
		for {
			b, err := br.ReadByte()
			if err == io.EOF {
				hitEOF = true
				delim = '\n'
				break
			}
			if err != nil {
				return nil, wrapReadErr(err)
			}
			if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
				delim = b
				break
			}
			if cmdLen >= len(cmdBuf) {
				return nil, fmt.Errorf("%w: unknown transfer list command", ErrFormat)
			}
			cmdBuf[cmdLen] = b
			cmdLen++
		}

		cmd := string(cmdBuf[:cmdLen])
		switch cmd {
		case "bsdiff", "imgdiff", "move", "stash", "free", "pkgdiff":
			return nil, fmt.Errorf("%w: incremental block OTA command %q", ErrUnsupported, cmd)

		case "new", "zero", "erase":
			if hitEOF || delim == '\n' || delim == '\r' {
				return nil, fmt.Errorf("%w: malformed %s command", ErrFormat, cmd)
			}
			for {
				b, err := br.ReadByte()
				if err == io.EOF {
					return nil, fmt.Errorf("%w: malformed %s command", ErrFormat, cmd)
				}
				if err != nil {
					return nil, wrapReadErr(err)
				}
				if b == ' ' || b == '\t' {
					continue
				}
				if b == '\r' || b == '\n' {
					return nil, fmt.Errorf("%w: malformed %s command", ErrFormat, cmd)
				}
				if err := br.UnreadByte(); err != nil {
					return nil, wrapReadErr(err)
				}
				break
			}

			rgMax, err := blockOTAParseRangeSetStream(
				br,
				cmd == "new",
				lim.MaxMetadata,
				lim.MaxReadBytes,
				&metaUsed,
				&totalNewBlocks,
				&tl.NewRanges,
				&postZero,
			)
			if err != nil {
				return nil, err
			}
			if rgMax > maxBlock {
				maxBlock = rgMax
			}

		default:
			return nil, fmt.Errorf("%w: unknown transfer list command %q", ErrFormat, cmd)
		}
	}

	if err := blockOTACheckZeroOverwrites(tl.NewRanges, postZero); err != nil {
		return nil, err
	}

	tl.TotalBlocks = maxBlock
	return tl, nil
}

// blockOTAParseRangeSetStream streams "N,a,b,c,d" from br into dstNew (or postZero when zero/erase
// follows any new command) using amortized growth bounded by maxMeta and maxReadBytes.
func blockOTAParseRangeSetStream(
	br *bufio.Reader,
	isNew bool,
	maxMeta int64,
	maxReadBytes int64,
	metaUsed *int64,
	totalNewBlocks *int64,
	dstNew *[]BlockRange,
	postZero *[]blockOTAZeroRange,
) (int64, error) {
	readIntTok := func() (int64, byte, bool, error) {
		var buf [blockOTAMaxTokenLen]byte
		n := 0
		for {
			b, err := br.ReadByte()
			if err == io.EOF {
				if n == 0 {
					return 0, 0, true, fmt.Errorf("%w: truncated rangeset", ErrFormat)
				}
				v, perr := strconv.ParseInt(string(buf[:n]), 10, 64)
				if perr != nil {
					return 0, 0, true, fmt.Errorf("%w: invalid rangeset value %q", ErrFormat, string(buf[:n]))
				}
				return v, 0, true, nil
			}
			if err != nil {
				if errors.Is(err, ErrLimit) {
					return 0, 0, false, err
				}
				return 0, 0, false, fmt.Errorf("%w: read transfer list: %v", ErrFormat, err)
			}
			if b == ',' || b == ' ' || b == '\t' || b == '\r' || b == '\n' {
				if n == 0 {
					return 0, b, false, fmt.Errorf("%w: invalid rangeset token", ErrFormat)
				}
				v, perr := strconv.ParseInt(string(buf[:n]), 10, 64)
				if perr != nil {
					return 0, b, false, fmt.Errorf("%w: invalid rangeset value %q", ErrFormat, string(buf[:n]))
				}
				return v, b, false, nil
			}
			if n >= len(buf) {
				return 0, 0, false, fmt.Errorf("%w: rangeset token too long", ErrFormat)
			}
			buf[n] = b
			n++
		}
	}

	nVal, delim, eof, err := readIntTok()
	if err != nil {
		return 0, err
	}
	if eof || delim != ',' {
		return 0, fmt.Errorf("%w: invalid rangeset", ErrFormat)
	}
	if nVal < 2 || nVal%2 != 0 {
		return 0, fmt.Errorf("%w: invalid rangeset count %d", ErrFormat, nVal)
	}
	pairs := nVal / 2

	const maxBlk = math.MaxInt64 / BlockOTABlockSize
	maxMetaCap := maxMeta
	if maxMetaCap > math.MaxInt {
		maxMetaCap = math.MaxInt
	}
	maxNewEntries := maxMetaCap / blockOTARangeEntryBytes
	maxZeroEntries := maxMetaCap / blockOTAZeroEntryBytes

	var sumBlocks int64
	var maxEnd int64
	var lastDelim byte
	var lastEOF bool
	recordZero := !isNew && len(*dstNew) > 0
	afterNew := len(*dstNew)

	for i := int64(0); i < pairs; i++ {
		start, d1, eof1, err := readIntTok()
		if err != nil {
			return 0, err
		}
		if eof1 || d1 != ',' {
			return 0, fmt.Errorf("%w: truncated rangeset", ErrFormat)
		}
		if start < 0 || start > maxBlk {
			return 0, fmt.Errorf("%w: invalid block number %d", ErrFormat, start)
		}

		end, d2, eof2, err := readIntTok()
		if err != nil {
			return 0, err
		}
		if i < pairs-1 {
			if eof2 || d2 != ',' {
				return 0, fmt.Errorf("%w: truncated rangeset", ErrFormat)
			}
		} else {
			if !eof2 && d2 == ',' {
				return 0, fmt.Errorf("%w: trailing values in rangeset", ErrFormat)
			}
			lastDelim = d2
			lastEOF = eof2
		}
		if end < 0 || end > maxBlk {
			return 0, fmt.Errorf("%w: invalid block number %d", ErrFormat, end)
		}
		if end <= start {
			return 0, fmt.Errorf("%w: invalid range [%d,%d)", ErrFormat, start, end)
		}

		span := end - start
		nextSum, ok := otaAddInt64(sumBlocks, span)
		if !ok || nextSum > maxBlk {
			return 0, fmt.Errorf("%w: rangeset block total overflow", ErrFormat)
		}
		sumBlocks = nextSum
		if end > maxEnd {
			maxEnd = end
		}

		if isNew {
			nextNew, ok := otaAddInt64(*totalNewBlocks, span)
			if !ok || nextNew > maxBlk {
				return 0, fmt.Errorf("%w: new block count overflow", ErrFormat)
			}
			newBytes, ok := otaMulInt64(nextNew, BlockOTABlockSize)
			if !ok || newBytes > maxReadBytes {
				return 0, fmt.Errorf("%w: new block data exceeds read limit %d", ErrLimit, maxReadBytes)
			}
			*totalNewBlocks = nextNew

			nextMeta, ok := otaAddInt64(*metaUsed, blockOTARangeEntryBytes)
			if !ok || nextMeta > maxMeta || nextMeta > math.MaxInt {
				return 0, fmt.Errorf("%w: rangeset exceeds metadata limit", ErrLimit)
			}
			*metaUsed = nextMeta

			if len(*dstNew) == cap(*dstNew) {
				newCap := int64(cap(*dstNew)) * 2
				if newCap < 16 {
					newCap = 16
				}
				if newCap > maxNewEntries {
					newCap = maxNewEntries
				}
				if newCap < int64(len(*dstNew))+1 {
					newCap = int64(len(*dstNew)) + 1
				}
				grown := make([]BlockRange, len(*dstNew), int(newCap))
				copy(grown, *dstNew)
				*dstNew = grown
			}
			*dstNew = append(*dstNew, BlockRange{Start: start, End: end})
		} else if recordZero {
			nextMeta, ok := otaAddInt64(*metaUsed, blockOTAZeroEntryBytes)
			if !ok || nextMeta > maxMeta || nextMeta > math.MaxInt {
				return 0, fmt.Errorf("%w: rangeset exceeds metadata limit", ErrLimit)
			}
			*metaUsed = nextMeta

			if len(*postZero) == cap(*postZero) {
				newCap := int64(cap(*postZero)) * 2
				if newCap < 16 {
					newCap = 16
				}
				if newCap > maxZeroEntries {
					newCap = maxZeroEntries
				}
				if newCap < int64(len(*postZero))+1 {
					newCap = int64(len(*postZero)) + 1
				}
				grown := make([]blockOTAZeroRange, len(*postZero), int(newCap))
				copy(grown, *postZero)
				*postZero = grown
			}
			*postZero = append(*postZero, blockOTAZeroRange{
				start:    start,
				end:      end,
				afterNew: afterNew,
			})
		}
	}

	if !lastEOF && lastDelim != '\n' {
		for {
			b, err := br.ReadByte()
			if err == io.EOF {
				break
			}
			if err != nil {
				if errors.Is(err, ErrLimit) {
					return 0, err
				}
				return 0, fmt.Errorf("%w: read transfer list: %v", ErrFormat, err)
			}
			if b == '\n' {
				break
			}
			if b == ' ' || b == '\t' || b == '\r' {
				continue
			}
			return 0, fmt.Errorf("%w: unexpected trailing data after rangeset", ErrFormat)
		}
	}

	return maxEnd, nil
}

func blockOTAHeapPush(h *[]int32, v int32, less func(a, b int32) bool) {
	*h = append(*h, v)
	i := len(*h) - 1
	for i > 0 {
		p := (i - 1) / 2
		if !less((*h)[i], (*h)[p]) {
			break
		}
		(*h)[i], (*h)[p] = (*h)[p], (*h)[i]
		i = p
	}
}

func blockOTAHeapPop(h *[]int32, less func(a, b int32) bool) int32 {
	s := *h
	top := s[0]
	last := len(s) - 1
	s[0] = s[last]
	s = s[:last]
	*h = s
	i := 0
	for {
		l := 2*i + 1
		if l >= len(s) {
			break
		}
		best := l
		if r := l + 1; r < len(s) && less(s[r], s[l]) {
			best = r
		}
		if !less(s[best], s[i]) {
			break
		}
		s[i], s[best] = s[best], s[i]
		i = best
	}
	return top
}

// blockOTACheckZeroOverwrites rejects transfer lists where a zero or erase command clears any block
// written by an earlier new command.
func blockOTACheckZeroOverwrites(newRanges []BlockRange, postZero []blockOTAZeroRange) error {
	if len(newRanges) == 0 || len(postZero) == 0 {
		return nil
	}
	if len(postZero) <= 16 {
		for _, zr := range postZero {
			for i := 0; i < zr.afterNew; i++ {
				nr := newRanges[i]
				if nr.Start < zr.end && zr.start < nr.End {
					return fmt.Errorf("%w: zero or erase overlaps earlier new range", ErrFormat)
				}
			}
		}
		return nil
	}

	if len(newRanges) > math.MaxInt32 || len(postZero) > math.MaxInt32 {
		return fmt.Errorf("%w: transfer list ranges exceed overlap check limit", ErrLimit)
	}

	newOrder := make([]int32, len(newRanges))
	for i := range newOrder {
		newOrder[i] = int32(i)
	}
	slices.SortFunc(newOrder, func(a, b int32) int {
		return cmp.Compare(newRanges[a].Start, newRanges[b].Start)
	})

	zeroOrder := make([]int32, len(postZero))
	for i := range zeroOrder {
		zeroOrder[i] = int32(i)
	}
	slices.SortFunc(zeroOrder, func(a, b int32) int {
		return cmp.Compare(postZero[a].start, postZero[b].start)
	})

	newEndLess := func(a, b int32) bool { return newRanges[a].End < newRanges[b].End }
	newIdxLess := func(a, b int32) bool { return a < b }
	zeroEndLess := func(a, b int32) bool { return postZero[a].end < postZero[b].end }
	zeroAfterMore := func(a, b int32) bool { return postZero[a].afterNew > postZero[b].afterNew }

	var newByEnd, newByIdx []int32
	var zeroByEnd, zeroByAfter []int32
	newExpired := make([]bool, len(newRanges))
	zeroExpired := make([]bool, len(postZero))

	ni, zi := 0, 0
	for ni < len(newOrder) || zi < len(zeroOrder) {
		var curX int64
		if ni < len(newOrder) && (zi >= len(zeroOrder) || newRanges[newOrder[ni]].Start <= postZero[zeroOrder[zi]].start) {
			curX = newRanges[newOrder[ni]].Start
		} else {
			curX = postZero[zeroOrder[zi]].start
		}

		for len(newByEnd) > 0 && newRanges[newByEnd[0]].End <= curX {
			idx := blockOTAHeapPop(&newByEnd, newEndLess)
			newExpired[idx] = true
		}
		for len(zeroByEnd) > 0 && postZero[zeroByEnd[0]].end <= curX {
			idx := blockOTAHeapPop(&zeroByEnd, zeroEndLess)
			zeroExpired[idx] = true
		}

		for ni < len(newOrder) && newRanges[newOrder[ni]].Start == curX {
			idx := newOrder[ni]
			ni++
			blockOTAHeapPush(&newByEnd, idx, newEndLess)
			blockOTAHeapPush(&newByIdx, idx, newIdxLess)
		}
		for zi < len(zeroOrder) && postZero[zeroOrder[zi]].start == curX {
			idx := zeroOrder[zi]
			zi++
			blockOTAHeapPush(&zeroByEnd, idx, zeroEndLess)
			blockOTAHeapPush(&zeroByAfter, idx, zeroAfterMore)
		}

		for len(newByIdx) > 0 && newExpired[newByIdx[0]] {
			blockOTAHeapPop(&newByIdx, newIdxLess)
		}
		for len(zeroByAfter) > 0 && zeroExpired[zeroByAfter[0]] {
			blockOTAHeapPop(&zeroByAfter, zeroAfterMore)
		}

		if len(newByIdx) > 0 && len(zeroByAfter) > 0 && int(newByIdx[0]) < postZero[zeroByAfter[0]].afterNew {
			return fmt.Errorf("%w: zero or erase overlaps earlier new range", ErrFormat)
		}
	}
	return nil
}

type blockOTACloseReader struct {
	io.Reader
	io.Closer
}

type blockOTABrotliReader struct {
	br  io.Reader
	lim *otaAtomicLimitReader
}

func (b *blockOTABrotliReader) Read(p []byte) (int, error) {
	n, err := b.br.Read(p)
	if err != nil && b.lim.tripped.Load() {
		return n, fmt.Errorf("%w: %s exceeds limit %d", ErrLimit, b.lim.what, b.lim.max)
	}
	return n, err
}

// WrapBrotliOpen wraps an opener for a system.new.dat.br stream so each pass reads decompressed
// brotli bytes while capping compressed input bytes at DefaultLimits().MaxReadBytes and closing
// the underlying stream when it implements io.Closer.
func WrapBrotliOpen(open func() (io.Reader, error)) func() (io.Reader, error) {
	return WrapBrotliOpenWithLimit(open, DefaultLimits().MaxReadBytes)
}

// WrapBrotliOpenWithLimit wraps an opener for a system.new.dat.br stream with a cumulative
// compressed-byte cap shared across all opened passes.
func WrapBrotliOpenWithLimit(open func() (io.Reader, error), maxCompressedBytes int64) func() (io.Reader, error) {
	if open == nil {
		return nil
	}
	var used atomic.Int64
	return func() (io.Reader, error) {
		if maxCompressedBytes < 0 {
			return nil, fmt.Errorf("%w: negative brotli read limit %d", ErrLimit, maxCompressedBytes)
		}
		r, err := open()
		if err != nil {
			return nil, err
		}
		if r == nil {
			return nil, fmt.Errorf("%w: nil brotli stream", ErrFormat)
		}
		lr := &otaAtomicLimitReader{
			r:    r,
			used: &used,
			max:  maxCompressedBytes,
			what: "brotli compressed stream",
		}
		br := &blockOTABrotliReader{
			br:  brotli.NewReader(bufio.NewReaderSize(lr, 256<<10)), // the decoder reads in small pieces
			lim: lr,
		}
		if c, ok := r.(io.Closer); ok {
			return &blockOTACloseReader{Reader: br, Closer: c}, nil
		}
		return br, nil
	}
}

// MultiPass provides a random-access io.ReaderAt view over a sequential block OTA stream
// (system.new.dat or system.new.dat.br) by caching requested blocks across bounded passes.
type MultiPass struct {
	open         func() (io.Reader, error)
	ranges       []BlockRange
	covered      []BlockRange
	disjoint     bool
	totalBlocks  int64
	size         int64
	cacheBytes   int64
	maxReadBytes int64
	maxPasses    int
	initErr      error

	mu         sync.Mutex
	cache      map[int64][]byte
	pinned     map[int64]struct{}
	wanted     map[int64]struct{}
	passes     int
	streamRead int64
	outBytes   int64
}

// NewMultiPass creates a multi-pass reader over the reconstructed image of totalBlocks 4096-byte
// blocks whose non-zero data is supplied in stream order by ranges from open, enforcing DefaultLimits.
func NewMultiPass(open func() (io.Reader, error), ranges []BlockRange, totalBlocks, cacheBytes int64, maxPasses int) *MultiPass {
	return NewMultiPassWithLimits(open, ranges, totalBlocks, cacheBytes, maxPasses, DefaultLimits())
}

// NewMultiPassWithLimits creates a multi-pass reader bounded by lim (MaxMetadata across ranges
// and cached blocks, and MaxReadBytes across decompressed stream bytes and ReadAt output).
func NewMultiPassWithLimits(open func() (io.Reader, error), ranges []BlockRange, totalBlocks, cacheBytes int64, maxPasses int, lim Limits) *MultiPass {
	m := &MultiPass{
		open:        open,
		totalBlocks: totalBlocks,
		cacheBytes:  cacheBytes,
		maxPasses:   maxPasses,
		cache:       make(map[int64][]byte),
		wanted:      make(map[int64]struct{}),
	}

	lim, err := otaNormalizeLimits(lim)
	if err != nil {
		m.initErr = err
		return m
	}
	m.maxReadBytes = lim.MaxReadBytes

	if open == nil {
		m.initErr = fmt.Errorf("%w: nil stream opener", ErrFormat)
		return m
	}
	if totalBlocks < 0 {
		m.initErr = fmt.Errorf("%w: negative total blocks %d", ErrFormat, totalBlocks)
		return m
	}
	sz, ok := otaMulInt64(totalBlocks, BlockOTABlockSize)
	if !ok {
		m.initErr = fmt.Errorf("%w: total image size overflow", ErrFormat)
		return m
	}
	m.size = sz

	if cacheBytes < 0 {
		m.initErr = fmt.Errorf("%w: negative cache limit %d", ErrLimit, cacheBytes)
		return m
	}
	if cacheBytes > lim.MaxMetadata {
		m.initErr = fmt.Errorf("%w: cache limit %d exceeds metadata limit %d", ErrLimit, cacheBytes, lim.MaxMetadata)
		return m
	}
	if maxPasses < 0 {
		m.initErr = fmt.Errorf("%w: negative max passes %d", ErrLimit, maxPasses)
		return m
	}

	rangesBytes, ok := otaMulInt64(int64(len(ranges)), blockOTARangeEntryBytes)
	peakRangesBytes, ok2 := otaMulInt64(rangesBytes, 2)
	if !ok || !ok2 || peakRangesBytes > lim.MaxMetadata || peakRangesBytes > math.MaxInt {
		m.initErr = fmt.Errorf("%w: transfer list ranges exceed metadata limit %d", ErrLimit, lim.MaxMetadata)
		return m
	}

	copied := make([]BlockRange, len(ranges))
	var streamBlocks int64
	for i, rg := range ranges {
		if rg.Start < 0 || rg.End <= rg.Start || rg.End > totalBlocks {
			m.initErr = fmt.Errorf("%w: range [%d,%d) outside [0,%d)", ErrFormat, rg.Start, rg.End, totalBlocks)
			return m
		}
		next, ok := otaAddInt64(streamBlocks, rg.End-rg.Start)
		if !ok || next > math.MaxInt64/BlockOTABlockSize {
			m.initErr = fmt.Errorf("%w: stream block count overflow", ErrFormat)
			return m
		}
		streamBlocks = next
		copied[i] = rg
	}
	streamBytes, ok := otaMulInt64(streamBlocks, BlockOTABlockSize)
	if !ok || streamBytes > lim.MaxReadBytes {
		m.initErr = fmt.Errorf("%w: block OTA stream size exceeds read limit %d", ErrLimit, lim.MaxReadBytes)
		return m
	}
	m.ranges = copied

	sorted := append([]BlockRange(nil), copied...)
	slices.SortFunc(sorted, func(a, b BlockRange) int {
		if a.Start != b.Start {
			return cmp.Compare(a.Start, b.Start)
		}
		return cmp.Compare(a.End, b.End)
	})

	disjoint := true
	nCov := 0
	for _, rg := range sorted {
		if nCov == 0 {
			sorted[0] = rg
			nCov = 1
			continue
		}
		last := &sorted[nCov-1]
		if rg.Start < last.End {
			disjoint = false
			if rg.End > last.End {
				last.End = rg.End
			}
		} else if rg.Start == last.End {
			last.End = rg.End
		} else {
			sorted[nCov] = rg
			nCov++
		}
	}
	var covered []BlockRange
	if nCov > 0 {
		covered = sorted[:nCov]
		if cap(covered)-len(covered) > len(covered) {
			tight := make([]BlockRange, len(covered))
			copy(tight, covered)
			covered = tight
		} else {
			covered = slices.Clip(covered)
		}
	}
	m.covered = covered
	m.disjoint = disjoint

	retainedMeta := (int64(len(m.ranges)) + int64(len(m.covered))) * blockOTARangeEntryBytes
	availCache := lim.MaxMetadata - retainedMeta
	if availCache < 0 {
		availCache = 0
	}
	if m.cacheBytes > availCache {
		m.cacheBytes = availCache
	}
	return m
}

// Size returns the total reconstructed image size in bytes.
func (m *MultiPass) Size() int64 {
	return m.size
}

// errMaxPasses marks a pass refused because the pass budget is spent (always with ErrLimit).
var errMaxPasses = errors.New("exceeded max passes")

// Passes returns the number of stream passes executed so far.
func (m *MultiPass) Passes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.passes
}

// setMaxPasses updates the pass cap for future passes and returns the previous cap.
func (m *MultiPass) setMaxPasses(maxPasses int) int {
	m.mu.Lock()
	prev := m.maxPasses
	m.maxPasses = maxPasses
	m.mu.Unlock()
	return prev
}

// pinCached marks all currently cached blocks as pinned so dropUnpinned retains them.
func (m *MultiPass) pinCached() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pinned == nil {
		m.pinned = make(map[int64]struct{}, len(m.cache))
	}
	for b := range m.cache {
		m.pinned[b] = struct{}{}
	}
}

// dropUnpinned evicts all cached blocks not marked pinned, freeing cache space for
// subsequent data waves without discarding pinned filesystem metadata.
func (m *MultiPass) dropUnpinned() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for b := range m.cache {
		if _, keep := m.pinned[b]; !keep {
			delete(m.cache, b)
		}
	}
}

func (m *MultiPass) hasWanted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.wanted) > 0
}

func (m *MultiPass) availCacheBlocks() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	maxBlks := m.cacheBytes / BlockOTABlockSize
	avail := maxBlks - int64(len(m.cache)) - int64(len(m.wanted))
	if avail < 0 {
		return 0
	}
	return avail
}

func (m *MultiPass) countNewCoveredBlocks(ranges [][2]int64) int64 {
	if len(ranges) == 0 {
		return 0
	}
	merged := append([][2]int64(nil), ranges...)
	slices.SortFunc(merged, func(a, b [2]int64) int {
		if a[0] != b[0] {
			return cmp.Compare(a[0], b[0])
		}
		return cmp.Compare(a[1], b[1])
	})
	n := 0
	for _, rg := range merged {
		first, last := rg[0], rg[1]
		if first < 0 {
			first = 0
		}
		if last >= m.totalBlocks {
			last = m.totalBlocks - 1
		}
		if first > last {
			continue
		}
		if n > 0 && first <= merged[n-1][1]+1 {
			if last > merged[n-1][1] {
				merged[n-1][1] = last
			}
		} else {
			merged[n] = [2]int64{first, last}
			n++
		}
	}
	merged = merged[:n]

	m.mu.Lock()
	defer m.mu.Unlock()
	var count int64
	for _, rg := range merged {
		firstBlk, lastBlk := rg[0], rg[1]
		covIdx := sort.Search(len(m.covered), func(i int) bool {
			return m.covered[i].End > firstBlk
		})
		for b := firstBlk; b <= lastBlk; {
			for covIdx < len(m.covered) && m.covered[covIdx].End <= b {
				covIdx++
			}
			if covIdx >= len(m.covered) {
				break
			}
			if b < m.covered[covIdx].Start {
				b = m.covered[covIdx].Start
				if b > lastBlk {
					break
				}
			}
			if _, cached := m.cache[b]; !cached {
				if _, wanted := m.wanted[b]; !wanted {
					count++
				}
			}
			b++
		}
	}
	return count
}

func (m *MultiPass) isCoveredLocked(blk int64) bool {
	idx := sort.Search(len(m.covered), func(i int) bool {
		return m.covered[i].End > blk
	})
	return idx < len(m.covered) && blk >= m.covered[idx].Start
}

func (m *MultiPass) allCoveredCachedLocked(firstBlk, lastBlk int64) bool {
	if firstBlk < 0 {
		firstBlk = 0
	}
	if lastBlk >= m.totalBlocks {
		lastBlk = m.totalBlocks - 1
	}
	if firstBlk > lastBlk {
		return true
	}
	covIdx := sort.Search(len(m.covered), func(i int) bool {
		return m.covered[i].End > firstBlk
	})
	for b := firstBlk; b <= lastBlk; {
		for covIdx < len(m.covered) && m.covered[covIdx].End <= b {
			covIdx++
		}
		if covIdx >= len(m.covered) {
			break
		}
		if b < m.covered[covIdx].Start {
			b = m.covered[covIdx].Start
			if b > lastBlk {
				break
			}
		}
		if _, ok := m.cache[b]; !ok {
			return false
		}
		b++
	}
	return true
}

func (m *MultiPass) readCachedBytesLocked(off int64, dst []byte) bool {
	if len(dst) == 0 {
		return true
	}
	if off < 0 || off > m.size || int64(len(dst)) > m.size-off {
		return false
	}
	done := 0
	for done < len(dst) {
		cur := off + int64(done)
		blk := cur / BlockOTABlockSize
		blkOff := int(cur % BlockOTABlockSize)
		step := int(BlockOTABlockSize) - blkOff
		if rem := len(dst) - done; step > rem {
			step = rem
		}
		if data, ok := m.cache[blk]; ok {
			copy(dst[done:done+step], data[blkOff:blkOff+step])
		} else if m.isCoveredLocked(blk) {
			return false
		} else {
			clear(dst[done : done+step])
		}
		done += step
	}
	return true
}

func (m *MultiPass) queueCoveredRangeLocked(firstBlk, lastBlk, maxBlks int64) ([]int64, bool) {
	if firstBlk < 0 {
		firstBlk = 0
	}
	if lastBlk >= m.totalBlocks {
		lastBlk = m.totalBlocks - 1
	}
	if firstBlk > lastBlk {
		return nil, false
	}
	hardMax := m.cacheBytes / BlockOTABlockSize
	if maxBlks > hardMax {
		maxBlks = hardMax
	}
	avail := maxBlks - int64(len(m.cache)) - int64(len(m.wanted))
	var added []int64
	capped := false
	covIdx := sort.Search(len(m.covered), func(i int) bool {
		return m.covered[i].End > firstBlk
	})
	for b := firstBlk; b <= lastBlk; {
		for covIdx < len(m.covered) && m.covered[covIdx].End <= b {
			covIdx++
		}
		if covIdx >= len(m.covered) {
			break
		}
		if b < m.covered[covIdx].Start {
			b = m.covered[covIdx].Start
			if b > lastBlk {
				break
			}
		}
		if _, cached := m.cache[b]; !cached {
			if _, wanted := m.wanted[b]; !wanted {
				if avail <= 0 {
					capped = true
					break
				}
				m.wanted[b] = struct{}{}
				added = append(added, b)
				avail--
			}
		}
		b++
	}
	return added, capped
}

func (m *MultiPass) queueCoveredRange(firstBlk, lastBlk, maxBlks int64) (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	added, capped := m.queueCoveredRangeLocked(firstBlk, lastBlk, maxBlks)
	return len(added), capped
}

// ReadAt serves bytes from cached blocks (and zeros for blocks never written by "new"). If any
// needed "new" block is not cached yet, ReadAt records all missing blocks for the request and
// returns ErrNeedPass.
func (m *MultiPass) ReadAt(p []byte, off int64) (int, error) {
	if m.initErr != nil {
		return 0, m.initErr
	}
	if off < 0 {
		return 0, fmt.Errorf("%w: negative offset %d", ErrFormat, off)
	}
	if off >= m.size {
		if len(p) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}

	want := len(p)
	eof := false
	if rem := m.size - off; int64(want) > rem {
		want = int(rem)
		eof = true
	}

	firstBlk := off / BlockOTABlockSize
	lastBlk := (off + int64(want) - 1) / BlockOTABlockSize

	m.mu.Lock()
	defer m.mu.Unlock()

	maxBlks := m.cacheBytes / BlockOTABlockSize
	availBlks := maxBlks - int64(len(m.cache)) - int64(len(m.wanted))
	var toAdd int64
	missing := false
	startCovIdx := sort.Search(len(m.covered), func(i int) bool {
		return m.covered[i].End > firstBlk
	})
	covIdx := startCovIdx
	for b := firstBlk; b <= lastBlk; {
		for covIdx < len(m.covered) && m.covered[covIdx].End <= b {
			covIdx++
		}
		if covIdx >= len(m.covered) {
			break
		}
		if b < m.covered[covIdx].Start {
			b = m.covered[covIdx].Start
			if b > lastBlk {
				break
			}
		}
		if _, ok := m.cache[b]; !ok {
			missing = true
			if _, already := m.wanted[b]; !already {
				toAdd++
				if len(m.pinned) == 0 {
					if toAdd > availBlks {
						return 0, fmt.Errorf("%w: block cache limit %d exceeded", ErrLimit, m.cacheBytes)
					}
				} else if toAdd > maxBlks {
					return 0, fmt.Errorf("%w: block cache limit %d exceeded", ErrLimit, m.cacheBytes)
				}
			}
		}
		b++
	}
	if missing {
		if toAdd > availBlks {
			// When metadata blocks are pinned (multiPassFS data waves), reclaim unpinned
			// cached blocks outside this read range so oversized single files can stream
			// across passes without hitting ErrLimit.
			needEvict := toAdd - availBlks
			var evictable int64
			for cb := range m.cache {
				if cb >= firstBlk && cb <= lastBlk {
					continue
				}
				if _, keep := m.pinned[cb]; keep {
					continue
				}
				evictable++
			}
			if evictable < needEvict {
				return 0, fmt.Errorf("%w: block cache limit %d exceeded", ErrLimit, m.cacheBytes)
			}
			for cb := range m.cache {
				if cb >= firstBlk && cb <= lastBlk {
					continue
				}
				if _, keep := m.pinned[cb]; keep {
					continue
				}
				delete(m.cache, cb)
			}
		}
		if toAdd > 0 {
			covIdx = startCovIdx
			for b := firstBlk; b <= lastBlk; {
				for covIdx < len(m.covered) && m.covered[covIdx].End <= b {
					covIdx++
				}
				if covIdx >= len(m.covered) {
					break
				}
				if b < m.covered[covIdx].Start {
					b = m.covered[covIdx].Start
					if b > lastBlk {
						break
					}
				}
				if _, ok := m.cache[b]; !ok {
					m.wanted[b] = struct{}{}
				}
				b++
			}
		}
		return 0, ErrNeedPass
	}

	if int64(want) > m.maxReadBytes-m.outBytes {
		return 0, fmt.Errorf("%w: block OTA output exceeds read limit %d", ErrLimit, m.maxReadBytes)
	}
	m.outBytes += int64(want)

	done := 0
	for done < want {
		cur := off + int64(done)
		blk := cur / BlockOTABlockSize
		blkOff := int(cur % BlockOTABlockSize)
		step := int(BlockOTABlockSize) - blkOff
		if rem := want - done; step > rem {
			step = rem
		}
		dst := p[done : done+step]
		if data, ok := m.cache[blk]; ok {
			copy(dst, data[blkOff:blkOff+step])
		} else {
			clear(dst)
		}
		done += step
	}

	if eof {
		return done, io.EOF
	}
	return done, nil
}

// Run executes work against m. Whenever work returns ErrNeedPass, Run performs one sequential
// pass over a fresh open() stream to cache the wanted blocks (retaining already-cached blocks
// within cacheBytes) and retries work, up to maxPasses passes.
func (m *MultiPass) Run(work func(io.ReaderAt) error) error {
	if m.initErr != nil {
		return m.initErr
	}
	if work == nil {
		return fmt.Errorf("%w: nil work function", ErrFormat)
	}
	for {
		err := work(m)
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrNeedPass) {
			return err
		}
		if err := m.runPass(); err != nil {
			return err
		}
	}
}

func (m *MultiPass) runPass() error {
	return m.runPassWithHook(nil)
}

// runPassWithHook executes one sequential stream pass for all currently wanted blocks.
// When onBlock is non-nil and the transfer list ranges are disjoint, onBlock is invoked
// under m.mu as each wanted block arrives; any newly queued block numbers it returns
// (added via queueCoveredRangeLocked) are merged into the active pass.
func (m *MultiPass) runPassWithHook(onBlock func(blk int64, data []byte) []int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.passes >= m.maxPasses {
		return fmt.Errorf("%w: %w (%d)", ErrLimit, errMaxPasses, m.maxPasses)
	}
	if len(m.wanted) == 0 {
		return fmt.Errorf("%w: pass requested with no wanted blocks", ErrFormat)
	}
	needBlks := int64(len(m.cache)) + int64(len(m.wanted))
	needBytes, ok := otaMulInt64(needBlks, BlockOTABlockSize)
	if !ok || needBytes > m.cacheBytes {
		return fmt.Errorf("%w: block cache limit %d exceeded", ErrLimit, m.cacheBytes)
	}

	var initialWanted map[int64]struct{}
	if onBlock != nil && m.disjoint {
		initialWanted = make(map[int64]struct{}, len(m.wanted))
		for b := range m.wanted {
			initialWanted[b] = struct{}{}
		}
	}

	wantSlice := make([]int64, 0, len(m.wanted))
	for b := range m.wanted {
		wantSlice = append(wantSlice, b)
	}
	slices.Sort(wantSlice)
	remaining := len(m.wanted)

	lastRangeIdx := len(m.ranges) - 1
	if !m.disjoint {
		lastRangeIdx = -1
		for i := len(m.ranges) - 1; i >= 0; i-- {
			rg := m.ranges[i]
			wi := sort.Search(len(wantSlice), func(j int) bool {
				return wantSlice[j] >= rg.Start
			})
			if wi < len(wantSlice) && wantSlice[wi] < rg.End {
				lastRangeIdx = i
				break
			}
		}
		if lastRangeIdx < 0 {
			return fmt.Errorf("%w: wanted blocks missing from stream", ErrFormat)
		}
	}

	rawStream, err := m.open()
	if err != nil {
		if errors.Is(err, ErrLimit) || errors.Is(err, ErrFormat) || errors.Is(err, ErrUnsupported) {
			return err
		}
		return fmt.Errorf("%w: open block OTA stream: %v", ErrFormat, err)
	}
	if rawStream == nil {
		return fmt.Errorf("%w: nil block OTA stream", ErrFormat)
	}
	if c, ok := rawStream.(io.Closer); ok {
		defer c.Close()
	}

	r := &otaLimitReader{
		r:    rawStream,
		used: &m.streamRead,
		max:  m.maxReadBytes,
		what: "block OTA stream",
	}

	wrapStreamErr := func(err error) error {
		if errors.Is(err, ErrLimit) || errors.Is(err, ErrFormat) {
			return err
		}
		return fmt.Errorf("%w: block OTA stream: %v", ErrFormat, err)
	}

	for i, rg := range m.ranges {
		if m.disjoint && remaining == 0 {
			break
		}
		if !m.disjoint && i > lastRangeIdx {
			break
		}
		cur := rg.Start
		wi := sort.Search(len(wantSlice), func(j int) bool {
			return wantSlice[j] >= rg.Start
		})
		for wi < len(wantSlice) && wantSlice[wi] < rg.End {
			target := wantSlice[wi]
			if m.disjoint {
				if _, still := m.wanted[target]; !still {
					wi++
					continue
				}
			}
			if target > cur {
				skipBytes, ok := otaMulInt64(target-cur, BlockOTABlockSize)
				if !ok {
					return fmt.Errorf("%w: skip size overflow", ErrFormat)
				}
				if skipBytes > m.maxReadBytes-m.streamRead {
					return fmt.Errorf("%w: block OTA stream exceeds read limit %d", ErrLimit, m.maxReadBytes)
				}
				if _, err := io.CopyN(io.Discard, r, skipBytes); err != nil {
					return wrapStreamErr(err)
				}
				cur = target
			}
			if BlockOTABlockSize > m.maxReadBytes-m.streamRead {
				return fmt.Errorf("%w: block OTA stream exceeds read limit %d", ErrLimit, m.maxReadBytes)
			}
			buf := m.cache[target]
			if buf == nil {
				buf = make([]byte, BlockOTABlockSize)
			}
			if _, err := io.ReadFull(r, buf); err != nil {
				return wrapStreamErr(err)
			}
			m.cache[target] = buf
			if m.disjoint {
				delete(m.wanted, target)
				remaining--
			}
			cur++
			if onBlock != nil && m.disjoint {
				delete(initialWanted, target)
				if extra := onBlock(target, buf); len(extra) > 0 {
					wantSlice = append(wantSlice, extra...)
					slices.Sort(wantSlice)
					remaining += len(extra)
					wi = sort.Search(len(wantSlice), func(j int) bool {
						return wantSlice[j] > target
					})
				} else {
					wi++
				}
			} else {
				wi++
			}
			if m.disjoint && remaining == 0 {
				break
			}
		}
		needTailSkip := !(m.disjoint && remaining == 0) && !(!m.disjoint && i == lastRangeIdx)
		if needTailSkip && cur < rg.End {
			skipBytes, ok := otaMulInt64(rg.End-cur, BlockOTABlockSize)
			if !ok {
				return fmt.Errorf("%w: tail skip size overflow", ErrFormat)
			}
			if skipBytes > m.maxReadBytes-m.streamRead {
				return fmt.Errorf("%w: block OTA stream exceeds read limit %d", ErrLimit, m.maxReadBytes)
			}
			if _, err := io.CopyN(io.Discard, r, skipBytes); err != nil {
				return wrapStreamErr(err)
			}
		}
	}

	if !m.disjoint {
		for b := range m.wanted {
			if _, ok := m.cache[b]; !ok {
				return fmt.Errorf("%w: block %d missing from stream", ErrFormat, b)
			}
		}
		clear(m.wanted)
	} else if onBlock != nil {
		if len(initialWanted) > 0 {
			return fmt.Errorf("%w: %d wanted blocks missing from stream", ErrFormat, len(initialWanted))
		}
	} else if remaining != 0 {
		return fmt.Errorf("%w: %d wanted blocks missing from stream", ErrFormat, remaining)
	}

	m.passes++
	return nil
}
