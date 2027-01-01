package extract

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"sync/atomic"
)

const (
	sparseMagic           uint32 = 0xed26ff3a
	sparseMajorVersion    uint16 = 1
	sparseMinorVersion    uint16 = 0
	sparseFileHdrMinSize  uint16 = 28
	sparseChunkHdrMinSize uint16 = 12

	sparseChunkRaw      uint16 = 0xCAC1
	sparseChunkFill     uint16 = 0xCAC2
	sparseChunkDontCare uint16 = 0xCAC3
	sparseChunkCRC32    uint16 = 0xCAC4

	// sparseChunkEntryBytes is the conservative memory cost accounted per chunk table entry.
	sparseChunkEntryBytes int64 = 32
)

// containerAddInt64 adds two non-negative int64 values, returning false on negative input or overflow.
func containerAddInt64(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}

// containerMulInt64 multiplies two non-negative int64 values, returning false on negative input or overflow.
func containerMulInt64(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > math.MaxInt64/b {
		return 0, false
	}
	return a * b, true
}

// containerBoundedReaderAt enforces a total byte read cap safely across concurrent ReadAt calls.
type containerBoundedReaderAt struct {
	r   io.ReaderAt
	max int64
	cur atomic.Int64
}

func containerWrapReaderAt(r io.ReaderAt, maxBytes int64) io.ReaderAt {
	return &containerBoundedReaderAt{r: r, max: maxBytes}
}

func (b *containerBoundedReaderAt) charge(need int64) error {
	if need < 0 || b.max < 0 {
		return ErrLimit
	}
	if need == 0 {
		return nil
	}
	for {
		cur := b.cur.Load()
		if cur < 0 || cur > b.max || need > b.max-cur {
			return ErrLimit
		}
		if b.cur.CompareAndSwap(cur, cur+need) {
			return nil
		}
	}
}

func (b *containerBoundedReaderAt) ReadAt(p []byte, off int64) (int, error) {
	need := int64(len(p))
	if err := b.charge(need); err != nil {
		return 0, err
	}
	n, err := b.r.ReadAt(p, off)
	got := int64(n)
	if got < 0 {
		got = 0
	}
	if got > need {
		got = need
	}
	if short := need - got; short > 0 {
		b.cur.Add(-short)
	}
	return n, err
}

// containerReadFullAt reads exactly len(p) bytes at off, accepting io.EOF when all bytes were read.
func containerReadFullAt(r io.ReaderAt, p []byte, off int64) error {
	if len(p) == 0 {
		return nil
	}
	n, err := r.ReadAt(p, off)
	if n == len(p) && (err == nil || err == io.EOF) {
		return nil
	}
	if err == nil {
		return fmt.Errorf("%w: short read (%d of %d bytes)", ErrFormat, n, len(p))
	}
	if errors.Is(err, ErrLimit) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrFormat, err)
}

// IsSparse reports whether r begins with the Android sparse image magic (0xed26ff3a).
func IsSparse(r io.ReaderAt) bool {
	if r == nil {
		return false
	}
	var buf [4]byte
	n, err := r.ReadAt(buf[:], 0)
	if n != len(buf) || (err != nil && err != io.EOF) {
		return false
	}
	return binary.LittleEndian.Uint32(buf[:]) == sparseMagic
}

type sparseChunk struct {
	outStart int64
	outEnd   int64
	srcOff   int64
	fill     [4]byte
	kind     uint16
}

type sparseReader struct {
	br     *containerBoundedReaderAt
	size   int64
	chunks []sparseChunk
}

