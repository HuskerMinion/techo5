package extract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
)

func blockOTATestFormatRangeSet(ranges []BlockRange) string {
	var sb strings.Builder
	sb.WriteString(strconv.Itoa(len(ranges) * 2))
	for _, rg := range ranges {
		sb.WriteByte(',')
		sb.WriteString(strconv.FormatInt(rg.Start, 10))
		sb.WriteByte(',')
		sb.WriteString(strconv.FormatInt(rg.End, 10))
	}
	return sb.String()
}

// blockOTATestBuild builds a transfer list (with shuffled "new" ranges and "zero"/"erase" for
// all-zero blocks) and the matching system.new.dat bytes from a raw block-aligned image.
func blockOTATestBuild(t testing.TB, raw []byte, version int) (transferList string, newDat []byte) {
	t.Helper()
	if len(raw)%int(BlockOTABlockSize) != 0 {
		t.Fatalf("raw size %d not block-aligned", len(raw))
	}
	totalBlocks := int64(len(raw)) / BlockOTABlockSize

	var nonZeroRanges []BlockRange
	var zeroRanges []BlockRange
	var eraseRanges []BlockRange
	zeroToggle := 0

	for b := int64(0); b < totalBlocks; {
		off := b * BlockOTABlockSize
		if sparseTestIsAllZero(raw[off : off+BlockOTABlockSize]) {
			start := b
			b++
			for b < totalBlocks && sparseTestIsAllZero(raw[b*BlockOTABlockSize:(b+1)*BlockOTABlockSize]) {
				b++
			}
			if zeroToggle%2 == 0 {
				zeroRanges = append(zeroRanges, BlockRange{Start: start, End: b})
			} else {
				eraseRanges = append(eraseRanges, BlockRange{Start: start, End: b})
			}
			zeroToggle++
			continue
		}
		start := b
		b++
		for b < totalBlocks && b-start < 4 && !sparseTestIsAllZero(raw[b*BlockOTABlockSize:(b+1)*BlockOTABlockSize]) {
			b++
		}
		nonZeroRanges = append(nonZeroRanges, BlockRange{Start: start, End: b})
	}

	// Deterministic shuffle: reverse order, then swap adjacent pairs.
	shuffled := make([]BlockRange, len(nonZeroRanges))
	for i := range nonZeroRanges {
		shuffled[i] = nonZeroRanges[len(nonZeroRanges)-1-i]
	}
	for i := 0; i+1 < len(shuffled); i += 2 {
		shuffled[i], shuffled[i+1] = shuffled[i+1], shuffled[i]
	}

	var newBlocks int64
	var dat bytes.Buffer
	for _, rg := range shuffled {
		newBlocks += rg.End - rg.Start
		dat.Write(raw[rg.Start*BlockOTABlockSize : rg.End*BlockOTABlockSize])
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%d\n%d\n", version, newBlocks)
	if version >= 2 {
		sb.WriteString("0\n0\n")
	}
	if len(eraseRanges) > 0 {
		fmt.Fprintf(&sb, "erase %s\n", blockOTATestFormatRangeSet(eraseRanges))
	}
	// Split shuffled "new" ranges across two "new" commands to exercise multiple commands.
	mid := len(shuffled) / 2
	if mid > 0 {
		fmt.Fprintf(&sb, "new %s\n", blockOTATestFormatRangeSet(shuffled[:mid]))
		fmt.Fprintf(&sb, "new %s\n", blockOTATestFormatRangeSet(shuffled[mid:]))
	} else if len(shuffled) > 0 {
		fmt.Fprintf(&sb, "new %s\n", blockOTATestFormatRangeSet(shuffled))
	}
	if len(zeroRanges) > 0 {
		fmt.Fprintf(&sb, "zero %s\n", blockOTATestFormatRangeSet(zeroRanges))
	}
	return sb.String(), dat.Bytes()
}

func blockOTATestCompressBrotli(t testing.TB, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	bw := brotli.NewWriterLevel(&buf, brotli.BestSpeed)
	if _, err := bw.Write(raw); err != nil {
		t.Fatalf("brotli write: %v", err)
	}
	if err := bw.Close(); err != nil {
		t.Fatalf("brotli close: %v", err)
	}
	return buf.Bytes()
}

func TestBlockOTARoundTripExt4(t *testing.T) {
	raw := sparseTestLoadExt4(t)
	tlText, newDat := blockOTATestBuild(t, raw, 4)
	newDatBr := blockOTATestCompressBrotli(t, newDat)

	tl, err := ParseTransferList(strings.NewReader(tlText), DefaultLimits())
	if err != nil {
		t.Fatalf("ParseTransferList: %v", err)
	}
	if tl.Version != 4 {
		t.Fatalf("version = %d, want 4", tl.Version)
	}
	wantBlocks := int64(len(raw)) / BlockOTABlockSize
	if tl.TotalBlocks != wantBlocks {
		t.Fatalf("TotalBlocks = %d, want %d", tl.TotalBlocks, wantBlocks)
	}

	cases := []struct {
		name string
		open func() (io.Reader, error)
	}{
		{
			name: "raw new.dat",
			open: func() (io.Reader, error) {
				return bytes.NewReader(newDat), nil
			},
		},
		{
			name: "brotli new.dat.br",
			open: WrapBrotliOpen(func() (io.Reader, error) {
				return io.NopCloser(bytes.NewReader(newDatBr)), nil
			}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mp := NewMultiPass(tc.open, tl.NewRanges, tl.TotalBlocks, 64<<20, 4)
			if mp.Size() != int64(len(raw)) {
				t.Fatalf("Size = %d, want %d", mp.Size(), len(raw))
			}

			// Simulate a two-phase reader: first read block 0 (superblock), then read the whole image.
			got := make([]byte, len(raw))
			var hdr [4096]byte
			err := mp.Run(func(ra io.ReaderAt) error {
				if _, err := ra.ReadAt(hdr[:], 0); err != nil {
					return err
				}
				n, err := ra.ReadAt(got, 0)
				if err != nil {
					return err
				}
				if n != len(got) {
					return fmt.Errorf("short read %d != %d", n, len(got))
				}
				return nil
			})
			if err != nil {
				t.Fatalf("MultiPass.Run: %v", err)
			}
			if mp.Passes() > 2 {
				t.Fatalf("Passes = %d, want <= 2", mp.Passes())
			}
			if !bytes.Equal(got, raw) {
				t.Fatal("reconstructed image differs from raw ext4 image")
			}

			// Verify unaligned reads and EOF behavior directly on cached image.
			var slice [5000]byte
			n, err := mp.ReadAt(slice[:], 1234)
			if err != nil || n != len(slice) {
				t.Fatalf("unaligned ReadAt: n=%d err=%v", n, err)
			}
			if !bytes.Equal(slice[:], raw[1234:1234+len(slice)]) {
				t.Fatal("unaligned read mismatch")
			}
			if n, err := mp.ReadAt(slice[:], mp.Size()-100); n != 100 || err != io.EOF {
				t.Fatalf("tail ReadAt: n=%d err=%v, want 100, io.EOF", n, err)
			}
			if _, err := mp.ReadAt(slice[:4], -1); !errors.Is(err, ErrFormat) {
				t.Fatalf("negative offset err = %v, want ErrFormat", err)
			}
		})
	}
}

func TestBlockOTAVersionsAndIncrementalRefused(t *testing.T) {
	// Valid versions 1-4.
	for _, ver := range []int{1, 2, 3, 4} {
		var sb strings.Builder
		fmt.Fprintf(&sb, "%d\n4\n", ver)
		if ver >= 2 {
			sb.WriteString("0\n0\n")
		}
		sb.WriteString("erase 2,0,4\nnew 2,1,3\nzero 2,3,4\n")
		tl, err := ParseTransferList(strings.NewReader(sb.String()), DefaultLimits())
		if err != nil {
			t.Fatalf("version %d failed: %v", ver, err)
		}
		if tl.Version != ver || tl.TotalBlocks != 4 || len(tl.NewRanges) != 1 {
			t.Fatalf("version %d unexpected result: %+v", ver, tl)
		}
	}

	// Unsupported versions.
	for _, ver := range []int{0, 5, 99} {
		txt := fmt.Sprintf("%d\n4\n0\n0\nnew 2,0,1\n", ver)
		if _, err := ParseTransferList(strings.NewReader(txt), DefaultLimits()); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("version %d err = %v, want ErrUnsupported", ver, err)
		}
	}

	// Incremental commands must be refused with ErrUnsupported.
	incCmds := []string{
		"bsdiff 0 123 sha1a sha1b 2,0,1 1 2,0,1",
		"imgdiff 0 123 sha1a sha1b 2,0,1 1 2,0,1",
		"move sha1a 2,0,1 1 2,1,2",
		"stash sha1a 2,0,1",
		"free sha1a",
	}
	for _, cmd := range incCmds {
		txt := "4\n10\n0\n0\nnew 2,0,2\n" + cmd + "\n"
		if _, err := ParseTransferList(strings.NewReader(txt), DefaultLimits()); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("command %q err = %v, want ErrUnsupported", cmd, err)
		}
	}
}

