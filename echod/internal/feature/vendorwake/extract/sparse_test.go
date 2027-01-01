package extract

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"unsafe"
)

func sparseTestLoadExt4(t testing.TB) []byte {
	t.Helper()
	rawGz, err := os.ReadFile(filepath.Join("testdata", "ext4-4k.img.gz"))
	if err != nil {
		t.Fatalf("read ext4-4k.img.gz: %v", err)
	}
	gr, err := gzip.NewReader(bytes.NewReader(rawGz))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gr.Close()
	data, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("gunzip ext4-4k.img.gz: %v", err)
	}
	return data
}

// sparseTestChunk describes one chunk for sparseTestEncode.
type sparseTestChunk struct {
	kind   uint16
	blocks uint32
	data   []byte // RAW payload, 4-byte FILL pattern, 4-byte CRC32, or empty for DONT_CARE
}

func sparseTestEncode(blkSz uint32, totalBlks uint32, chunks []sparseTestChunk) []byte {
	var buf bytes.Buffer
	var hdr [28]byte
	binary.LittleEndian.PutUint32(hdr[0:4], sparseMagic)
	binary.LittleEndian.PutUint16(hdr[4:6], sparseMajorVersion)
	binary.LittleEndian.PutUint16(hdr[6:8], sparseMinorVersion)
	binary.LittleEndian.PutUint16(hdr[8:10], sparseFileHdrMinSize)
	binary.LittleEndian.PutUint16(hdr[10:12], sparseChunkHdrMinSize)
	binary.LittleEndian.PutUint32(hdr[12:16], blkSz)
	binary.LittleEndian.PutUint32(hdr[16:20], totalBlks)
	binary.LittleEndian.PutUint32(hdr[20:24], uint32(len(chunks)))
	binary.LittleEndian.PutUint32(hdr[24:28], 0)
	buf.Write(hdr[:])

	var chdr [12]byte
	for _, ch := range chunks {
		binary.LittleEndian.PutUint16(chdr[0:2], ch.kind)
		binary.LittleEndian.PutUint16(chdr[2:4], 0)
		binary.LittleEndian.PutUint32(chdr[4:8], ch.blocks)
		binary.LittleEndian.PutUint32(chdr[8:12], uint32(12+len(ch.data)))
		buf.Write(chdr[:])
		buf.Write(ch.data)
	}
	return buf.Bytes()
}

func sparseTestIsAllZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// sparseTestFromRaw builds a sparse image mixing RAW, zero FILL, DONT_CARE, and CRC32 chunks.
func sparseTestFromRaw(t testing.TB, raw []byte, blkSz uint32) []byte {
	t.Helper()
	if len(raw)%int(blkSz) != 0 {
		t.Fatalf("raw size %d not a multiple of block size %d", len(raw), blkSz)
	}
	totalBlks := uint32(len(raw) / int(blkSz))
	var chunks []sparseTestChunk
	zeroToggle := 0

	for b := uint32(0); b < totalBlks; {
		off := int(b) * int(blkSz)
		if sparseTestIsAllZero(raw[off : off+int(blkSz)]) {
			runStart := b
			b++
			for b < totalBlks && sparseTestIsAllZero(raw[int(b)*int(blkSz):int(b+1)*int(blkSz)]) {
				b++
			}
			runBlks := b - runStart
			if zeroToggle%2 == 0 {
				chunks = append(chunks, sparseTestChunk{
					kind:   sparseChunkFill,
					blocks: runBlks,
					data:   []byte{0, 0, 0, 0},
				})
			} else {
				chunks = append(chunks, sparseTestChunk{
					kind:   sparseChunkDontCare,
					blocks: runBlks,
				})
			}
			zeroToggle++
			continue
		}

		// Collect up to 8 non-zero blocks into a RAW chunk.
		runStart := b
		b++
		for b < totalBlks && b-runStart < 8 && !sparseTestIsAllZero(raw[int(b)*int(blkSz):int(b+1)*int(blkSz)]) {
			b++
		}
		chunks = append(chunks, sparseTestChunk{
			kind:   sparseChunkRaw,
			blocks: b - runStart,
			data:   raw[int(runStart)*int(blkSz) : int(b)*int(blkSz)],
		})
	}

	// Add a trailing CRC32 chunk to confirm it is accepted and ignored.
	chunks = append(chunks, sparseTestChunk{
		kind:   sparseChunkCRC32,
		blocks: 0,
		data:   []byte{0x12, 0x34, 0x56, 0x78},
	})

	return sparseTestEncode(blkSz, totalBlks, chunks)
}

