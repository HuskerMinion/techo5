package extract

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"testing"

	"github.com/ulikunitz/xz"
	"google.golang.org/protobuf/encoding/protowire"
)

type payloadTestExt struct {
	startBlock uint64
	numBlocks  uint64
}

type payloadTestOp struct {
	opType  uint64
	hasType bool
	data    []byte // nil for ZERO or explicit override
	dataOff *uint64
	dataLen *uint64
	extents []payloadTestExt
}

type payloadTestPart struct {
	name       string
	hasNewSize bool
	newSize    uint64
	ops        []payloadTestOp
}

func payloadTestCompressXZ(t testing.TB, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	xw, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatalf("xz.NewWriter: %v", err)
	}
	if _, err := xw.Write(raw); err != nil {
		t.Fatalf("xz write: %v", err)
	}
	if err := xw.Close(); err != nil {
		t.Fatalf("xz close: %v", err)
	}
	return buf.Bytes()
}

func payloadTestBuild(blockSize uint32, metaSig []byte, parts []payloadTestPart) []byte {
	var dataBlob bytes.Buffer
	var manifest []byte

	if blockSize != 0 {
		manifest = protowire.AppendTag(manifest, 3, protowire.VarintType)
		manifest = protowire.AppendVarint(manifest, uint64(blockSize))
	}

	for _, part := range parts {
		var pb []byte
		pb = protowire.AppendTag(pb, 1, protowire.BytesType)
		pb = protowire.AppendString(pb, part.name)

		if part.hasNewSize {
			var info []byte
			info = protowire.AppendTag(info, 1, protowire.VarintType)
			info = protowire.AppendVarint(info, part.newSize)
			pb = protowire.AppendTag(pb, 7, protowire.BytesType)
			pb = protowire.AppendBytes(pb, info)
		}

		for _, op := range part.ops {
			var ob []byte
			if op.hasType {
				ob = protowire.AppendTag(ob, 1, protowire.VarintType)
				ob = protowire.AppendVarint(ob, op.opType)
			}

			var offVal, lenVal uint64
			hasOff, hasLen := false, false
			if len(op.data) > 0 {
				offVal = uint64(dataBlob.Len())
				lenVal = uint64(len(op.data))
				dataBlob.Write(op.data)
				hasOff = true
				hasLen = true
			}
			if op.dataOff != nil {
				offVal = *op.dataOff
				hasOff = true
			}
			if op.dataLen != nil {
				lenVal = *op.dataLen
				hasLen = true
			}
			if hasOff {
				ob = protowire.AppendTag(ob, 2, protowire.VarintType)
				ob = protowire.AppendVarint(ob, offVal)
			}
			if hasLen {
				ob = protowire.AppendTag(ob, 3, protowire.VarintType)
				ob = protowire.AppendVarint(ob, lenVal)
			}
			for _, ext := range op.extents {
				var eb []byte
				eb = protowire.AppendTag(eb, 1, protowire.VarintType)
				eb = protowire.AppendVarint(eb, ext.startBlock)
				eb = protowire.AppendTag(eb, 2, protowire.VarintType)
				eb = protowire.AppendVarint(eb, ext.numBlocks)
				ob = protowire.AppendTag(ob, 6, protowire.BytesType)
				ob = protowire.AppendBytes(ob, eb)
			}

			pb = protowire.AppendTag(pb, 8, protowire.BytesType)
			pb = protowire.AppendBytes(pb, ob)
		}

		manifest = protowire.AppendTag(manifest, 13, protowire.BytesType)
		manifest = protowire.AppendBytes(manifest, pb)
	}

	var out bytes.Buffer
	var hdr [payloadHeaderSize]byte
	copy(hdr[0:4], payloadMagic)
	binary.BigEndian.PutUint64(hdr[4:12], payloadMajorVersion)
	binary.BigEndian.PutUint64(hdr[12:20], uint64(len(manifest)))
	binary.BigEndian.PutUint32(hdr[20:24], uint32(len(metaSig)))
	out.Write(hdr[:])
	out.Write(manifest)
	out.Write(metaSig)
	out.Write(dataBlob.Bytes())
	return out.Bytes()
}