func TestBlockOTALimitsAndDamaged(t *testing.T) {
	// Transfer list metadata limit.
	lim := DefaultLimits()
	lim.MaxMetadata = 20
	if _, err := ParseTransferList(strings.NewReader("4\n10\n0\n0\nnew 2,0,5\nzero 2,5,10\n"), lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("MaxMetadata err = %v, want ErrLimit", err)
	}

	// Malformed transfer lists.
	badLists := []string{
		"",
		"notanumber\n",
		"4\n",
		"4\n-1\n0\n0\n",
		"4\n4\n0\n", // missing second stash line
		"4\n4\n0\n0\nnew\n",
		"4\n4\n0\n0\nnew 3,0,1,2\n",
		"4\n4\n0\n0\nnew 2,2,2\n",
		"4\n4\n0\n0\nnew 2,3,1\n",
		"4\n4\n0\n0\nnew 2,-1,1\n",
		"4\n4\n0\n0\nnew 4,0,1\n",
		"4\n4\n0\n0\nnew 2,0,1,2\n",
		"4\n4\n0\n0\nnew 0\n",
		"4\n4\n0\n0\nunknowncmd 2,0,1\n",
	}
	for i, bad := range badLists {
		if _, err := ParseTransferList(strings.NewReader(bad), DefaultLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("bad list #%d (%q) err = %v, want ErrFormat", i, bad, err)
		}
	}

	// MultiPass cache limit.
	ranges := []BlockRange{{Start: 0, End: 4}}
	dat := bytes.Repeat([]byte{0x42}, int(4*BlockOTABlockSize))
	mpCache := NewMultiPass(func() (io.Reader, error) { return bytes.NewReader(dat), nil }, ranges, 4, 2*BlockOTABlockSize, 4)
	err := mpCache.Run(func(ra io.ReaderAt) error {
		buf := make([]byte, 3*BlockOTABlockSize)
		_, err := ra.ReadAt(buf, 0)
		return err
	})
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("cache limit err = %v, want ErrLimit", err)
	}

	// MultiPass maxPasses limit.
	mpPasses := NewMultiPass(func() (io.Reader, error) { return bytes.NewReader(dat), nil }, ranges, 4, 16*BlockOTABlockSize, 2)
	err = mpPasses.Run(func(ra io.ReaderAt) error {
		var blk [BlockOTABlockSize]byte
		for b := int64(0); b < 3; b++ {
			if _, err := ra.ReadAt(blk[:], b*BlockOTABlockSize); err != nil {
				return err
			}
		}
		return nil
	})
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("maxPasses limit err = %v, want ErrLimit", err)
	}

	// Truncated stream returns ErrFormat.
	mpShort := NewMultiPass(func() (io.Reader, error) { return bytes.NewReader(dat[:100]), nil }, ranges, 4, 16*BlockOTABlockSize, 2)
	err = mpShort.Run(func(ra io.ReaderAt) error {
		var blk [BlockOTABlockSize]byte
		_, err := ra.ReadAt(blk[:], 0)
		return err
	})
	if !errors.Is(err, ErrFormat) {
		t.Fatalf("short stream err = %v, want ErrFormat", err)
	}

	// Corrupt brotli stream returns ErrFormat.
	mpBadBr := NewMultiPass(WrapBrotliOpen(func() (io.Reader, error) {
		return bytes.NewReader([]byte{0xff, 0xfe, 0xfd, 0xfc}), nil
	}), ranges, 4, 16*BlockOTABlockSize, 2)
	err = mpBadBr.Run(func(ra io.ReaderAt) error {
		var blk [BlockOTABlockSize]byte
		_, err := ra.ReadAt(blk[:], 0)
		return err
	})
	if !errors.Is(err, ErrFormat) {
		t.Fatalf("corrupt brotli err = %v, want ErrFormat", err)
	}
}