// OpenSparse validates an Android sparse image (version 1.0), builds its chunk index within
// lim.MaxMetadata, and returns a random-access view of the expanded image and its size in bytes.
func OpenSparse(r io.ReaderAt, size int64, lim Limits) (io.ReaderAt, int64, error) {
	if r == nil || size < int64(sparseFileHdrMinSize) {
		return nil, 0, fmt.Errorf("%w: sparse image too small", ErrFormat)
	}
	lim, err := normalizeExtractLimits(lim)
	if err != nil {
		return nil, 0, err
	}
	br := &containerBoundedReaderAt{r: r, max: lim.MaxReadBytes}

	var hdr [sparseFileHdrMinSize]byte
	if err := containerReadFullAt(br, hdr[:], 0); err != nil {
		return nil, 0, err
	}
	magic := binary.LittleEndian.Uint32(hdr[0:4])
	if magic != sparseMagic {
		return nil, 0, fmt.Errorf("%w: bad sparse magic 0x%08x", ErrFormat, magic)
	}
	major := binary.LittleEndian.Uint16(hdr[4:6])
	minor := binary.LittleEndian.Uint16(hdr[6:8])
	if major != sparseMajorVersion || minor != sparseMinorVersion {
		return nil, 0, fmt.Errorf("%w: sparse version %d.%d", ErrUnsupported, major, minor)
	}
	fileHdrSz := binary.LittleEndian.Uint16(hdr[8:10])
	chunkHdrSz := binary.LittleEndian.Uint16(hdr[10:12])
	blkSz := binary.LittleEndian.Uint32(hdr[12:16])
	totalBlks := binary.LittleEndian.Uint32(hdr[16:20])
	totalChunks := binary.LittleEndian.Uint32(hdr[20:24])

	if fileHdrSz < sparseFileHdrMinSize || int64(fileHdrSz) > size {
		return nil, 0, fmt.Errorf("%w: invalid sparse file header size %d", ErrFormat, fileHdrSz)
	}
	if chunkHdrSz < sparseChunkHdrMinSize {
		return nil, 0, fmt.Errorf("%w: invalid sparse chunk header size %d", ErrFormat, chunkHdrSz)
	}
	if blkSz < 4 || blkSz%4 != 0 {
		return nil, 0, fmt.Errorf("%w: invalid sparse block size %d", ErrFormat, blkSz)
	}

	totalSize, ok := containerMulInt64(int64(totalBlks), int64(blkSz))
	if !ok {
		return nil, 0, fmt.Errorf("%w: sparse image size overflow", ErrFormat)
	}

	tableBytes, ok := containerMulInt64(int64(totalChunks), sparseChunkEntryBytes)
	if !ok || tableBytes > lim.MaxMetadata || tableBytes > math.MaxInt || int64(totalChunks) > math.MaxInt {
		return nil, 0, fmt.Errorf("%w: sparse chunk table exceeds metadata limit", ErrLimit)
	}
	maxPossibleChunks := (size - int64(fileHdrSz)) / int64(chunkHdrSz)
	if int64(totalChunks) > maxPossibleChunks {
		return nil, 0, fmt.Errorf("%w: sparse chunk count %d exceeds file size", ErrFormat, totalChunks)
	}

	chunks := make([]sparseChunk, 0, int(totalChunks))
	srcPos := int64(fileHdrSz)
	outPos := int64(0)
	var chdr [sparseChunkHdrMinSize]byte

	for i := uint32(0); i < totalChunks; i++ {
		hdrEnd, ok := containerAddInt64(srcPos, int64(chunkHdrSz))
		if !ok || hdrEnd > size {
			return nil, 0, fmt.Errorf("%w: truncated sparse chunk header %d", ErrFormat, i)
		}
		if err := containerReadFullAt(br, chdr[:], srcPos); err != nil {
			return nil, 0, err
		}
		chunkType := binary.LittleEndian.Uint16(chdr[0:2])
		chunkBlks := binary.LittleEndian.Uint32(chdr[4:8])
		chunkTotalSz := binary.LittleEndian.Uint32(chdr[8:12])

		if chunkTotalSz < uint32(chunkHdrSz) {
			return nil, 0, fmt.Errorf("%w: sparse chunk %d total size %d smaller than header", ErrFormat, i, chunkTotalSz)
		}
		nextSrcPos, ok := containerAddInt64(srcPos, int64(chunkTotalSz))
		if !ok || nextSrcPos > size {
			return nil, 0, fmt.Errorf("%w: sparse chunk %d extends past end of file", ErrFormat, i)
		}
		dataOff := hdrEnd
		dataLen := int64(chunkTotalSz) - int64(chunkHdrSz)

		outLen, ok := containerMulInt64(int64(chunkBlks), int64(blkSz))
		if !ok {
			return nil, 0, fmt.Errorf("%w: sparse chunk %d output size overflow", ErrFormat, i)
		}

		switch chunkType {
		case sparseChunkRaw:
			if dataLen != outLen {
				return nil, 0, fmt.Errorf("%w: sparse RAW chunk %d size mismatch (%d != %d)", ErrFormat, i, dataLen, outLen)
			}
			if outLen > 0 {
				outEnd, ok := containerAddInt64(outPos, outLen)
				if !ok || outEnd > totalSize {
					return nil, 0, fmt.Errorf("%w: sparse chunk %d exceeds total blocks", ErrFormat, i)
				}
				chunks = append(chunks, sparseChunk{
					outStart: outPos,
					outEnd:   outEnd,
					srcOff:   dataOff,
					kind:     sparseChunkRaw,
				})
				outPos = outEnd
			}

		case sparseChunkFill:
			if dataLen != 4 {
				return nil, 0, fmt.Errorf("%w: sparse FILL chunk %d data size %d != 4", ErrFormat, i, dataLen)
			}
			var fill [4]byte
			if err := containerReadFullAt(br, fill[:], dataOff); err != nil {
				return nil, 0, err
			}
			if outLen > 0 {
				outEnd, ok := containerAddInt64(outPos, outLen)
				if !ok || outEnd > totalSize {
					return nil, 0, fmt.Errorf("%w: sparse chunk %d exceeds total blocks", ErrFormat, i)
				}
				chunks = append(chunks, sparseChunk{
					outStart: outPos,
					outEnd:   outEnd,
					fill:     fill,
					kind:     sparseChunkFill,
				})
				outPos = outEnd
			}

		case sparseChunkDontCare:
			if dataLen != 0 {
				return nil, 0, fmt.Errorf("%w: sparse DONT_CARE chunk %d has non-zero payload %d", ErrFormat, i, dataLen)
			}
			if outLen > 0 {
				outEnd, ok := containerAddInt64(outPos, outLen)
				if !ok || outEnd > totalSize {
					return nil, 0, fmt.Errorf("%w: sparse chunk %d exceeds total blocks", ErrFormat, i)
				}
				chunks = append(chunks, sparseChunk{
					outStart: outPos,
					outEnd:   outEnd,
					kind:     sparseChunkDontCare,
				})
				outPos = outEnd
			}

		case sparseChunkCRC32:
			if chunkBlks != 0 || dataLen != 4 {
				return nil, 0, fmt.Errorf("%w: invalid sparse CRC32 chunk %d", ErrFormat, i)
			}

		default:
			return nil, 0, fmt.Errorf("%w: unknown sparse chunk type 0x%04x", ErrFormat, chunkType)
		}

		srcPos = nextSrcPos
	}

	if outPos != totalSize {
		return nil, 0, fmt.Errorf("%w: sparse chunk output %d != declared size %d", ErrFormat, outPos, totalSize)
	}

	return &sparseReader{
		br:     br,
		size:   totalSize,
		chunks: chunks,
	}, totalSize, nil
}