func TestSparseRoundTripExt4(t *testing.T) {
	raw := sparseTestLoadExt4(t)
	sparseImg := sparseTestFromRaw(t, raw, 4096)

	if !IsSparse(bytes.NewReader(sparseImg)) {
		t.Fatal("IsSparse returned false for valid sparse image")
	}
	if IsSparse(bytes.NewReader(raw)) {
		t.Fatal("IsSparse returned true for raw ext4 image")
	}
	if IsSparse(nil) {
		t.Fatal("IsSparse returned true for nil reader")
	}
	if IsSparse(bytes.NewReader([]byte{0x3a, 0xff})) {
		t.Fatal("IsSparse returned true for 2-byte input")
	}

	sr, sz, err := OpenSparse(bytes.NewReader(sparseImg), int64(len(sparseImg)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenSparse: %v", err)
	}
	if sz != int64(len(raw)) {
		t.Fatalf("size = %d, want %d", sz, len(raw))
	}

	// Full read byte-for-byte comparison.
	got := make([]byte, len(raw))
	n, err := sr.ReadAt(got, 0)
	if err != nil {
		t.Fatalf("ReadAt full: n=%d err=%v", n, err)
	}
	if n != len(raw) {
		t.Fatalf("ReadAt full: n=%d, want %d", n, len(raw))
	}
	if !bytes.Equal(got, raw) {
		t.Fatal("expanded sparse image differs from raw ext4 image")
	}

	// Unaligned and cross-chunk reads.
	steps := []int{17, 1000, 4097, 13107, 65537}
	for _, step := range steps {
		buf := make([]byte, step)
		for off := int64(0); off < sz; off += int64(step) {
			n, err := sr.ReadAt(buf, off)
			wantN := step
			wantEOF := false
			if off+int64(wantN) > sz {
				wantN = int(sz - off)
				wantEOF = true
			}
			if n != wantN {
				t.Fatalf("step=%d off=%d: n=%d, want %d (err=%v)", step, off, n, wantN, err)
			}
			if wantEOF && err != io.EOF {
				t.Fatalf("step=%d off=%d: err=%v, want io.EOF", step, off, err)
			}
			if !wantEOF && err != nil {
				t.Fatalf("step=%d off=%d: unexpected err=%v", step, off, err)
			}
			if !bytes.Equal(buf[:n], raw[off:off+int64(n)]) {
				t.Fatalf("step=%d off=%d: data mismatch", step, off)
			}
		}
	}

	// Edge cases: negative offset, EOF offset, zero-length read.
	if _, err := sr.ReadAt(make([]byte, 4), -1); !errors.Is(err, ErrFormat) {
		t.Fatalf("negative offset err = %v, want ErrFormat", err)
	}
	if n, err := sr.ReadAt(make([]byte, 4), sz); n != 0 || err != io.EOF {
		t.Fatalf("at EOF: n=%d err=%v, want 0, io.EOF", n, err)
	}
	if n, err := sr.ReadAt(nil, sz); n != 0 || err != nil {
		t.Fatalf("zero len at EOF: n=%d err=%v, want 0, nil", n, err)
	}
}

func TestSparseNonZeroFillUnaligned(t *testing.T) {
	const blkSz = 64
	rawBlk := make([]byte, blkSz)
	for i := range rawBlk {
		rawBlk[i] = byte(i + 1)
	}
	fillPat := []byte{0xDE, 0xAD, 0xBE, 0xEF}
	expected := make([]byte, 3*blkSz)
	copy(expected[0:blkSz], rawBlk)
	for i := blkSz; i < 2*blkSz; i++ {
		expected[i] = fillPat[(i-blkSz)%4]
	}
	// Block 2 is DONT_CARE (zeros).

	img := sparseTestEncode(blkSz, 3, []sparseTestChunk{
		{kind: sparseChunkRaw, blocks: 1, data: rawBlk},
		{kind: sparseChunkFill, blocks: 1, data: fillPat},
		{kind: sparseChunkDontCare, blocks: 1},
	})

	sr, sz, err := OpenSparse(bytes.NewReader(img), int64(len(img)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenSparse: %v", err)
	}
	if sz != int64(len(expected)) {
		t.Fatalf("size = %d, want %d", sz, len(expected))
	}

	for off := 0; off < len(expected); off++ {
		for length := 1; length <= len(expected)-off; length += 7 {
			buf := make([]byte, length)
			n, err := sr.ReadAt(buf, int64(off))
			if err != nil || n != length {
				t.Fatalf("ReadAt(off=%d, len=%d): n=%d err=%v", off, length, n, err)
			}
			if !bytes.Equal(buf, expected[off:off+length]) {
				t.Fatalf("mismatch at off=%d len=%d: got %x want %x", off, length, buf, expected[off:off+length])
			}
		}
	}
}

func TestSparseLimits(t *testing.T) {
	raw := make([]byte, 4096*10)
	for i := range raw {
		raw[i] = byte(i)
	}
	img := sparseTestFromRaw(t, raw, 4096)

	// Tiny metadata limit must fail with ErrLimit before allocating.
	lim := DefaultLimits()
	lim.MaxMetadata = 16
	if _, _, err := OpenSparse(bytes.NewReader(img), int64(len(img)), lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("small MaxMetadata err = %v, want ErrLimit", err)
	}

	// Tiny read limit must fail with ErrLimit.
	lim = DefaultLimits()
	lim.MaxReadBytes = 100
	sr, _, err := OpenSparse(bytes.NewReader(img), int64(len(img)), lim)
	if err == nil {
		buf := make([]byte, len(raw))
		_, err = sr.ReadAt(buf, 0)
	}
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("small MaxReadBytes err = %v, want ErrLimit", err)
	}
}

func TestSparseNegativeAndZeroLimits(t *testing.T) {
	img := sparseTestEncode(4096, 1, []sparseTestChunk{
		{kind: sparseChunkDontCare, blocks: 1},
	})

	negMeta := DefaultLimits()
	negMeta.MaxMetadata = -1
	if _, _, err := OpenSparse(bytes.NewReader(img), int64(len(img)), negMeta); !errors.Is(err, ErrLimit) {
		t.Fatalf("negative MaxMetadata err = %v, want ErrLimit", err)
	}

	negRead := DefaultLimits()
	negRead.MaxReadBytes = -1
	if _, _, err := OpenSparse(bytes.NewReader(img), int64(len(img)), negRead); !errors.Is(err, ErrLimit) {
		t.Fatalf("negative MaxReadBytes err = %v, want ErrLimit", err)
	}

	// Explicit zero MaxReadBytes in a non-zero Limits must be enforced, not silently defaulted.
	zeroRead := DefaultLimits()
	zeroRead.MaxReadBytes = 0
	if _, _, err := OpenSparse(bytes.NewReader(img), int64(len(img)), zeroRead); !errors.Is(err, ErrLimit) {
		t.Fatalf("zero MaxReadBytes err = %v, want ErrLimit", err)
	}
}

func TestSparseSyntheticReadBudget(t *testing.T) {
	// 16 blocks (64 KiB) each of DONT_CARE and FILL in a ~64-byte sparse file.
	img := sparseTestEncode(4096, 32, []sparseTestChunk{
		{kind: sparseChunkDontCare, blocks: 16},
		{kind: sparseChunkFill, blocks: 16, data: []byte{0x11, 0x22, 0x33, 0x44}},
	})

	for _, tc := range []struct {
		name string
		off  int64
	}{
		{name: "dont-care", off: 0},
		{name: "fill", off: 16 * 4096},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lim := DefaultLimits()
			lim.MaxReadBytes = 4096
			sr, _, err := OpenSparse(bytes.NewReader(img), int64(len(img)), lim)
			if err != nil {
				t.Fatalf("OpenSparse: %v", err)
			}
			// First 2048-byte read fits within the remaining budget.
			buf := make([]byte, 2048)
			if n, err := sr.ReadAt(buf, tc.off); err != nil || n != len(buf) {
				t.Fatalf("initial ReadAt: n=%d err=%v", n, err)
			}
			// Reading another 4096 bytes must hit ErrLimit rather than synthesizing unbounded output.
			big := make([]byte, 4096)
			if _, err := sr.ReadAt(big, tc.off+2048); !errors.Is(err, ErrLimit) {
				t.Fatalf("over-budget ReadAt err = %v, want ErrLimit", err)
			}
		})
	}
}