func TestBlockOTAStreamReadBytesLimit(t *testing.T) {
	// Huge new range (~4 TB) exceeds DefaultLimits().MaxReadBytes in both ParseTransferList and NewMultiPass.
	hugeTL := "4\n1000000001\n0\n0\nnew 2,0,1000000001\n"
	if _, err := ParseTransferList(strings.NewReader(hugeTL), DefaultLimits()); !errors.Is(err, ErrLimit) {
		t.Fatalf("ParseTransferList huge new range err = %v, want ErrLimit", err)
	}
	mpHuge := NewMultiPass(
		func() (io.Reader, error) { return bytes.NewReader(nil), nil },
		[]BlockRange{{Start: 0, End: 1000000001}},
		1000000001,
		64<<20,
		4,
	)
	if err := mpHuge.Run(func(io.ReaderAt) error { return nil }); !errors.Is(err, ErrLimit) {
		t.Fatalf("NewMultiPass huge new range err = %v, want ErrLimit", err)
	}

	// Small brotli bomb: 16 blocks of zeros (64 KiB decompressed) capped by lim.MaxReadBytes = 32 KiB.
	br16 := blockOTATestCompressBrotli(t, make([]byte, 16*BlockOTABlockSize))
	lim := DefaultLimits()
	lim.MaxReadBytes = 8 * BlockOTABlockSize
	mpBomb := NewMultiPassWithLimits(
		WrapBrotliOpen(func() (io.Reader, error) { return bytes.NewReader(br16), nil }),
		[]BlockRange{{Start: 0, End: 16}},
		16,
		16*BlockOTABlockSize,
		4,
		lim,
	)
	if err := mpBomb.Run(func(ra io.ReaderAt) error {
		var blk [BlockOTABlockSize]byte
		_, err := ra.ReadAt(blk[:], 0)
		return err
	}); !errors.Is(err, ErrLimit) {
		t.Fatalf("brotli stream over MaxReadBytes err = %v, want ErrLimit", err)
	}

	// Cumulative decompressed bytes across passes must enforce MaxReadBytes.
	br8 := blockOTATestCompressBrotli(t, make([]byte, 8*BlockOTABlockSize))
	lim2 := DefaultLimits()
	lim2.MaxReadBytes = 10 * BlockOTABlockSize // fits pass 1 (8 blocks) but not pass 2 (another 7 blocks)
	mpCum := NewMultiPassWithLimits(
		WrapBrotliOpen(func() (io.Reader, error) { return bytes.NewReader(br8), nil }),
		[]BlockRange{{Start: 0, End: 8}},
		8,
		16*BlockOTABlockSize,
		4,
		lim2,
	)
	err := mpCum.Run(func(ra io.ReaderAt) error {
		var blk [BlockOTABlockSize]byte
		if _, err := ra.ReadAt(blk[:], 7*BlockOTABlockSize); err != nil {
			return err
		}
		_, err := ra.ReadAt(blk[:], 6*BlockOTABlockSize)
		return err
	})
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("cumulative brotli passes err = %v, want ErrLimit", err)
	}

	// WrapBrotliOpenWithLimit caps compressed input bytes across passes.
	rawData := make([]byte, 4*BlockOTABlockSize)
	for i := range rawData {
		rawData[i] = byte((i*31 + 17) & 0xff)
	}
	brData := blockOTATestCompressBrotli(t, rawData)
	mpComp := NewMultiPass(
		WrapBrotliOpenWithLimit(func() (io.Reader, error) { return bytes.NewReader(brData), nil }, 8),
		[]BlockRange{{Start: 0, End: 4}},
		4,
		8*BlockOTABlockSize,
		2,
	)
	err = mpComp.Run(func(ra io.ReaderAt) error {
		var blk [BlockOTABlockSize]byte
		_, err := ra.ReadAt(blk[:], 0)
		return err
	})
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("WrapBrotliOpenWithLimit err = %v, want ErrLimit", err)
	}
}