func (s *sparseReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("%w: negative offset %d", ErrFormat, off)
	}
	if off >= s.size {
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
	if rem := s.size - off; int64(want) > rem {
		want = int(rem)
		eof = true
	}

	idx := sort.Search(len(s.chunks), func(i int) bool {
		return s.chunks[i].outEnd > off
	})

	done := 0
	for done < want {
		cur := off + int64(done)
		for idx < len(s.chunks) && s.chunks[idx].outEnd <= cur {
			idx++
		}
		if idx >= len(s.chunks) || cur < s.chunks[idx].outStart {
			return done, fmt.Errorf("%w: missing sparse chunk at offset %d", ErrFormat, cur)
		}
		ch := s.chunks[idx]
		avail := ch.outEnd - cur
		step := int64(want - done)
		if step > avail {
			step = avail
		}
		dst := p[done : done+int(step)]

		switch ch.kind {
		case sparseChunkRaw:
			srcOff := ch.srcOff + (cur - ch.outStart)
			if err := containerReadFullAt(s.br, dst, srcOff); err != nil {
				return done, err
			}
		case sparseChunkDontCare:
			if err := s.br.charge(int64(len(dst))); err != nil {
				return done, err
			}
			clear(dst)
		case sparseChunkFill:
			if err := s.br.charge(int64(len(dst))); err != nil {
				return done, err
			}
			if ch.fill == [4]byte{} {
				clear(dst)
			} else {
				phase := int((cur - ch.outStart) & 3)
				n := len(dst)
				if n > 4 {
					n = 4
				}
				for i := 0; i < n; i++ {
					dst[i] = ch.fill[(phase+i)&3]
				}
				for copied := n; copied < len(dst); {
					copied += copy(dst[copied:], dst[:copied])
				}
			}
		default:
			return done, fmt.Errorf("%w: invalid chunk kind 0x%04x", ErrFormat, ch.kind)
		}

		done += int(step)
	}

	if eof {
		return done, io.EOF
	}
	return done, nil
}