// payloadTestFromExt4 builds a full payload containing a "system" partition mixing REPLACE,
// REPLACE_XZ (including multi-extent ops), and ZERO ops, plus a "boot" partition with a delta op.
func payloadTestFromExt4(t testing.TB, raw []byte) []byte {
	t.Helper()
	const blkSz = 4096
	if len(raw)%blkSz != 0 {
		t.Fatalf("raw size %d not block-aligned", len(raw))
	}
	totalBlocks := len(raw) / blkSz

	var nonZeroRuns []payloadTestExt
	var ops []payloadTestOp

	for b := 0; b < totalBlocks; {
		if sparseTestIsAllZero(raw[b*blkSz : (b+1)*blkSz]) {
			start := b
			b++
			for b < totalBlocks && sparseTestIsAllZero(raw[b*blkSz:(b+1)*blkSz]) {
				b++
			}
			ops = append(ops, payloadTestOp{
				opType:  payloadOpZero,
				hasType: true,
				extents: []payloadTestExt{{startBlock: uint64(start), numBlocks: uint64(b - start)}},
			})
			continue
		}
		start := b
		b++
		for b < totalBlocks && b-start < 8 && !sparseTestIsAllZero(raw[b*blkSz:(b+1)*blkSz]) {
			b++
		}
		nonZeroRuns = append(nonZeroRuns, payloadTestExt{startBlock: uint64(start), numBlocks: uint64(b - start)})
	}

	// Pair up runs occasionally into multi-extent ops and alternate REPLACE and REPLACE_XZ.
	for i := 0; i < len(nonZeroRuns); {
		var exts []payloadTestExt
		var plain bytes.Buffer
		exts = append(exts, nonZeroRuns[i])
		plain.Write(raw[nonZeroRuns[i].startBlock*blkSz : (nonZeroRuns[i].startBlock+nonZeroRuns[i].numBlocks)*blkSz])
		i++
		if i < len(nonZeroRuns) && len(ops)%3 == 0 {
			exts = append(exts, nonZeroRuns[i])
			plain.Write(raw[nonZeroRuns[i].startBlock*blkSz : (nonZeroRuns[i].startBlock+nonZeroRuns[i].numBlocks)*blkSz])
			i++
		}
		if len(ops)%2 == 0 {
			ops = append(ops, payloadTestOp{
				opType:  payloadOpReplace,
				hasType: true,
				data:    plain.Bytes(),
				extents: exts,
			})
		} else {
			ops = append(ops, payloadTestOp{
				opType:  payloadOpReplaceXZ,
				hasType: true,
				data:    payloadTestCompressXZ(t, plain.Bytes()),
				extents: exts,
			})
		}
	}

	parts := []payloadTestPart{
		{
			name: "boot",
			ops: []payloadTestOp{
				{
					opType:  4, // SOURCE_COPY (delta op)
					hasType: true,
					extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}},
				},
			},
		},
		{
			name:       "system",
			hasNewSize: true,
			newSize:    uint64(len(raw)),
			ops:        ops,
		},
	}

	return payloadTestBuild(blkSz, []byte("dummy-metadata-sig"), parts)
}