func TestBlockOTAParseLinearTimeManyNewLines(t *testing.T) {
	const count = 50000
	var sb strings.Builder
	sb.Grow(count * 16)
	fmt.Fprintf(&sb, "4\n%d\n0\n0\n", count)
	for i := 0; i < count; i++ {
		fmt.Fprintf(&sb, "new 2,%d,%d\n", i, i+1)
	}
	tl, err := ParseTransferList(strings.NewReader(sb.String()), DefaultLimits())
	if err != nil {
		t.Fatalf("ParseTransferList %d lines: %v", count, err)
	}
	if len(tl.NewRanges) != count {
		t.Fatalf("len(NewRanges) = %d, want %d", len(tl.NewRanges), count)
	}
	if tl.TotalBlocks != count {
		t.Fatalf("TotalBlocks = %d, want %d", tl.TotalBlocks, count)
	}
}

func TestBlockOTAMultiPassMetadataLimit(t *testing.T) {
	// 500 non-adjacent ranges = 8000 B (peak 2x = 16000 B); MaxMetadata = 12 KiB must fail.
	ranges := make([]BlockRange, 500)
	for i := range ranges {
		ranges[i] = BlockRange{Start: int64(i * 2), End: int64(i*2 + 1)}
	}
	lim := DefaultLimits()
	lim.MaxMetadata = 12 << 10
	mp := NewMultiPassWithLimits(
		func() (io.Reader, error) { return bytes.NewReader(nil), nil },
		ranges,
		1000,
		4096,
		2,
		lim,
	)
	if err := mp.Run(func(io.ReaderAt) error { return nil }); !errors.Is(err, ErrLimit) {
		t.Fatalf("ranges over MaxMetadata err = %v, want ErrLimit", err)
	}

	// cacheBytes exceeding lim.MaxMetadata must fail with ErrLimit.
	lim2 := DefaultLimits()
	lim2.MaxMetadata = 8 << 10
	mpCacheOver := NewMultiPassWithLimits(
		func() (io.Reader, error) { return bytes.NewReader(nil), nil },
		[]BlockRange{{Start: 0, End: 1}},
		1,
		16<<10,
		2,
		lim2,
	)
	if err := mpCacheOver.Run(func(io.ReaderAt) error { return nil }); !errors.Is(err, ErrLimit) {
		t.Fatalf("cacheBytes > MaxMetadata err = %v, want ErrLimit", err)
	}

	// Streaming single long "new" line within tight MaxMetadata must succeed without 2x line buffering.
	const nRanges = 2000
	var sb strings.Builder
	fmt.Fprintf(&sb, "4\n%d\n0\n0\nnew %d", nRanges*2, nRanges*2)
	for i := 0; i < nRanges; i++ {
		fmt.Fprintf(&sb, ",%d,%d", i*2, i*2+1)
	}
	sb.WriteByte('\n')
	lim3 := DefaultLimits()
	lim3.MaxMetadata = int64(nRanges)*blockOTARangeEntryBytes + 1024
	tl, err := ParseTransferList(strings.NewReader(sb.String()), lim3)
	if err != nil {
		t.Fatalf("streaming long new line: %v", err)
	}
	if len(tl.NewRanges) != nRanges {
		t.Fatalf("len(NewRanges) = %d, want %d", len(tl.NewRanges), nRanges)
	}
}

