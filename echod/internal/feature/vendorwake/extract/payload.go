package extract

import (
	"bufio"
	"cmp"
	"compress/bzip2"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/ulikunitz/xz"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	payloadMagic        = "CrAU"
	payloadMajorVersion = 2
	payloadHeaderSize   = 24
	payloadDefaultBlock = 4096
	payloadMaxBlockSize = 64 << 20
	payloadMaxXZDict    = 16 << 20
	// payloadMaxDecomp caps everything decompressed out of one payload, a cached op read again
	// included: reads that alternate between two ops decompress each again every time, and
	// MaxReadBytes alone (counted in source bytes elsewhere) would let that run for hours on a device.
	// Reading the engine's few files needs far less.
	payloadMaxDecomp = 1 << 30

	// InstallOperation.Type values from Android update_metadata.proto.
	payloadOpReplace   uint64 = 0
	payloadOpReplaceBZ uint64 = 1
	payloadOpZero      uint64 = 6
	payloadOpReplaceXZ uint64 = 8

	// Conservative memory accounting per parsed op and extent entry, including slice growth overhead.
	payloadOpMetaBytes     int64 = 64
	payloadExtentMetaBytes int64 = 64
)

// IsPayload reports whether r begins with the Android A/B payload magic ("CrAU").
func IsPayload(r io.ReaderAt) bool {
	if r == nil {
		return false
	}
	var buf [4]byte
	n, err := r.ReadAt(buf[:], 0)
	if n != len(buf) || (err != nil && err != io.EOF) {
		return false
	}
	return string(buf[:]) == payloadMagic
}

type payloadOp struct {
	kind     uint64
	srcOff   int64
	srcLen   int64
	dstBytes int64
}

type payloadExtent struct {
	outStart int64
	outEnd   int64
	opIdx    int
	opOff    int64
}

type payloadReader struct {
	r          io.ReaderAt
	size       int64
	lim        Limits
	maxOpBytes int64
	ops        []payloadOp
	extents    []payloadExtent
	outBytes   atomic.Int64

	mu          sync.Mutex
	decompBytes int64
	lastOpIdx   int
	lastOpData  []byte
}

// OpenPayload parses an Android A/B payload.bin header and DeltaArchiveManifest, validates the
// requested partition (full payload ops REPLACE, REPLACE_BZ, REPLACE_XZ, ZERO only), and returns
// a random-access view that decompresses one op at a time on demand.
func OpenPayload(r io.ReaderAt, size int64, lim Limits, partition string) (io.ReaderAt, int64, error) {
	if r == nil || size < payloadHeaderSize {
		return nil, 0, fmt.Errorf("%w: payload too small", ErrFormat)
	}
	if partition == "" {
		return nil, 0, fmt.Errorf("%w: empty partition name", ErrNotFound)
	}
	lim, err := otaNormalizeLimits(lim)
	if err != nil {
		return nil, 0, err
	}
	br := containerWrapReaderAt(r, lim.MaxReadBytes)

	var hdr [payloadHeaderSize]byte
	if err := containerReadFullAt(br, hdr[:], 0); err != nil {
		return nil, 0, err
	}
	if string(hdr[0:4]) != payloadMagic {
		return nil, 0, fmt.Errorf("%w: bad payload magic", ErrFormat)
	}
	major := binary.BigEndian.Uint64(hdr[4:12])
	if major != payloadMajorVersion {
		return nil, 0, fmt.Errorf("%w: payload major version %d", ErrUnsupported, major)
	}
	manifestSizeU64 := binary.BigEndian.Uint64(hdr[12:20])
	metaSigSizeU32 := binary.BigEndian.Uint32(hdr[20:24])

	if manifestSizeU64 == 0 {
		return nil, 0, fmt.Errorf("%w: empty payload manifest", ErrFormat)
	}
	if manifestSizeU64 > uint64(lim.MaxMetadata) || manifestSizeU64 > uint64(math.MaxInt) {
		return nil, 0, fmt.Errorf("%w: payload manifest %d bytes exceeds metadata limit", ErrLimit, manifestSizeU64)
	}
	manifestSize := int64(manifestSizeU64)

	metaEnd, ok := containerAddInt64(payloadHeaderSize, manifestSize)
	if !ok {
		return nil, 0, fmt.Errorf("%w: payload manifest offset overflow", ErrFormat)
	}
	dataBase, ok := containerAddInt64(metaEnd, int64(metaSigSizeU32))
	if !ok || dataBase > size {
		return nil, 0, fmt.Errorf("%w: payload manifest and signature exceed file size", ErrFormat)
	}

	manifestBuf := make([]byte, int(manifestSize))
	if err := containerReadFullAt(br, manifestBuf, payloadHeaderSize); err != nil {
		return nil, 0, err
	}

	blockSize, partBytes, err := payloadFindPartition(manifestBuf, partition)
	if err != nil {
		return nil, 0, err
	}

	ops, extents, tableMeta, partSize, err := payloadParsePartition(partBytes, blockSize, dataBase, size, manifestSize, lim)
	if err != nil {
		return nil, 0, err
	}

	maxOpBytes := lim.MaxMetadata - tableMeta
	if maxOpBytes < 0 {
		maxOpBytes = 0
	}

	return &payloadReader{
		r:          br,
		size:       partSize,
		lim:        lim,
		maxOpBytes: maxOpBytes,
		ops:        ops,
		extents:    extents,
		lastOpIdx:  -1,
	}, partSize, nil
}