func TestPayloadRoundTripExt4(t *testing.T) {
	raw := sparseTestLoadExt4(t)
	payloadImg := payloadTestFromExt4(t, raw)

	if !IsPayload(bytes.NewReader(payloadImg)) {
		t.Fatal("IsPayload returned false for valid payload")
	}
	if IsPayload(bytes.NewReader(raw)) {
		t.Fatal("IsPayload returned true for raw ext4 image")
	}
	if IsPayload(nil) {
		t.Fatal("IsPayload returned true for nil")
	}

	pr, sz, err := OpenPayload(bytes.NewReader(payloadImg), int64(len(payloadImg)), DefaultLimits(), "system")
	if err != nil {
		t.Fatalf("OpenPayload system: %v", err)
	}
	if sz != int64(len(raw)) {
		t.Fatalf("size = %d, want %d", sz, len(raw))
	}

	// Full read comparison.
	got := make([]byte, len(raw))
	n, err := pr.ReadAt(got, 0)
	if err != nil || n != len(raw) {
		t.Fatalf("ReadAt full: n=%d err=%v", n, err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatal("payload system image differs from raw ext4 image")
	}

	// Varied unaligned and cross-op reads.
	for _, step := range []int{17, 1000, 4097, 20003} {
		buf := make([]byte, step)
		for off := int64(0); off < sz; off += int64(step) {
			n, err := pr.ReadAt(buf, off)
			wantN := step
			wantEOF := false
			if off+int64(wantN) > sz {
				wantN = int(sz - off)
				wantEOF = true
			}
			if n != wantN {
				t.Fatalf("step=%d off=%d: n=%d want %d (err=%v)", step, off, n, wantN, err)
			}
			if wantEOF && err != io.EOF {
				t.Fatalf("step=%d off=%d: err=%v want io.EOF", step, off, err)
			}
			if !wantEOF && err != nil {
				t.Fatalf("step=%d off=%d: err=%v", step, off, err)
			}
			if !bytes.Equal(buf[:n], raw[off:off+int64(n)]) {
				t.Fatalf("step=%d off=%d: data mismatch", step, off)
			}
		}
	}

	// Edge cases.
	if _, err := pr.ReadAt(make([]byte, 4), -1); !errors.Is(err, ErrFormat) {
		t.Fatalf("negative offset err = %v, want ErrFormat", err)
	}
	if n, err := pr.ReadAt(make([]byte, 4), sz); n != 0 || err != io.EOF {
		t.Fatalf("at EOF: n=%d err=%v, want 0, io.EOF", n, err)
	}
	if n, err := pr.ReadAt(nil, sz); n != 0 || err != nil {
		t.Fatalf("zero len at EOF: n=%d err=%v, want 0, nil", n, err)
	}

	// Delta partition must be refused with ErrUnsupported.
	if _, _, err := OpenPayload(bytes.NewReader(payloadImg), int64(len(payloadImg)), DefaultLimits(), "boot"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("boot delta partition err = %v, want ErrUnsupported", err)
	}

	// Missing partition returns ErrNotFound.
	if _, _, err := OpenPayload(bytes.NewReader(payloadImg), int64(len(payloadImg)), DefaultLimits(), "vendor"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing partition err = %v, want ErrNotFound", err)
	}
}

func TestPayloadDeltaOpsRefused(t *testing.T) {
	deltaTypes := []uint64{2, 3, 4, 5, 7, 9, 10, 14}
	for _, opType := range deltaTypes {
		t.Run(fmt.Sprintf("type=%d", opType), func(t *testing.T) {
			img := payloadTestBuild(4096, nil, []payloadTestPart{
				{
					name: "system",
					ops: []payloadTestOp{
						{
							opType:  opType,
							hasType: true,
							extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}},
						},
					},
				},
			})
			if _, _, err := OpenPayload(bytes.NewReader(img), int64(len(img)), DefaultLimits(), "system"); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("opType %d err = %v, want ErrUnsupported", opType, err)
			}
		})
	}
}