type blockOTACountReader struct {
	r    io.Reader
	read int64
}

func (c *blockOTACountReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += int64(n)
	return n, err
}

func TestBlockOTAOverlappingRangesEarlyExit(t *testing.T) {
	// Range 0 and range 1 overlap on block 0; range 2 is a 1000-block trailing tail that is never
	// provided in the stream. Reading block 0 must stop right after range 1 with last-write-wins data.
	ranges := []BlockRange{
		{Start: 0, End: 1},
		{Start: 0, End: 1},
		{Start: 10, End: 1010},
	}
	var stream bytes.Buffer
	stream.Write(bytes.Repeat([]byte{0x11}, int(BlockOTABlockSize)))
	stream.Write(bytes.Repeat([]byte{0x22}, int(BlockOTABlockSize)))

	var cr *blockOTACountReader
	mp := NewMultiPass(
		func() (io.Reader, error) {
			cr = &blockOTACountReader{r: bytes.NewReader(stream.Bytes())}
			return cr, nil
		},
		ranges,
		1010,
		16*BlockOTABlockSize,
		2,
	)

	var got [BlockOTABlockSize]byte
	if err := mp.Run(func(ra io.ReaderAt) error {
		_, err := ra.ReadAt(got[:], 0)
		return err
	}); err != nil {
		t.Fatalf("MultiPass.Run overlapping early exit: %v", err)
	}
	if !bytes.Equal(got[:], bytes.Repeat([]byte{0x22}, int(BlockOTABlockSize))) {
		t.Fatal("block 0 did not receive overwriting second write")
	}
	if cr.read != 2*BlockOTABlockSize {
		t.Fatalf("stream read %d bytes, want %d (early exit after last relevant range)", cr.read, 2*BlockOTABlockSize)
	}
}