func payloadSkipField(num protowire.Number, typ protowire.Type, b []byte) (int, error) {
	if typ == protowire.StartGroupType || typ == protowire.EndGroupType {
		return 0, fmt.Errorf("%w: unsupported protobuf group wire type", ErrFormat)
	}
	n := protowire.ConsumeFieldValue(num, typ, b)
	if n < 0 {
		return 0, fmt.Errorf("%w: malformed protobuf field %d", ErrFormat, num)
	}
	return n, nil
}

// payloadFindPartition scans DeltaArchiveManifest for block_size (field 3) and the PartitionUpdate
// (field 13) matching partition.
func payloadFindPartition(manifest []byte, partition string) (int64, []byte, error) {
	blockSize := int64(payloadDefaultBlock)
	var matched []byte
	found := false

	b := manifest
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return 0, nil, fmt.Errorf("%w: malformed manifest tag", ErrFormat)
		}
		b = b[n:]

		switch num {
		case 3: // optional uint32 block_size = 3 [default = 4096]
			if typ != protowire.VarintType {
				return 0, nil, fmt.Errorf("%w: manifest block_size bad wire type", ErrFormat)
			}
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return 0, nil, fmt.Errorf("%w: manifest block_size bad varint", ErrFormat)
			}
			b = b[m:]
			if v == 0 {
				return 0, nil, fmt.Errorf("%w: manifest block_size is zero", ErrFormat)
			}
			if v > payloadMaxBlockSize {
				return 0, nil, fmt.Errorf("%w: manifest block_size %d too large", ErrLimit, v)
			}
			blockSize = int64(v)

		case 13: // repeated PartitionUpdate partitions = 13
			if typ != protowire.BytesType {
				return 0, nil, fmt.Errorf("%w: manifest partitions bad wire type", ErrFormat)
			}
			rawPart, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return 0, nil, fmt.Errorf("%w: manifest partitions truncated", ErrFormat)
			}
			b = b[m:]

			name, err := payloadPartitionName(rawPart)
			if err != nil {
				return 0, nil, err
			}
			if name == partition {
				if found {
					return 0, nil, fmt.Errorf("%w: duplicate payload partition %q", ErrFormat, partition)
				}
				matched = rawPart
				found = true
			}

		default:
			m, err := payloadSkipField(num, typ, b)
			if err != nil {
				return 0, nil, err
			}
			b = b[m:]
		}
	}

	if !found {
		return 0, nil, fmt.Errorf("%w: payload partition %q", ErrNotFound, partition)
	}
	return blockSize, matched, nil
}