func TestPayloadLimitsAndBombGuard(t *testing.T) {
	// XZ decompression bomb: op declares 1 block (4096 B) dst, but XZ stream expands to 2 blocks (8192 B).
	xzTwoBlocks := payloadTestCompressXZ(t, bytes.Repeat([]byte{0x77}, 8192))
	bombImg := payloadTestBuild(4096, nil, []payloadTestPart{
		{
			name: "system",
			ops: []payloadTestOp{
				{
					opType:  payloadOpReplaceXZ,
					hasType: true,
					data:    xzTwoBlocks,
					extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}},
				},
			},
		},
	})
	pr, _, err := OpenPayload(bytes.NewReader(bombImg), int64(len(bombImg)), DefaultLimits(), "system")
	if err != nil {
		t.Fatalf("OpenPayload bombImg: %v", err)
	}
	if _, err := pr.ReadAt(make([]byte, 4096), 0); !errors.Is(err, ErrLimit) {
		t.Fatalf("oversized XZ output err = %v, want ErrLimit", err)
	}

	// Metadata cap on manifest size.
	lim := DefaultLimits()
	lim.MaxMetadata = 4
	if _, _, err := OpenPayload(bytes.NewReader(bombImg), int64(len(bombImg)), lim, "system"); !errors.Is(err, ErrLimit) {
		t.Fatalf("small MaxMetadata on manifest err = %v, want ErrLimit", err)
	}

	// Metadata cap on decompressed op buffer.
	xzOneBlock := payloadTestCompressXZ(t, bytes.Repeat([]byte{0x33}, 4096))
	validXZ := payloadTestBuild(4096, nil, []payloadTestPart{
		{
			name: "system",
			ops: []payloadTestOp{
				{
					opType:  payloadOpReplaceXZ,
					hasType: true,
					data:    xzOneBlock,
					extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}},
				},
			},
		},
	})
	lim = DefaultLimits()
	lim.MaxMetadata = 1024
	pr2, _, err := OpenPayload(bytes.NewReader(validXZ), int64(len(validXZ)), lim, "system")
	if err != nil {
		t.Fatalf("OpenPayload validXZ: %v", err)
	}
	if _, err := pr2.ReadAt(make([]byte, 64), 0); !errors.Is(err, ErrLimit) {
		t.Fatalf("small MaxMetadata on op decompress err = %v, want ErrLimit", err)
	}

	// MaxReadBytes cap.
	lim = DefaultLimits()
	lim.MaxReadBytes = 16
	if _, _, err := OpenPayload(bytes.NewReader(validXZ), int64(len(validXZ)), lim, "system"); !errors.Is(err, ErrLimit) {
		t.Fatalf("small MaxReadBytes err = %v, want ErrLimit", err)
	}
}

func TestPayloadDamaged(t *testing.T) {
	blk := bytes.Repeat([]byte{0x11}, 4096)
	valid := payloadTestBuild(4096, nil, []payloadTestPart{
		{
			name: "system",
			ops: []payloadTestOp{
				{
					opType:  payloadOpReplace,
					hasType: true,
					data:    blk,
					extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}},
				},
			},
		},
	})

	mutate := func(fn func(b []byte)) []byte {
		cp := append([]byte(nil), valid...)
		fn(cp)
		return cp
	}

	nonZeroLen := uint64(16)
	badOff := uint64(999999)

	tests := []struct {
		name string
		data []byte
		want error
	}{
		{name: "empty", data: nil, want: ErrFormat},
		{name: "short header", data: valid[:16], want: ErrFormat},
		{name: "bad magic", data: mutate(func(b []byte) { b[0] = 'X' }), want: ErrFormat},
		{name: "unsupported major version", data: mutate(func(b []byte) { binary.BigEndian.PutUint64(b[4:12], 1) }), want: ErrUnsupported},
		{name: "zero manifest size", data: mutate(func(b []byte) { binary.BigEndian.PutUint64(b[12:20], 0) }), want: ErrFormat},
		{name: "truncated payload", data: valid[:len(valid)-10], want: ErrFormat},
		{
			name: "missing op type",
			data: payloadTestBuild(4096, nil, []payloadTestPart{
				{
					name: "system",
					ops: []payloadTestOp{
						{hasType: false, extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}}},
					},
				},
			}),
			want: ErrFormat,
		},
		{
			name: "ZERO with non-zero data_length",
			data: payloadTestBuild(4096, nil, []payloadTestPart{
				{
					name: "system",
					ops: []payloadTestOp{
						{opType: payloadOpZero, hasType: true, dataLen: &nonZeroLen, extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}}},
					},
				},
			}),
			want: ErrFormat,
		},
		{
			name: "REPLACE size mismatch",
			data: payloadTestBuild(4096, nil, []payloadTestPart{
				{
					name: "system",
					ops: []payloadTestOp{
						{opType: payloadOpReplace, hasType: true, data: []byte{1, 2, 3, 4}, extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}}},
					},
				},
			}),
			want: ErrFormat,
		},
		{
			name: "REPLACE offset past EOF",
			data: payloadTestBuild(4096, nil, []payloadTestPart{
				{
					name: "system",
					ops: []payloadTestOp{
						{opType: payloadOpReplace, hasType: true, data: blk, dataOff: &badOff, extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}}},
					},
				},
			}),
			want: ErrFormat,
		},
		{
			name: "overlapping extents",
			data: payloadTestBuild(4096, nil, []payloadTestPart{
				{
					name: "system",
					ops: []payloadTestOp{
						{opType: payloadOpZero, hasType: true, extents: []payloadTestExt{{startBlock: 0, numBlocks: 2}}},
						{opType: payloadOpZero, hasType: true, extents: []payloadTestExt{{startBlock: 1, numBlocks: 2}}},
					},
				},
			}),
			want: ErrFormat,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := OpenPayload(bytes.NewReader(tc.data), int64(len(tc.data)), DefaultLimits(), "system")
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	// Corrupt XZ and BZ2 payloads must return ErrFormat on ReadAt.
	for _, tc := range []struct {
		name   string
		opType uint64
	}{
		{name: "corrupt XZ", opType: payloadOpReplaceXZ},
		{name: "corrupt BZ2", opType: payloadOpReplaceBZ},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := payloadTestBuild(4096, nil, []payloadTestPart{
				{
					name: "system",
					ops: []payloadTestOp{
						{
							opType:  tc.opType,
							hasType: true,
							data:    []byte("not valid compressed data at all"),
							extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}},
						},
					},
				},
			})
			pr, _, err := OpenPayload(bytes.NewReader(img), int64(len(img)), DefaultLimits(), "system")
			if err != nil {
				t.Fatalf("OpenPayload: %v", err)
			}
			if _, err := pr.ReadAt(make([]byte, 64), 0); !errors.Is(err, ErrFormat) {
				t.Fatalf("ReadAt err = %v, want ErrFormat", err)
			}
		})
	}

	// Protobuf group tag in manifest must be refused with ErrFormat (no recursive group skip).
	var groupManifest []byte
	groupManifest = protowire.AppendTag(groupManifest, 99, protowire.StartGroupType)
	groupManifest = protowire.AppendTag(groupManifest, 99, protowire.EndGroupType)
	var groupImg bytes.Buffer
	var ghdr [payloadHeaderSize]byte
	copy(ghdr[0:4], payloadMagic)
	binary.BigEndian.PutUint64(ghdr[4:12], payloadMajorVersion)
	binary.BigEndian.PutUint64(ghdr[12:20], uint64(len(groupManifest)))
	groupImg.Write(ghdr[:])
	groupImg.Write(groupManifest)
	if _, _, err := OpenPayload(bytes.NewReader(groupImg.Bytes()), int64(groupImg.Len()), DefaultLimits(), "system"); !errors.Is(err, ErrFormat) {
		t.Fatalf("group tag err = %v, want ErrFormat", err)
	}
}