func TestSparseFillAndChunkEntryBounds(t *testing.T) {
	if got := int64(unsafe.Sizeof(sparseChunk{})); got > sparseChunkEntryBytes {
		t.Fatalf("sizeof(sparseChunk) = %d exceeds sparseChunkEntryBytes = %d", got, sparseChunkEntryBytes)
	}

	pat := []byte{0xAA, 0xBB, 0xCC, 0xDD}
	img := sparseTestEncode(4096, 4, []sparseTestChunk{
		{kind: sparseChunkFill, blocks: 4, data: pat},
	})
	sr, sz, err := OpenSparse(bytes.NewReader(img), int64(len(img)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenSparse: %v", err)
	}
	if sz != 4*4096 {
		t.Fatalf("size = %d, want %d", sz, 4*4096)
	}

	for _, tc := range []struct {
		off int64
		n   int
	}{
		{0, 1},
		{1, 3},
		{2, 5},
		{3, 17},
		{1, 4099},
		{0, 4 * 4096},
	} {
		buf := make([]byte, tc.n)
		gotN, err := sr.ReadAt(buf, tc.off)
		if err != nil || gotN != tc.n {
			t.Fatalf("ReadAt(off=%d, n=%d) = (%d, %v)", tc.off, tc.n, gotN, err)
		}
		for i, b := range buf {
			want := pat[(int(tc.off)+i)&3]
			if b != want {
				t.Fatalf("ReadAt(off=%d, n=%d)[%d] = 0x%02x, want 0x%02x", tc.off, tc.n, i, b, want)
			}
		}
	}
}

func TestSparseDamagedAndInvalid(t *testing.T) {
	valid := sparseTestEncode(4096, 2, []sparseTestChunk{
		{kind: sparseChunkFill, blocks: 1, data: []byte{1, 2, 3, 4}},
		{kind: sparseChunkDontCare, blocks: 1},
	})

	mutate := func(fn func(b []byte)) []byte {
		cp := append([]byte(nil), valid...)
		fn(cp)
		return cp
	}

	tests := []struct {
		name string
		data []byte
		want error
	}{
		{
			name: "empty",
			data: nil,
			want: ErrFormat,
		},
		{
			name: "short header",
			data: valid[:20],
			want: ErrFormat,
		},
		{
			name: "bad magic",
			data: mutate(func(b []byte) { b[0] ^= 0xff }),
			want: ErrFormat,
		},
		{
			name: "unsupported major version",
			data: mutate(func(b []byte) { binary.LittleEndian.PutUint16(b[4:6], 2) }),
			want: ErrUnsupported,
		},
		{
			name: "unsupported minor version",
			data: mutate(func(b []byte) { binary.LittleEndian.PutUint16(b[6:8], 1) }),
			want: ErrUnsupported,
		},
		{
			name: "small file header size",
			data: mutate(func(b []byte) { binary.LittleEndian.PutUint16(b[8:10], 16) }),
			want: ErrFormat,
		},
		{
			name: "small chunk header size",
			data: mutate(func(b []byte) { binary.LittleEndian.PutUint16(b[10:12], 8) }),
			want: ErrFormat,
		},
		{
			name: "block size not multiple of 4",
			data: mutate(func(b []byte) { binary.LittleEndian.PutUint32(b[12:16], 10) }),
			want: ErrFormat,
		},
		{
			name: "block size zero",
			data: mutate(func(b []byte) { binary.LittleEndian.PutUint32(b[12:16], 0) }),
			want: ErrFormat,
		},
		{
			name: "huge total chunks",
			data: mutate(func(b []byte) { binary.LittleEndian.PutUint32(b[20:24], 0xffffffff) }),
			want: ErrLimit,
		},
		{
			name: "truncated chunk",
			data: valid[:len(valid)-3],
			want: ErrFormat,
		},
		{
			name: "unknown chunk type",
			data: mutate(func(b []byte) { binary.LittleEndian.PutUint16(b[28:30], 0xCAC9) }),
			want: ErrFormat,
		},
		{
			name: "total blocks mismatch",
			data: mutate(func(b []byte) { binary.LittleEndian.PutUint32(b[16:20], 5) }),
			want: ErrFormat,
		},
		{
			name: "fill wrong payload length",
			data: sparseTestEncode(4096, 1, []sparseTestChunk{
				{kind: sparseChunkFill, blocks: 1, data: []byte{1, 2}},
			}),
			want: ErrFormat,
		},
		{
			name: "dont care non-empty payload",
			data: sparseTestEncode(4096, 1, []sparseTestChunk{
				{kind: sparseChunkDontCare, blocks: 1, data: []byte{0}},
			}),
			want: ErrFormat,
		},
		{
			name: "raw size mismatch",
			data: sparseTestEncode(4096, 1, []sparseTestChunk{
				{kind: sparseChunkRaw, blocks: 1, data: []byte{1, 2, 3, 4}},
			}),
			want: ErrFormat,
		},
		{
			name: "crc32 non-zero blocks",
			data: sparseTestEncode(4096, 0, []sparseTestChunk{
				{kind: sparseChunkCRC32, blocks: 1, data: []byte{1, 2, 3, 4}},
			}),
			want: ErrFormat,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := OpenSparse(bytes.NewReader(tc.data), int64(len(tc.data)), DefaultLimits())
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func FuzzSparse(f *testing.F) {
	small := sparseTestEncode(64, 3, []sparseTestChunk{
		{kind: sparseChunkRaw, blocks: 1, data: bytes.Repeat([]byte{0x5a}, 64)},
		{kind: sparseChunkFill, blocks: 1, data: []byte{1, 2, 3, 4}},
		{kind: sparseChunkDontCare, blocks: 1},
		{kind: sparseChunkCRC32, blocks: 0, data: []byte{0, 0, 0, 0}},
	})
	f.Add(small)
	f.Add(sparseTestFromRaw(f, sparseTestLoadExt4(f), 4096))

	f.Fuzz(func(t *testing.T, data []byte) {
		lim := DefaultLimits()
		lim.MaxMetadata = 1 << 20
		lim.MaxReadBytes = 2 << 20

		cr := &CountingReaderAt{R: bytes.NewReader(data), Max: lim.MaxReadBytes}
		_ = IsSparse(cr)

		cr2 := &CountingReaderAt{R: bytes.NewReader(data), Max: lim.MaxReadBytes}
		sr, sz, err := OpenSparse(cr2, int64(len(data)), lim)
		if err != nil {
			if cr2.Read > lim.MaxReadBytes {
				t.Fatalf("read %d exceeds MaxReadBytes %d", cr2.Read, lim.MaxReadBytes)
			}
			return
		}
		var buf [512]byte
		offsets := []int64{0, 1, sz / 2, sz - 10}
		for _, off := range offsets {
			if off < 0 {
				continue
			}
			_, _ = sr.ReadAt(buf[:], off)
		}
		if cr2.Read > lim.MaxReadBytes {
			t.Fatalf("read %d exceeds MaxReadBytes %d", cr2.Read, lim.MaxReadBytes)
		}
	})
}