// payloadPartitionName extracts partition_name (field 1) from a PartitionUpdate message.
func payloadPartitionName(rawPart []byte) (string, error) {
	var name string
	b := rawPart
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", fmt.Errorf("%w: malformed PartitionUpdate tag", ErrFormat)
		}
		b = b[n:]
		if num == 1 {
			if typ != protowire.BytesType {
				return "", fmt.Errorf("%w: partition_name bad wire type", ErrFormat)
			}
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return "", fmt.Errorf("%w: partition_name truncated", ErrFormat)
			}
			b = b[m:]
			name = s
			continue
		}
		m, err := payloadSkipField(num, typ, b)
		if err != nil {
			return "", err
		}
		b = b[m:]
	}
	return name, nil
}

// payloadParsePartitionInfo extracts size (field 1) from PartitionInfo.
func payloadParsePartitionInfo(raw []byte) (uint64, bool, error) {
	var sz uint64
	hasSz := false
	b := raw
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return 0, false, fmt.Errorf("%w: malformed PartitionInfo tag", ErrFormat)
		}
		b = b[n:]
		if num == 1 {
			if typ != protowire.VarintType {
				return 0, false, fmt.Errorf("%w: PartitionInfo.size bad wire type", ErrFormat)
			}
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return 0, false, fmt.Errorf("%w: PartitionInfo.size bad varint", ErrFormat)
			}
			b = b[m:]
			sz = v
			hasSz = true
			continue
		}
		m, err := payloadSkipField(num, typ, b)
		if err != nil {
			return 0, false, err
		}
		b = b[m:]
	}
	return sz, hasSz, nil
}

type payloadRawExtent struct {
	startBlock int64
	numBlocks  int64
}

func payloadParseExtent(raw []byte) (payloadRawExtent, error) {
	var startU64, numU64 uint64
	b := raw
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return payloadRawExtent{}, fmt.Errorf("%w: malformed Extent tag", ErrFormat)
		}
		b = b[n:]
		switch num {
		case 1: // start_block
			if typ != protowire.VarintType {
				return payloadRawExtent{}, fmt.Errorf("%w: Extent.start_block bad wire type", ErrFormat)
			}
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return payloadRawExtent{}, fmt.Errorf("%w: Extent.start_block bad varint", ErrFormat)
			}
			b = b[m:]
			startU64 = v
		case 2: // num_blocks
			if typ != protowire.VarintType {
				return payloadRawExtent{}, fmt.Errorf("%w: Extent.num_blocks bad wire type", ErrFormat)
			}
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return payloadRawExtent{}, fmt.Errorf("%w: Extent.num_blocks bad varint", ErrFormat)
			}
			b = b[m:]
			numU64 = v
		default:
			m, err := payloadSkipField(num, typ, b)
			if err != nil {
				return payloadRawExtent{}, err
			}
			b = b[m:]
		}
	}
	if numU64 == 0 || startU64 > math.MaxInt64 || numU64 > math.MaxInt64 {
		return payloadRawExtent{}, fmt.Errorf("%w: invalid Extent [%d, +%d)", ErrFormat, startU64, numU64)
	}
	return payloadRawExtent{
		startBlock: int64(startU64),
		numBlocks:  int64(numU64),
	}, nil
}