// payloadTestBuildXZWithDict builds a minimal, checksum-valid single-stream XZ payload containing
// one LZMA2 uncompressed chunk with the given LZMA2 dictionary property byte (0=4 KiB, 26=32 MiB,
// 36=1 GiB).
func payloadTestBuildXZWithDict(prop byte, raw []byte) []byte {
	var out bytes.Buffer

	var shdr [12]byte
	copy(shdr[0:6], []byte{0xfd, '7', 'z', 'X', 'Z', 0x00})
	shdr[6] = 0x00
	shdr[7] = 0x01 // CRC32 check
	binary.LittleEndian.PutUint32(shdr[8:12], crc32.ChecksumIEEE(shdr[6:8]))
	out.Write(shdr[:])

	var bhdr [12]byte
	bhdr[0] = 0x02 // (2+1)*4 = 12 bytes
	bhdr[1] = 0x00 // 1 filter, no sizes
	bhdr[2] = 0x21 // LZMA2 filter ID
	bhdr[3] = 0x01 // 1 property byte
	bhdr[4] = prop
	binary.LittleEndian.PutUint32(bhdr[8:12], crc32.ChecksumIEEE(bhdr[0:8]))
	out.Write(bhdr[:])

	var comp bytes.Buffer
	comp.WriteByte(0x01) // LZMA2 uncompressed chunk with dictionary reset
	comp.WriteByte(byte((len(raw) - 1) >> 8))
	comp.WriteByte(byte((len(raw) - 1) & 0xff))
	comp.Write(raw)
	comp.WriteByte(0x00) // LZMA2 end of payload
	out.Write(comp.Bytes())

	for pad := (4 - (comp.Len() % 4)) % 4; pad > 0; pad-- {
		out.WriteByte(0x00)
	}

	var chk [4]byte
	binary.LittleEndian.PutUint32(chk[:], crc32.ChecksumIEEE(raw))
	out.Write(chk[:])

	unpaddedSize := uint64(len(bhdr) + comp.Len() + len(chk))
	var idx []byte
	idx = append(idx, 0x00)
	idx = protowire.AppendVarint(idx, 1)
	idx = protowire.AppendVarint(idx, unpaddedSize)
	idx = protowire.AppendVarint(idx, uint64(len(raw)))
	for len(idx)%4 != 0 {
		idx = append(idx, 0x00)
	}
	var idxCRC [4]byte
	binary.LittleEndian.PutUint32(idxCRC[:], crc32.ChecksumIEEE(idx))
	idx = append(idx, idxCRC[:]...)
	out.Write(idx)

	var ftr [12]byte
	binary.LittleEndian.PutUint32(ftr[4:8], uint32(len(idx)/4-1))
	ftr[8] = 0x00
	ftr[9] = 0x01
	binary.LittleEndian.PutUint32(ftr[0:4], crc32.ChecksumIEEE(ftr[4:10]))
	ftr[10] = 'Y'
	ftr[11] = 'Z'
	out.Write(ftr[:])

	return out.Bytes()
}