func TestBlockOTANegativeAndZeroLimits(t *testing.T) {
	validTL := "4\n2\n0\n0\nnew 2,0,2\n"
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
			if _, err := ParseTransferList(strings.NewReader(validTL), lim); !errors.Is(err, ErrLimit) {
				t.Fatalf("ParseTransferList err = %v, want ErrLimit", err)
			}
			mp := NewMultiPassWithLimits(
				func() (io.Reader, error) { return bytes.NewReader(nil), nil },
				[]BlockRange{{Start: 0, End: 1}},
				1,
				4096,
				1,
				lim,
			)
			if err := mp.Run(func(io.ReaderAt) error { return nil }); !errors.Is(err, ErrLimit) {
				t.Fatalf("NewMultiPassWithLimits err = %v, want ErrLimit", err)
			}
		})
	}

	// Explicit zero fields on a non-zero Limits struct must fail closed.
	if _, err := ParseTransferList(strings.NewReader(validTL), Limits{MaxReadBytes: 1 << 20}); !errors.Is(err, ErrLimit) {
		t.Fatalf("explicit zero MaxMetadata err = %v, want ErrLimit", err)
	}
	if _, err := ParseTransferList(strings.NewReader(validTL), Limits{MaxMetadata: 1 << 20}); !errors.Is(err, ErrLimit) {
		t.Fatalf("explicit zero MaxReadBytes err = %v, want ErrLimit", err)
	}

	// Zero-value Limits{} still defaults to DefaultLimits.
	if _, err := ParseTransferList(strings.NewReader(validTL), Limits{}); err != nil {
		t.Fatalf("zero-value Limits{} err = %v, want nil", err)
	}
}