func payloadParsePartition(rawPart []byte, blockSize, dataBase, fileSize, initialMeta int64, lim Limits) ([]payloadOp, []payloadExtent, int64, int64, error) {
	var ops []payloadOp
	var extents []payloadExtent
	metaUsed := initialMeta
	var newPartSizeU64 uint64
	hasNewPartSize := false

	b := rawPart
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, nil, 0, 0, fmt.Errorf("%w: malformed PartitionUpdate tag", ErrFormat)
		}
		b = b[n:]

		switch num {
		case 1: // partition_name (already validated)
			m, err := payloadSkipField(num, typ, b)
			if err != nil {
				return nil, nil, 0, 0, err
			}
			b = b[m:]

		case 7: // optional PartitionInfo new_partition_info = 7
			if typ != protowire.BytesType {
				return nil, nil, 0, 0, fmt.Errorf("%w: new_partition_info bad wire type", ErrFormat)
			}
			infoBytes, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, nil, 0, 0, fmt.Errorf("%w: new_partition_info truncated", ErrFormat)
			}
			b = b[m:]
			sz, hasSz, err := payloadParsePartitionInfo(infoBytes)
			if err != nil {
				return nil, nil, 0, 0, err
			}
			if hasSz {
				newPartSizeU64 = sz
				hasNewPartSize = true
			}

		case 8: // repeated InstallOperation operations = 8
			if typ != protowire.BytesType {
				return nil, nil, 0, 0, fmt.Errorf("%w: operations bad wire type", ErrFormat)
			}
			opBytes, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, nil, 0, 0, fmt.Errorf("%w: operations truncated", ErrFormat)
			}
			b = b[m:]

			nextMeta, ok := otaAddInt64(metaUsed, payloadOpMetaBytes)
			if !ok || nextMeta > lim.MaxMetadata || nextMeta-initialMeta > math.MaxInt {
				return nil, nil, 0, 0, fmt.Errorf("%w: payload op table exceeds metadata limit", ErrLimit)
			}
			metaUsed = nextMeta

			op, nextMeta2, err := payloadParseOp(opBytes, len(ops), blockSize, dataBase, fileSize, initialMeta, metaUsed, lim.MaxMetadata, &extents)
			if err != nil {
				return nil, nil, 0, 0, err
			}
			metaUsed = nextMeta2
			ops = append(ops, op)

		default:
			m, err := payloadSkipField(num, typ, b)
			if err != nil {
				return nil, nil, 0, 0, err
			}
			b = b[m:]
		}
	}

	slices.SortFunc(extents, func(a, b payloadExtent) int {
		if a.outStart != b.outStart {
			return cmp.Compare(a.outStart, b.outStart)
		}
		return cmp.Compare(a.outEnd, b.outEnd)
	})
	for i := 1; i < len(extents); i++ {
		if extents[i].outStart < extents[i-1].outEnd {
			return nil, nil, 0, 0, fmt.Errorf("%w: overlapping payload dst extents", ErrFormat)
		}
	}

	var maxOutEnd int64
	if len(extents) > 0 {
		maxOutEnd = extents[len(extents)-1].outEnd
	}

	partSize := maxOutEnd
	if hasNewPartSize {
		if newPartSizeU64 > math.MaxInt64 {
			return nil, nil, 0, 0, fmt.Errorf("%w: payload partition size overflow", ErrFormat)
		}
		partSize = int64(newPartSizeU64)
		aligned, ok := payloadAlignUp(partSize, blockSize)
		if !ok || maxOutEnd > aligned {
			return nil, nil, 0, 0, fmt.Errorf("%w: payload extents exceed declared partition size", ErrFormat)
		}
	}

	ops = slices.Clip(ops)
	extents = slices.Clip(extents)
	tableMeta := metaUsed - initialMeta
	return ops, extents, tableMeta, partSize, nil
}

func payloadAlignUp(v, align int64) (int64, bool) {
	if v < 0 || align <= 0 {
		return 0, false
	}
	rem := v % align
	if rem == 0 {
		return v, true
	}
	return containerAddInt64(v, align-rem)
}