func TestPayloadXZDictCapRejected(t *testing.T) {
	want := bytes.Repeat([]byte{0x5a}, 4096)

	// Verify the synthetic XZ stream decodes cleanly when its dictionary is within the 16 MiB cap.
	smallXZ := payloadTestBuildXZWithDict(0, want) // 4 KiB dict
	okImg := payloadTestBuild(4096, nil, []payloadTestPart{
		{
			name: "system",
			ops: []payloadTestOp{
				{
					opType:  payloadOpReplaceXZ,
					hasType: true,
					data:    smallXZ,
					extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}},
				},
			},
		},
	})
	pr, _, err := OpenPayload(bytes.NewReader(okImg), int64(len(okImg)), DefaultLimits(), "system")
	if err != nil {
		t.Fatalf("OpenPayload 4 KiB dict: %v", err)
	}
	got := make([]byte, len(want))
	if _, err := pr.ReadAt(got, 0); err != nil {
		t.Fatalf("ReadAt 4 KiB dict: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("4 KiB dict XZ output mismatch")
	}

	// Dictionaries above the 16 MiB cap (32 MiB and 1 GiB) must be rejected without allocating.
	for _, tc := range []struct {
		name string
		prop byte
	}{
		{name: "32 MiB dict", prop: 26},
		{name: "1 GiB dict", prop: 36},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bigDictXZ := payloadTestBuildXZWithDict(tc.prop, want)
			img := payloadTestBuild(4096, nil, []payloadTestPart{
				{
					name: "system",
					ops: []payloadTestOp{
						{
							opType:  payloadOpReplaceXZ,
							hasType: true,
							data:    bigDictXZ,
							extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}},
						},
					},
				},
			})
			pr, _, err := OpenPayload(bytes.NewReader(img), int64(len(img)), DefaultLimits(), "system")
			if err != nil {
				t.Fatalf("OpenPayload: %v", err)
			}
			if _, err := pr.ReadAt(make([]byte, 4096), 0); err == nil {
				t.Fatalf("ReadAt with %s unexpectedly succeeded", tc.name)
			}
		})
	}
}