func TestBlockOTAVirtualSizeReadAtBound(t *testing.T) {
	lim := DefaultLimits()
	lim.MaxReadBytes = 16 << 10
	mp := NewMultiPassWithLimits(
		func() (io.Reader, error) { return bytes.NewReader(nil), nil },
		nil,
		1<<20, // 4 GiB virtual image with 0 new ranges
		16<<10,
		2,
		lim,
	)
	buf := make([]byte, BlockOTABlockSize)
	for i := int64(0); i < 4; i++ {
		if _, err := mp.ReadAt(buf, i*BlockOTABlockSize); err != nil {
			t.Fatalf("read #%d unexpected err: %v", i+1, err)
		}
	}
	if _, err := mp.ReadAt(buf, 4*BlockOTABlockSize); !errors.Is(err, ErrLimit) {
		t.Fatalf("5th synthetic-zero read err = %v, want ErrLimit", err)
	}
}

func TestBlockOTAMaxInt64LimitNoOverflow(t *testing.T) {
	lim := DefaultLimits()
	lim.MaxMetadata = math.MaxInt64
	tl, err := ParseTransferList(strings.NewReader("4\n2\n0\n0\nnew 2,0,2\n"), lim)
	if err != nil {
		t.Fatalf("ParseTransferList with MaxInt64 MaxMetadata: %v", err)
	}
	if tl.TotalBlocks != 2 || len(tl.NewRanges) != 1 {
		t.Fatalf("unexpected TransferList: %+v", tl)
	}
}

func TestBlockOTAReadAtNoWantedLeakAndZeroOverwrite(t *testing.T) {
	// A failing ReadAt (ErrLimit) must not leave partial blocks stranded in m.wanted.
	ranges := []BlockRange{{Start: 0, End: 4}}
	var dat bytes.Buffer
	for b := byte(0); b < 4; b++ {
		dat.Write(bytes.Repeat([]byte{0x10 + b}, int(BlockOTABlockSize)))
	}
	mp := NewMultiPass(
		func() (io.Reader, error) { return bytes.NewReader(dat.Bytes()), nil },
		ranges,
		4,
		2*BlockOTABlockSize,
		2,
	)
	if _, err := mp.ReadAt(make([]byte, 3*BlockOTABlockSize), 0); !errors.Is(err, ErrLimit) {
		t.Fatalf("oversized ReadAt err = %v, want ErrLimit", err)
	}
	var blk3 [BlockOTABlockSize]byte
	if err := mp.Run(func(ra io.ReaderAt) error {
		_, err := ra.ReadAt(blk3[:], 3*BlockOTABlockSize)
		return err
	}); err != nil {
		t.Fatalf("subsequent 1-block Run after ErrLimit failed: %v", err)
	}
	if !bytes.Equal(blk3[:], bytes.Repeat([]byte{0x13}, int(BlockOTABlockSize))) {
		t.Fatal("block 3 data mismatch")
	}

	// zero/erase overwriting an earlier new range must be rejected (both small and sweep-line paths).
	badOverwrites := []string{
		"4\n4\n0\n0\nnew 2,0,2\nzero 2,1,2\n",
		"4\n4\n0\n0\nnew 2,0,2\nerase 2,0,1\n",
		"4\n6\n0\n0\nnew 2,0,2\nzero 2,2,3\nnew 2,3,5\nzero 2,1,2\n",
	}
	for i, txt := range badOverwrites {
		if _, err := ParseTransferList(strings.NewReader(txt), DefaultLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("overwrite case #%d err = %v, want ErrFormat", i, err)
		}
	}

	// Exercise the >16 post-new zero sweep-line path: disjoint succeeds, overlapping fails.
	var sbDisjoint, sbOverlap strings.Builder
	sbDisjoint.WriteString("4\n100\n0\n0\nnew 2,0,10\n")
	sbOverlap.WriteString("4\n100\n0\n0\nnew 2,0,10\n")
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&sbDisjoint, "zero 2,%d,%d\n", 20+i*2, 21+i*2)
		fmt.Fprintf(&sbOverlap, "zero 2,%d,%d\n", 20+i*2, 21+i*2)
	}
	sbOverlap.WriteString("zero 2,5,6\n")
	if _, err := ParseTransferList(strings.NewReader(sbDisjoint.String()), DefaultLimits()); err != nil {
		t.Fatalf("disjoint >16 post-new zeros failed: %v", err)
	}
	if _, err := ParseTransferList(strings.NewReader(sbOverlap.String()), DefaultLimits()); !errors.Is(err, ErrFormat) {
		t.Fatalf("overlapping >16 post-new zeros err = %v, want ErrFormat", err)
	}

	// Valid sequence: erase and zero before new, plus disjoint zero after new.
	validSeq := "4\n4\n0\n0\nerase 2,0,4\nzero 2,0,2\nnew 2,0,2\nzero 2,2,4\n"
	if _, err := ParseTransferList(strings.NewReader(validSeq), DefaultLimits()); err != nil {
		t.Fatalf("valid erase/zero/new sequence failed: %v", err)
	}
}