func payloadParseOp(raw []byte, opIdx int, blockSize, dataBase, fileSize, initialMeta, metaUsed, maxMeta int64, dstExtents *[]payloadExtent) (payloadOp, int64, error) {
	var opType uint64
	hasType := false
	var dataOffU64, dataLenU64 uint64
	var opOff int64

	b := raw
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return payloadOp{}, 0, fmt.Errorf("%w: malformed InstallOperation tag", ErrFormat)
		}
		b = b[n:]

		switch num {
		case 1: // required Type type = 1
			if typ != protowire.VarintType {
				return payloadOp{}, 0, fmt.Errorf("%w: InstallOperation.type bad wire type", ErrFormat)
			}
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return payloadOp{}, 0, fmt.Errorf("%w: InstallOperation.type bad varint", ErrFormat)
			}
			b = b[m:]
			opType = v
			hasType = true

		case 2: // optional uint64 data_offset = 2
			if typ != protowire.VarintType {
				return payloadOp{}, 0, fmt.Errorf("%w: InstallOperation.data_offset bad wire type", ErrFormat)
			}
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return payloadOp{}, 0, fmt.Errorf("%w: InstallOperation.data_offset bad varint", ErrFormat)
			}
			b = b[m:]
			dataOffU64 = v

		case 3: // optional uint64 data_length = 3
			if typ != protowire.VarintType {
				return payloadOp{}, 0, fmt.Errorf("%w: InstallOperation.data_length bad wire type", ErrFormat)
			}
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return payloadOp{}, 0, fmt.Errorf("%w: InstallOperation.data_length bad varint", ErrFormat)
			}
			b = b[m:]
			dataLenU64 = v

		case 6: // repeated Extent dst_extents = 6
			if typ != protowire.BytesType {
				return payloadOp{}, 0, fmt.Errorf("%w: InstallOperation.dst_extents bad wire type", ErrFormat)
			}
			extBytes, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return payloadOp{}, 0, fmt.Errorf("%w: InstallOperation.dst_extents truncated", ErrFormat)
			}
			b = b[m:]

			nextMeta, ok := otaAddInt64(metaUsed, payloadExtentMetaBytes)
			if !ok || nextMeta > maxMeta || nextMeta-initialMeta > math.MaxInt {
				return payloadOp{}, 0, fmt.Errorf("%w: payload extent table exceeds metadata limit", ErrLimit)
			}
			metaUsed = nextMeta

			re, err := payloadParseExtent(extBytes)
			if err != nil {
				return payloadOp{}, 0, err
			}
			endBlk, ok := otaAddInt64(re.startBlock, re.numBlocks)
			if !ok {
				return payloadOp{}, 0, fmt.Errorf("%w: extent block overflow", ErrFormat)
			}
			outStart, ok := otaMulInt64(re.startBlock, blockSize)
			if !ok {
				return payloadOp{}, 0, fmt.Errorf("%w: extent start byte overflow", ErrFormat)
			}
			outEnd, ok := otaMulInt64(endBlk, blockSize)
			if !ok {
				return payloadOp{}, 0, fmt.Errorf("%w: extent end byte overflow", ErrFormat)
			}
			nextOpOff, ok := otaAddInt64(opOff, outEnd-outStart)
			if !ok {
				return payloadOp{}, 0, fmt.Errorf("%w: op output size overflow", ErrFormat)
			}
			*dstExtents = append(*dstExtents, payloadExtent{
				outStart: outStart,
				outEnd:   outEnd,
				opIdx:    opIdx,
				opOff:    opOff,
			})
			opOff = nextOpOff

		default:
			m, err := payloadSkipField(num, typ, b)
			if err != nil {
				return payloadOp{}, 0, err
			}
			b = b[m:]
		}
	}

	if !hasType {
		return payloadOp{}, 0, fmt.Errorf("%w: InstallOperation missing type", ErrFormat)
	}
	switch opType {
	case payloadOpReplace, payloadOpReplaceBZ, payloadOpZero, payloadOpReplaceXZ:
	default:
		return payloadOp{}, 0, fmt.Errorf("%w: unsupported delta payload operation type %d", ErrUnsupported, opType)
	}

	op := payloadOp{
		kind:     opType,
		dstBytes: opOff,
	}

	switch opType {
	case payloadOpZero:
		if dataLenU64 != 0 {
			return payloadOp{}, 0, fmt.Errorf("%w: ZERO op has non-zero data_length %d", ErrFormat, dataLenU64)
		}

	case payloadOpReplace:
		if dataOffU64 > math.MaxInt64 || dataLenU64 > math.MaxInt64 {
			return payloadOp{}, 0, fmt.Errorf("%w: REPLACE op offset/length overflow", ErrFormat)
		}
		if int64(dataLenU64) != op.dstBytes {
			return payloadOp{}, 0, fmt.Errorf("%w: REPLACE op data_length %d != dst size %d", ErrFormat, dataLenU64, op.dstBytes)
		}
		if dataLenU64 > 0 {
			absOff, ok := otaAddInt64(dataBase, int64(dataOffU64))
			if !ok {
				return payloadOp{}, 0, fmt.Errorf("%w: REPLACE op offset overflow", ErrFormat)
			}
			absEnd, ok := otaAddInt64(absOff, int64(dataLenU64))
			if !ok || absEnd > fileSize {
				return payloadOp{}, 0, fmt.Errorf("%w: REPLACE op data extends past payload", ErrFormat)
			}
			op.srcOff = absOff
			op.srcLen = int64(dataLenU64)
		}

	case payloadOpReplaceBZ, payloadOpReplaceXZ:
		if dataOffU64 > math.MaxInt64 || dataLenU64 > math.MaxInt64 {
			return payloadOp{}, 0, fmt.Errorf("%w: compressed op offset/length overflow", ErrFormat)
		}
		if (op.dstBytes > 0 && dataLenU64 == 0) || (op.dstBytes == 0 && dataLenU64 != 0) {
			return payloadOp{}, 0, fmt.Errorf("%w: compressed op inconsistent data_length %d for dst size %d", ErrFormat, dataLenU64, op.dstBytes)
		}
		if dataLenU64 > 0 {
			absOff, ok := otaAddInt64(dataBase, int64(dataOffU64))
			if !ok {
				return payloadOp{}, 0, fmt.Errorf("%w: compressed op offset overflow", ErrFormat)
			}
			absEnd, ok := otaAddInt64(absOff, int64(dataLenU64))
			if !ok || absEnd > fileSize {
				return payloadOp{}, 0, fmt.Errorf("%w: compressed op data extends past payload", ErrFormat)
			}
			op.srcOff = absOff
			op.srcLen = int64(dataLenU64)
		}
	}

	return op, metaUsed, nil
}