func TestPayloadSharedMetadataBudget(t *testing.T) {
	// 20 ZERO ops + 1 REPLACE_XZ op = 21 ops and 21 extents -> tableMeta = 21 * (64 + 64) = 2688 B.
	var ops []payloadTestOp
	for i := uint64(0); i < 20; i++ {
		ops = append(ops, payloadTestOp{
			opType:  payloadOpZero,
			hasType: true,
			extents: []payloadTestExt{{startBlock: i, numBlocks: 1}},
		})
	}
	xzBlk := payloadTestCompressXZ(t, bytes.Repeat([]byte{0x44}, 4096))
	ops = append(ops, payloadTestOp{
		opType:  payloadOpReplaceXZ,
		hasType: true,
		data:    xzBlk,
		extents: []payloadTestExt{{startBlock: 20, numBlocks: 1}},
	})
	img := payloadTestBuild(4096, nil, []payloadTestPart{
		{name: "system", ops: ops},
	})
	manifestSize := int64(binary.BigEndian.Uint64(img[12:20]))
	tableMeta := int64(len(ops)) * (payloadOpMetaBytes + payloadExtentMetaBytes)

	// OpenPayload must share MaxMetadata between manifestBuf and the parsed op/extent tables.
	lim := DefaultLimits()
	lim.MaxMetadata = tableMeta + manifestSize/2
	if _, _, err := OpenPayload(bytes.NewReader(img), int64(len(img)), lim, "system"); !errors.Is(err, ErrLimit) {
		t.Fatalf("manifest+table over budget err = %v, want ErrLimit", err)
	}

	// OpenPayload succeeds when manifest+table fit, but ReadAt must subtract tableMeta from the
	// budget available for the decompressed op buffer (4096 B).
	lim = DefaultLimits()
	lim.MaxMetadata = 4096 + tableMeta - 512
	pr, _, err := OpenPayload(bytes.NewReader(img), int64(len(img)), lim, "system")
	if err != nil {
		t.Fatalf("OpenPayload within manifest+table budget: %v", err)
	}
	if _, err := pr.ReadAt(make([]byte, 64), 20*4096); !errors.Is(err, ErrLimit) {
		t.Fatalf("table+opBuffer over budget err = %v, want ErrLimit", err)
	}
}

func TestPayloadDecompCacheThrashBound(t *testing.T) {
	// Two 32 KiB compressed ops with interleaved 4 KiB extents.
	zeros32K := make([]byte, 8*4096)
	xzA := payloadTestCompressXZ(t, zeros32K)
	xzB := payloadTestCompressXZ(t, zeros32K)

	var extA, extB []payloadTestExt
	for i := uint64(0); i < 8; i++ {
		extA = append(extA, payloadTestExt{startBlock: i * 2, numBlocks: 1})
		extB = append(extB, payloadTestExt{startBlock: i*2 + 1, numBlocks: 1})
	}
	img := payloadTestBuild(4096, nil, []payloadTestPart{
		{
			name: "system",
			ops: []payloadTestOp{
				{opType: payloadOpReplaceXZ, hasType: true, data: xzA, extents: extA},
				{opType: payloadOpReplaceXZ, hasType: true, data: xzB, extents: extB},
			},
		},
	})

	lim := DefaultLimits()
	lim.MaxReadBytes = 128 << 10 // allows 4 x 32 KiB decompressions, far above compressed size
	pr, _, err := OpenPayload(bytes.NewReader(img), int64(len(img)), lim, "system")
	if err != nil {
		t.Fatalf("OpenPayload: %v", err)
	}

	var buf [16]byte
	for i := 0; i < 4; i++ {
		off := int64(i%2) * 4096
		if _, err := pr.ReadAt(buf[:], off); err != nil {
			t.Fatalf("read #%d unexpected err: %v", i+1, err)
		}
	}
	if _, err := pr.ReadAt(buf[:], 0); !errors.Is(err, ErrLimit) {
		t.Fatalf("5th alternating read err = %v, want ErrLimit", err)
	}
}