func TestBlockOTAOpenErrorWrapped(t *testing.T) {
	ranges := []BlockRange{{Start: 0, End: 1}}

	mpIO := NewMultiPass(
		func() (io.Reader, error) { return nil, errors.New("underlying io failure") },
		ranges, 1, 4*BlockOTABlockSize, 2,
	)
	if err := mpIO.Run(func(ra io.ReaderAt) error {
		var blk [BlockOTABlockSize]byte
		_, err := ra.ReadAt(blk[:], 0)
		return err
	}); !errors.Is(err, ErrFormat) {
		t.Fatalf("raw open error = %v, want ErrFormat", err)
	}

	mpLim := NewMultiPass(
		func() (io.Reader, error) { return nil, ErrLimit },
		ranges, 1, 4*BlockOTABlockSize, 2,
	)
	if err := mpLim.Run(func(ra io.ReaderAt) error {
		var blk [BlockOTABlockSize]byte
		_, err := ra.ReadAt(blk[:], 0)
		return err
	}); !errors.Is(err, ErrLimit) {
		t.Fatalf("ErrLimit open error = %v, want ErrLimit", err)
	}

	mpNil := NewMultiPass(
		func() (io.Reader, error) { return nil, nil },
		ranges, 1, 4*BlockOTABlockSize, 2,
	)
	if err := mpNil.Run(func(ra io.ReaderAt) error {
		var blk [BlockOTABlockSize]byte
		_, err := ra.ReadAt(blk[:], 0)
		return err
	}); !errors.Is(err, ErrFormat) {
		t.Fatalf("nil reader from open err = %v, want ErrFormat", err)
	}
}

func FuzzBlockOTA(f *testing.F) {
	f.Add([]byte("4\n4\n0\n0\nerase 2,0,4\nnew 4,2,4,0,1\nzero 2,1,2\n"), bytes.Repeat([]byte{0xab}, int(3*BlockOTABlockSize)))
	f.Add([]byte("1\n2\nnew 2,0,2\n"), bytes.Repeat([]byte{0xcd}, int(2*BlockOTABlockSize)))

	f.Fuzz(func(t *testing.T, listData []byte, streamData []byte) {
		lim := DefaultLimits()
		lim.MaxMetadata = 256 << 10

		tl, err := ParseTransferList(bytes.NewReader(listData), lim)
		if err != nil {
			return
		}
		const cacheLim = 64 * BlockOTABlockSize
		mp := NewMultiPass(func() (io.Reader, error) {
			return bytes.NewReader(streamData), nil
		}, tl.NewRanges, tl.TotalBlocks, cacheLim, 2)

		_ = mp.Run(func(ra io.ReaderAt) error {
			var buf [BlockOTABlockSize]byte
			if mp.Size() == 0 {
				return nil
			}
			_, err := ra.ReadAt(buf[:], 0)
			if err != nil {
				return err
			}
			if mp.Size() > BlockOTABlockSize {
				_, err = ra.ReadAt(buf[:], mp.Size()-BlockOTABlockSize)
			}
			return err
		})
		if mp.Passes() > 2 {
			t.Fatalf("passes %d exceeded maxPasses 2", mp.Passes())
		}
	})
}