func (pr *payloadReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("%w: negative offset %d", ErrFormat, off)
	}
	if off >= pr.size {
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
	if rem := pr.size - off; int64(want) > rem {
		want = int(rem)
		eof = true
	}

	need := int64(want)
	for {
		cur := pr.outBytes.Load()
		if need > pr.lim.MaxReadBytes-cur {
			return 0, fmt.Errorf("%w: payload output exceeds read limit %d", ErrLimit, pr.lim.MaxReadBytes)
		}
		if pr.outBytes.CompareAndSwap(cur, cur+need) {
			break
		}
	}

	idx := sort.Search(len(pr.extents), func(i int) bool {
		return pr.extents[i].outEnd > off
	})

	done := 0
	for done < want {
		cur := off + int64(done)
		for idx < len(pr.extents) && pr.extents[idx].outEnd <= cur {
			idx++
		}
		if idx >= len(pr.extents) || cur < pr.extents[idx].outStart {
			// Gap between extents reads as zeros.
			step := int64(want - done)
			if idx < len(pr.extents) && pr.extents[idx].outStart-cur < step {
				step = pr.extents[idx].outStart - cur
			}
			clear(p[done : done+int(step)])
			done += int(step)
			continue
		}

		ext := pr.extents[idx]
		avail := ext.outEnd - cur
		step := int64(want - done)
		if step > avail {
			step = avail
		}
		dst := p[done : done+int(step)]
		inOpOff := ext.opOff + (cur - ext.outStart)
		op := pr.ops[ext.opIdx]

		switch op.kind {
		case payloadOpZero:
			clear(dst)
		case payloadOpReplace:
			if err := containerReadFullAt(pr.r, dst, op.srcOff+inOpOff); err != nil {
				if short := need - int64(done); short > 0 {
					pr.outBytes.Add(-short)
				}
				return done, err
			}
		case payloadOpReplaceBZ, payloadOpReplaceXZ:
			if err := pr.readCompressedOp(ext.opIdx, inOpOff, dst); err != nil {
				if short := need - int64(done); short > 0 {
					pr.outBytes.Add(-short)
				}
				return done, err
			}
		default:
			if short := need - int64(done); short > 0 {
				pr.outBytes.Add(-short)
			}
			return done, fmt.Errorf("%w: invalid op kind %d", ErrFormat, op.kind)
		}

		done += int(step)
	}

	if eof {
		return done, io.EOF
	}
	return done, nil
}