func TestPayloadNegativeAndZeroLimits(t *testing.T) {
	img := payloadTestBuild(4096, nil, []payloadTestPart{
		{
			name: "system",
			ops: []payloadTestOp{
				{opType: payloadOpZero, hasType: true, extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}}},
			},
		},
	})

	negCases := []struct {
		name string
		mod  func(*Limits)
	}{
		{"MaxFileSize", func(l *Limits) { l.MaxFileSize = -1 }},
		{"MaxDirEntries", func(l *Limits) { l.MaxDirEntries = -1 }},
		{"MaxDepth", func(l *Limits) { l.MaxDepth = -1 }},
		{"MaxSymlinks", func(l *Limits) { l.MaxSymlinks = -1 }},
		{"MaxMetadata", func(l *Limits) { l.MaxMetadata = -1 }},
		{"MaxReadBytes", func(l *Limits) { l.MaxReadBytes = -1 }},
	}
	for _, tc := range negCases {
		t.Run("negative_"+tc.name, func(t *testing.T) {
			lim := DefaultLimits()
			tc.mod(&lim)
			if _, _, err := OpenPayload(bytes.NewReader(img), int64(len(img)), lim, "system"); !errors.Is(err, ErrLimit) {
				t.Fatalf("err = %v, want ErrLimit", err)
			}
		})
	}

	// Explicit zero on a non-zero Limits struct must fail closed rather than falling back to defaults.
	if _, _, err := OpenPayload(bytes.NewReader(img), int64(len(img)), Limits{MaxReadBytes: 1 << 20}, "system"); !errors.Is(err, ErrLimit) {
		t.Fatalf("explicit zero MaxMetadata err = %v, want ErrLimit", err)
	}
	if _, _, err := OpenPayload(bytes.NewReader(img), int64(len(img)), Limits{MaxMetadata: 1 << 20}, "system"); !errors.Is(err, ErrLimit) {
		t.Fatalf("explicit zero MaxReadBytes err = %v, want ErrLimit", err)
	}

	// Zero-value Limits{} still expands to DefaultLimits.
	if _, _, err := OpenPayload(bytes.NewReader(img), int64(len(img)), Limits{}, "system"); err != nil {
		t.Fatalf("zero-value Limits{} err = %v, want nil", err)
	}
}

func TestPayloadVirtualSizeReadAtBound(t *testing.T) {
	img := payloadTestBuild(4096, nil, []payloadTestPart{
		{
			name:       "system",
			hasNewSize: true,
			newSize:    1 << 40, // 1 TiB virtual partition with 0 ops
		},
	})
	lim := DefaultLimits()
	lim.MaxReadBytes = 16 << 10
	pr, sz, err := OpenPayload(bytes.NewReader(img), int64(len(img)), lim, "system")
	if err != nil {
		t.Fatalf("OpenPayload: %v", err)
	}
	if sz != 1<<40 {
		t.Fatalf("size = %d, want %d", sz, int64(1<<40))
	}
	buf := make([]byte, 4096)
	for i := int64(0); i < 4; i++ {
		if _, err := pr.ReadAt(buf, i*4096); err != nil {
			t.Fatalf("read #%d unexpected err: %v", i+1, err)
		}
	}
	if _, err := pr.ReadAt(buf, 4*4096); !errors.Is(err, ErrLimit) {
		t.Fatalf("5th virtual-zero read err = %v, want ErrLimit", err)
	}
}

func FuzzPayload(f *testing.F) {
	blk := bytes.Repeat([]byte{0x22}, 4096)
	small := payloadTestBuild(4096, []byte("sig"), []payloadTestPart{
		{
			name: "system",
			ops: []payloadTestOp{
				{opType: payloadOpReplace, hasType: true, data: blk, extents: []payloadTestExt{{startBlock: 0, numBlocks: 1}}},
				{opType: payloadOpReplaceXZ, hasType: true, data: payloadTestCompressXZ(f, blk), extents: []payloadTestExt{{startBlock: 1, numBlocks: 1}}},
				{opType: payloadOpZero, hasType: true, extents: []payloadTestExt{{startBlock: 2, numBlocks: 1}}},
			},
		},
	})
	f.Add(small)
	f.Add(payloadTestFromExt4(f, sparseTestLoadExt4(f)))

	f.Fuzz(func(t *testing.T, data []byte) {
		lim := DefaultLimits()
		lim.MaxMetadata = 1 << 20
		lim.MaxReadBytes = 2 << 20

		cr := &CountingReaderAt{R: bytes.NewReader(data), Max: lim.MaxReadBytes}
		_ = IsPayload(cr)

		cr2 := &CountingReaderAt{R: bytes.NewReader(data), Max: lim.MaxReadBytes}
		pr, sz, err := OpenPayload(cr2, int64(len(data)), lim, "system")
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
			_, _ = pr.ReadAt(buf[:], off)
		}
		if cr2.Read > lim.MaxReadBytes {
			t.Fatalf("read %d exceeds MaxReadBytes %d", cr2.Read, lim.MaxReadBytes)
		}
	})
}