func (pr *payloadReader) readCompressedOp(opIdx int, inOpOff int64, dst []byte) error {
	pr.mu.Lock()
	defer pr.mu.Unlock()

	if pr.lastOpIdx != opIdx {
		op := pr.ops[opIdx]
		if op.dstBytes > pr.maxOpBytes || op.dstBytes > math.MaxInt {
			return fmt.Errorf("%w: payload op %d size %d exceeds remaining metadata limit %d",
				ErrLimit, opIdx, op.dstBytes, pr.maxOpBytes)
		}
		nextDecomp, ok := otaAddInt64(pr.decompBytes, op.dstBytes)
		budget := min(pr.lim.MaxReadBytes, payloadMaxDecomp)
		if !ok || nextDecomp > budget {
			return fmt.Errorf("%w: payload op %d decompression exceeds limit %d",
				ErrLimit, opIdx, budget)
		}
		pr.decompBytes = nextDecomp
		// Release the previous cached op before allocating the next one.
		pr.lastOpIdx = -1
		pr.lastOpData = nil

		// Buffered: the decompressors read a few bytes at a time, and each read of the source can be a
		// request to the owner's browser; unbuffered, one update file took 8.7 million reads.
		sec := bufio.NewReaderSize(io.NewSectionReader(pr.r, op.srcOff, op.srcLen), 256<<10)
		var dec io.Reader
		switch op.kind {
		case payloadOpReplaceBZ:
			dec = bzip2.NewReader(sec)
		case payloadOpReplaceXZ:
			xr, err := (xz.ReaderConfig{
				DictCap:      payloadMaxXZDict,
				SingleStream: true,
			}).NewReader(sec)
			if err != nil {
				if errors.Is(err, ErrLimit) {
					return err
				}
				return fmt.Errorf("%w: payload op %d xz header: %v", ErrFormat, opIdx, err)
			}
			dec = xr
		default:
			return fmt.Errorf("%w: unsupported compressed op kind %d", ErrFormat, op.kind)
		}

		buf := make([]byte, int(op.dstBytes))
		if _, err := io.ReadFull(dec, buf); err != nil {
			if errors.Is(err, ErrLimit) {
				return err
			}
			return fmt.Errorf("%w: payload op %d decompress: %v", ErrFormat, opIdx, err)
		}

		var extra [1]byte
		eofReached := false
		for tries := 0; tries < 64; tries++ {
			n, err := dec.Read(extra[:])
			if n > 0 {
				return fmt.Errorf("%w: payload op %d output exceeds declared size %d", ErrLimit, opIdx, op.dstBytes)
			}
			if err == io.EOF {
				eofReached = true
				break
			}
			if err != nil {
				if errors.Is(err, ErrLimit) {
					return err
				}
				return fmt.Errorf("%w: payload op %d decompress tail: %v", ErrFormat, opIdx, err)
			}
		}
		if !eofReached {
			return fmt.Errorf("%w: payload op %d decompress did not reach EOF", ErrFormat, opIdx)
		}

		pr.lastOpIdx = opIdx
		pr.lastOpData = buf
	}

	if inOpOff < 0 || int64(len(dst)) > int64(len(pr.lastOpData))-inOpOff {
		return fmt.Errorf("%w: payload op %d offset out of bounds", ErrFormat, opIdx)
	}
	copy(dst, pr.lastOpData[inOpOff:inOpOff+int64(len(dst))])
	return nil
}
