package extract

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

const (
	squashMagic               = uint32(0x73717368) // "hsqs"
	squashSuperSize           = 96
	squashMetaBlockMax        = 8192
	squashMetaUncompBit       = uint16(0x8000)
	squashMetaSizeMask        = uint16(0x7fff)
	squashDataUncompBit       = uint32(1 << 24)
	squashDataSizeMask        = uint32(0x00ffffff)
	squashDataReservedMask    = uint32(0xfe000000)
	squashInvalidFrag         = uint32(0xffffffff)
	squashInvalidTable        = uint64(0xffffffffffffffff)
	squashDirHeaderSize       = 12
	squashDirEntryFixed       = 8
	squashDirMaxCount         = 256
	squashMaxNameLen          = 256
	squashFragEntrySize       = 16
	squashFragsPerBlock       = squashMetaBlockMax / squashFragEntrySize
	squashMaxSymlinkLen       = 65536
	squashMinXZDict           = uint64(4096)
	squashMaxXZDict           = uint64(16 << 20)
	squashFlagCompOpts        = uint16(0x0400)
	squashMaxZSTDWindow       = uint64(1 << 20)
	squashMaxZSTDMemory       = uint64(4 << 20)
	squashZSTDMinLevel        = 1
	squashZSTDMaxLevel        = 22
	squashMetaBlockOverhead   = int64(160)
	squashDirEntryOverhead    = int64(96)
	squashBlockListChunkWords = 1024

	squashCompGzip = 1
	squashCompLZMA = 2
	squashCompLZO  = 3
	squashCompXZ   = 4
	squashCompLZ4  = 5
	squashCompZSTD = 6

	squashTypeDir      = 1
	squashTypeReg      = 2
	squashTypeSymlink  = 3
	squashTypeBlkDev   = 4
	squashTypeChrDev   = 5
	squashTypeFIFO     = 6
	squashTypeSocket   = 7
	squashTypeLDir     = 8
	squashTypeLReg     = 9
	squashTypeLSymlink = 10
	squashTypeLBlkDev  = 11
	squashTypeLChrDev  = 12
	squashTypeLFIFO    = 13
	squashTypeLSocket  = 14
)

type squashSuper struct {
	inodes          uint32
	blockSize       uint32
	blockLog        uint16
	fragments       uint32
	compression     uint16
	flags           uint16
	rootInode       uint64
	bytesUsed       int64
	inodeTableStart int64
	dirTableStart   int64
	fragTableStart  int64
}

type squashMetaBlock struct {
	data    []byte
	nextOff int64
}

type squashInode struct {
	ref         uint64
	typ         uint16
	mode        fs.FileMode
	inodeNum    uint32
	fileSize    uint64
	dirStart    uint64
	dirOff      uint16
	dirBytes    uint64
	blocksStart uint64
	fragment    uint32
	fragOff     uint32
	blockWords  []uint32
	symlink     string
}

type squashDirKey struct {
	inodeRef  uint64
	dirStart  uint64
	dirOffset uint16
	dirBytes  uint64
}

type squashFS struct {
	mu              sync.Mutex
	r               *CountingReaderAt
	size            int64
	lim             Limits
	sb              squashSuper
	root            squashInode
	metaCache       map[int64]squashMetaBlock
	metaOrder       []int64
	metaHead        int
	metaCachedBytes int64
	metaReserved    int64
	fragCacheIdx    uint32
	fragCacheValid  bool
	fragCacheData   []byte
}

func squashValidateLimits(lim Limits) (Limits, error) {
	if lim.MaxFileSize < 0 || lim.MaxDirEntries < 0 || lim.MaxDepth < 0 ||
		lim.MaxSymlinks < 0 || lim.MaxMetadata < 0 || lim.MaxReadBytes < 0 {
		return Limits{}, fmt.Errorf("squashfs: negative limit: %w", ErrLimit)
	}
	if lim == (Limits{}) {
		return DefaultLimits(), nil
	}
	return lim, nil
}

// OpenSquashFS opens a SquashFS 4.0 image backed by r of total byte length size.
// It supports gzip (zlib), xz, and zstd compression and refuses lzma, lzo, and lz4
// with ErrUnsupported. Every table read and allocation is bounded by lim.
func OpenSquashFS(r io.ReaderAt, size int64, lim Limits) (FS, error) {
	if r == nil || size < squashSuperSize {
		return nil, fmt.Errorf("squashfs: image too small (%d bytes): %w", size, ErrFormat)
	}
	lim, err := squashValidateLimits(lim)
	if err != nil {
		return nil, err
	}
	if lim.MaxMetadata < squashSuperSize {
		return nil, fmt.Errorf("squashfs: MaxMetadata %d smaller than superblock: %w", lim.MaxMetadata, ErrLimit)
	}

	cr := &CountingReaderAt{R: r, Max: lim.MaxReadBytes}
	s := &squashFS{
		r:         cr,
		size:      size,
		lim:       lim,
		metaCache: make(map[int64]squashMetaBlock),
	}

	var raw [squashSuperSize]byte
	if err := s.readExact(0, raw[:]); err != nil {
		return nil, err
	}

	magic := binary.LittleEndian.Uint32(raw[0:4])
	if magic != squashMagic {
		return nil, fmt.Errorf("squashfs: bad magic 0x%08x: %w", magic, ErrFormat)
	}

	major := binary.LittleEndian.Uint16(raw[28:30])
	minor := binary.LittleEndian.Uint16(raw[30:32])
	if major != 4 || minor != 0 {
		return nil, fmt.Errorf("squashfs: version %d.%d: %w", major, minor, ErrUnsupported)
	}

	comp := binary.LittleEndian.Uint16(raw[20:22])
	switch comp {
	case squashCompGzip, squashCompXZ, squashCompZSTD:
	case squashCompLZMA, squashCompLZO, squashCompLZ4:
		return nil, fmt.Errorf("squashfs: compression id %d: %w", comp, ErrUnsupported)
	default:
		return nil, fmt.Errorf("squashfs: unknown compression id %d: %w", comp, ErrFormat)
	}

	inodes := binary.LittleEndian.Uint32(raw[4:8])
	if inodes == 0 {
		return nil, fmt.Errorf("squashfs: zero inodes: %w", ErrFormat)
	}

	blockSize := binary.LittleEndian.Uint32(raw[12:16])
	blockLog := binary.LittleEndian.Uint16(raw[22:24])
	if blockLog < 12 || blockLog > 20 || (uint32(1)<<blockLog) != blockSize {
		return nil, fmt.Errorf("squashfs: invalid block_size %d / block_log %d: %w", blockSize, blockLog, ErrFormat)
	}

	bytesUsedU64 := binary.LittleEndian.Uint64(raw[40:48])
	if bytesUsedU64 < squashSuperSize || bytesUsedU64 > uint64(size) {
		return nil, fmt.Errorf("squashfs: bytes_used %d out of range [96, %d]: %w", bytesUsedU64, size, ErrFormat)
	}
	bytesUsed := int64(bytesUsedU64)

	inodeStartU64 := binary.LittleEndian.Uint64(raw[64:72])
	if inodeStartU64 < squashSuperSize || inodeStartU64 >= bytesUsedU64 {
		return nil, fmt.Errorf("squashfs: inode_table_start %d out of range: %w", inodeStartU64, ErrFormat)
	}

	dirStartU64 := binary.LittleEndian.Uint64(raw[72:80])
	if dirStartU64 < squashSuperSize || dirStartU64 > bytesUsedU64 {
		return nil, fmt.Errorf("squashfs: directory_table_start %d out of range: %w", dirStartU64, ErrFormat)
	}

	fragments := binary.LittleEndian.Uint32(raw[16:20])
	fragStartU64 := binary.LittleEndian.Uint64(raw[80:88])
	var fragStart int64
	if fragments > 0 {
		if fragStartU64 == squashInvalidTable || fragStartU64 < squashSuperSize || fragStartU64 >= bytesUsedU64 {
			return nil, fmt.Errorf("squashfs: fragment_table_start %d out of range: %w", fragStartU64, ErrFormat)
		}
		numFragBlocks := (uint64(fragments) + squashFragsPerBlock - 1) / squashFragsPerBlock
		if numFragBlocks > (bytesUsedU64-fragStartU64)/8 {
			return nil, fmt.Errorf("squashfs: fragment table (%d entries) overflows image: %w", fragments, ErrFormat)
		}
		fragStart = int64(fragStartU64)
	}

	s.sb = squashSuper{
		inodes:          inodes,
		blockSize:       blockSize,
		blockLog:        blockLog,
		fragments:       fragments,
		compression:     comp,
		flags:           binary.LittleEndian.Uint16(raw[24:26]),
		rootInode:       binary.LittleEndian.Uint64(raw[32:40]),
		bytesUsed:       bytesUsed,
		inodeTableStart: int64(inodeStartU64),
		dirTableStart:   int64(dirStartU64),
		fragTableStart:  fragStart,
	}

	if s.sb.compression == squashCompZSTD && (s.sb.flags&squashFlagCompOpts) != 0 {
		if err := s.readZSTDCompOptions(); err != nil {
			return nil, err
		}
	}

	root, err := s.readInode(s.sb.rootInode, false)
	if err != nil {
		return nil, err
	}
	if !root.mode.IsDir() {
		return nil, fmt.Errorf("squashfs: root inode is not a directory: %w", ErrFormat)
	}
	s.root = root
	return s, nil
}

func (s *squashFS) readExact(off int64, dst []byte) error {
	if off < 0 || off > s.size || int64(len(dst)) > s.size-off {
		return fmt.Errorf("squashfs: read [%d, +%d) outside image size %d: %w", off, len(dst), s.size, ErrFormat)
	}
	done := 0
	for done < len(dst) {
		if int64(len(dst)-done) > s.r.Max-s.r.Read {
			return fmt.Errorf("squashfs: %w", ErrLimit)
		}
		n, err := s.r.ReadAt(dst[done:], off+int64(done))
		done += n
		if done == len(dst) && (err == nil || errors.Is(err, io.EOF)) {
			return nil
		}
		if err != nil {
			if errors.Is(err, ErrLimit) {
				return fmt.Errorf("squashfs: %w", err)
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return fmt.Errorf("squashfs: truncated read at %d: %w", off+int64(done), ErrFormat)
			}
			return fmt.Errorf("squashfs: read at %d: %w", off+int64(done), err)
		}
		if n == 0 {
			return fmt.Errorf("squashfs: zero-byte read at %d: %w", off+int64(done), ErrFormat)
		}
	}
	return nil
}

func squashReadBounded(r io.Reader, maxOut int64) ([]byte, bool, error) {
	if maxOut < 0 {
		return nil, true, nil
	}
	var out []byte
	if maxOut > 0 {
		initCap := int(maxOut)
		if initCap > 512 {
			initCap = 512
		}
		out = make([]byte, 0, initCap)
		zeroReads := 0
		for int64(len(out)) < maxOut {
			if len(out) == cap(out) {
				newCap := cap(out) * 2
				if newCap <= 0 || int64(newCap) > maxOut {
					newCap = int(maxOut)
				}
				grown := make([]byte, len(out), newCap)
				copy(grown, out)
				out = grown
			}
			n, err := r.Read(out[len(out):cap(out)])
			out = out[:len(out)+n]
			if err != nil {
				if errors.Is(err, io.EOF) {
					return out, false, nil
				}
				return nil, false, err
			}
			if n == 0 {
				zeroReads++
				if zeroReads >= 100 {
					return nil, false, io.ErrNoProgress
				}
			} else {
				zeroReads = 0
			}
		}
	}
	var extra [1]byte
	zeroReads := 0
	for {
		n, err := r.Read(extra[:])
		if n > 0 {
			return nil, true, nil
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, false, nil
			}
			return nil, false, err
		}
		zeroReads++
		if zeroReads >= 100 {
			return nil, false, io.ErrNoProgress
		}
	}
}

func (s *squashFS) decompress(src []byte, maxOut int64, limitErr bool) ([]byte, error) {
	switch s.sb.compression {
	case squashCompGzip:
		zr, err := zlib.NewReader(bytes.NewReader(src))
		if err != nil {
			return nil, fmt.Errorf("squashfs: zlib header: %w", ErrFormat)
		}
		out, exceeded, err := squashReadBounded(zr, maxOut)
		closeErr := zr.Close()
		if err != nil {
			return nil, fmt.Errorf("squashfs: zlib decompress: %w", ErrFormat)
		}
		if exceeded {
			if limitErr {
				return nil, fmt.Errorf("squashfs: decompressed block exceeds metadata limit: %w", ErrLimit)
			}
			return nil, fmt.Errorf("squashfs: decompressed block exceeds %d bytes: %w", maxOut, ErrFormat)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("squashfs: zlib checksum: %w", ErrFormat)
		}
		return out, nil

	case squashCompXZ:
		dictCap := squashMaxXZDict
		if uint64(s.lim.MaxMetadata) < dictCap {
			dictCap = uint64(s.lim.MaxMetadata)
		}
		if dictCap < squashMinXZDict {
			return nil, fmt.Errorf("squashfs: MaxMetadata %d below minimum xz dictionary: %w", s.lim.MaxMetadata, ErrLimit)
		}
		cfg := xz.ReaderConfig{
			DictCap:      int(dictCap),
			SingleStream: true,
		}
		xr, err := cfg.NewReader(bytes.NewReader(src))
		if err != nil {
			return nil, fmt.Errorf("squashfs: xz header: %w", ErrFormat)
		}
		out, exceeded, err := squashReadBounded(xr, maxOut)
		if err != nil {
			return nil, fmt.Errorf("squashfs: xz decompress: %w", ErrFormat)
		}
		if exceeded {
			if limitErr {
				return nil, fmt.Errorf("squashfs: decompressed block exceeds metadata limit: %w", ErrLimit)
			}
			return nil, fmt.Errorf("squashfs: decompressed block exceeds %d bytes: %w", maxOut, ErrFormat)
		}
		return out, nil

	case squashCompZSTD:
		zr, err := zstd.NewReader(
			bytes.NewReader(src),
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxWindow(squashMaxZSTDWindow),
			zstd.WithDecoderMaxMemory(squashMaxZSTDMemory),
		)
		if err != nil {
			return nil, fmt.Errorf("squashfs: zstd reader: %w", ErrFormat)
		}
		defer zr.Close()
		out, exceeded, err := squashReadBounded(zr, maxOut)
		if err != nil {
			if errors.Is(err, zstd.ErrWindowSizeExceeded) || errors.Is(err, zstd.ErrDecoderSizeExceeded) {
				return nil, fmt.Errorf("squashfs: zstd decoder limit: %w", ErrLimit)
			}
			return nil, fmt.Errorf("squashfs: zstd decompress: %w", ErrFormat)
		}
		if exceeded {
			if limitErr {
				return nil, fmt.Errorf("squashfs: decompressed block exceeds metadata limit: %w", ErrLimit)
			}
			return nil, fmt.Errorf("squashfs: decompressed block exceeds %d bytes: %w", maxOut, ErrFormat)
		}
		return out, nil

	default:
		return nil, fmt.Errorf("squashfs: compression id %d: %w", s.sb.compression, ErrUnsupported)
	}
}

func (s *squashFS) readZSTDCompOptions() error {
	blk, err := s.readMetaBlock(squashSuperSize)
	if err != nil {
		return err
	}
	if blk.nextOff > s.sb.inodeTableStart || blk.nextOff > s.sb.dirTableStart ||
		(s.sb.fragments > 0 && blk.nextOff > s.sb.fragTableStart) {
		return fmt.Errorf("squashfs: zstd compressor options block overlaps metadata tables: %w", ErrFormat)
	}
	if len(blk.data) != 4 {
		return fmt.Errorf("squashfs: invalid zstd compressor options size %d: %w", len(blk.data), ErrFormat)
	}
	level := int32(binary.LittleEndian.Uint32(blk.data[0:4]))
	if level < squashZSTDMinLevel || level > squashZSTDMaxLevel {
		return fmt.Errorf("squashfs: unsupported zstd compression level %d: %w", level, ErrUnsupported)
	}
	return nil
}

func (s *squashFS) metaAvailLocked() int64 {
	avail := s.lim.MaxMetadata - s.metaReserved
	if avail <= 0 {
		return 0
	}
	avail -= s.metaCachedBytes
	if avail <= 0 {
		return 0
	}
	if s.fragCacheValid {
		avail -= int64(len(s.fragCacheData)) + squashMetaBlockOverhead
		if avail <= 0 {
			return 0
		}
	}
	return avail
}

func (s *squashFS) metaBytesUsed() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	used := s.metaCachedBytes + s.metaReserved
	if s.fragCacheValid {
		used += int64(len(s.fragCacheData)) + squashMetaBlockOverhead
	}
	return used
}

func (s *squashFS) evictMetaFor(need int64) {
	if s.fragCacheValid && need > s.metaAvailLocked() {
		s.fragCacheData = nil
		s.fragCacheValid = false
	}
	for s.metaHead < len(s.metaOrder) && need > s.metaAvailLocked() {
		k := s.metaOrder[s.metaHead]
		s.metaHead++
		if blk, ok := s.metaCache[k]; ok {
			s.metaCachedBytes -= int64(len(blk.data)) + squashMetaBlockOverhead
			delete(s.metaCache, k)
		}
	}
	if s.metaHead == len(s.metaOrder) {
		s.metaOrder = nil
		s.metaHead = 0
		if len(s.metaCache) == 0 {
			s.metaCache = make(map[int64]squashMetaBlock)
		}
	} else if s.metaHead > 64 && s.metaHead*2 >= len(s.metaOrder) {
		n := copy(s.metaOrder, s.metaOrder[s.metaHead:])
		s.metaOrder = s.metaOrder[:n]
		s.metaHead = 0
	}
}

func (s *squashFS) readMetaBlock(fileOff int64) (squashMetaBlock, error) {
	if blk, ok := s.metaCache[fileOff]; ok {
		return blk, nil
	}
	if fileOff < squashSuperSize || fileOff > s.sb.bytesUsed-2 {
		return squashMetaBlock{}, fmt.Errorf("squashfs: metadata block offset %d out of range: %w", fileOff, ErrFormat)
	}
	var hdrBuf [2]byte
	if err := s.readExact(fileOff, hdrBuf[:]); err != nil {
		return squashMetaBlock{}, err
	}
	hdr := binary.LittleEndian.Uint16(hdrBuf[:])
	uncomp := (hdr & squashMetaUncompBit) != 0
	diskSize := int64(hdr & squashMetaSizeMask)
	if diskSize == 0 || diskSize > squashMetaBlockMax {
		return squashMetaBlock{}, fmt.Errorf("squashfs: invalid metadata block size %d: %w", diskSize, ErrFormat)
	}
	if diskSize > s.sb.bytesUsed-(fileOff+2) {
		return squashMetaBlock{}, fmt.Errorf("squashfs: metadata block at %d (size %d) overflows image: %w", fileOff, diskSize, ErrFormat)
	}
	if diskSize > s.lim.MaxMetadata {
		return squashMetaBlock{}, fmt.Errorf("squashfs: metadata block size %d exceeds MaxMetadata: %w", diskSize, ErrLimit)
	}

	maxOut := int64(squashMetaBlockMax)
	limitErr := false
	if s.lim.MaxMetadata < maxOut {
		maxOut = s.lim.MaxMetadata
		limitErr = true
	}
	if uncomp {
		s.evictMetaFor(diskSize)
	} else {
		s.evictMetaFor(diskSize + maxOut)
	}

	raw := make([]byte, int(diskSize))
	if err := s.readExact(fileOff+2, raw); err != nil {
		return squashMetaBlock{}, err
	}

	var data []byte
	if uncomp {
		data = raw
	} else {
		var err error
		data, err = s.decompress(raw, maxOut, limitErr)
		if err != nil {
			return squashMetaBlock{}, err
		}
	}
	if len(data) == 0 {
		return squashMetaBlock{}, fmt.Errorf("squashfs: empty metadata block at %d: %w", fileOff, ErrFormat)
	}
	if int64(len(data)) > s.lim.MaxMetadata {
		return squashMetaBlock{}, fmt.Errorf("squashfs: metadata block exceeds MaxMetadata: %w", ErrLimit)
	}
	if cap(data) > len(data) {
		exact := make([]byte, len(data))
		copy(exact, data)
		data = exact
	}

	blk := squashMetaBlock{
		data:    data,
		nextOff: fileOff + 2 + diskSize,
	}
	cost := int64(len(data)) + squashMetaBlockOverhead
	s.evictMetaFor(cost)
	if cost <= s.metaAvailLocked() {
		s.metaCache[fileOff] = blk
		s.metaOrder = append(s.metaOrder, fileOff)
		s.metaCachedBytes += cost
	}
	return blk, nil
}

type squashMetaReader struct {
	fs       *squashFS
	blockOff int64
	innerOff int
	cur      squashMetaBlock
	loaded   bool
}

func (mr *squashMetaReader) readExact(dst []byte) error {
	for len(dst) > 0 {
		if !mr.loaded {
			blk, err := mr.fs.readMetaBlock(mr.blockOff)
			if err != nil {
				return err
			}
			if mr.innerOff < 0 || mr.innerOff >= len(blk.data) {
				return fmt.Errorf("squashfs: metadata offset %d >= block length %d: %w", mr.innerOff, len(blk.data), ErrFormat)
			}
			mr.cur = blk
			mr.loaded = true
		}
		if mr.innerOff >= len(mr.cur.data) {
			mr.blockOff = mr.cur.nextOff
			mr.innerOff = 0
			mr.loaded = false
			continue
		}
		n := copy(dst, mr.cur.data[mr.innerOff:])
		mr.innerOff += n
		dst = dst[n:]
	}
	return nil
}

func squashUnixMode(perm uint16) fs.FileMode {
	m := fs.FileMode(perm & 0o777)
	if perm&0o4000 != 0 {
		m |= fs.ModeSetuid
	}
	if perm&0o2000 != 0 {
		m |= fs.ModeSetgid
	}
	if perm&0o1000 != 0 {
		m |= fs.ModeSticky
	}
	return m
}

func squashBasicKind(typ uint16) uint16 {
	switch typ {
	case squashTypeDir, squashTypeLDir:
		return squashTypeDir
	case squashTypeReg, squashTypeLReg:
		return squashTypeReg
	case squashTypeSymlink, squashTypeLSymlink:
		return squashTypeSymlink
	case squashTypeBlkDev, squashTypeLBlkDev:
		return squashTypeBlkDev
	case squashTypeChrDev, squashTypeLChrDev:
		return squashTypeChrDev
	case squashTypeFIFO, squashTypeLFIFO:
		return squashTypeFIFO
	case squashTypeSocket, squashTypeLSocket:
		return squashTypeSocket
	default:
		return 0
	}
}

func (s *squashFS) readInode(ref uint64, readBlocks bool) (squashInode, error) {
	innerOff := int(ref & 0xffff)
	if innerOff >= squashMetaBlockMax {
		return squashInode{}, fmt.Errorf("squashfs: inode offset %d out of range: %w", innerOff, ErrFormat)
	}
	blockOff := ref >> 16
	if blockOff > uint64(s.sb.bytesUsed-s.sb.inodeTableStart) {
		return squashInode{}, fmt.Errorf("squashfs: inode block offset %d out of range: %w", blockOff, ErrFormat)
	}

	mr := &squashMetaReader{
		fs:       s,
		blockOff: s.sb.inodeTableStart + int64(blockOff),
		innerOff: innerOff,
	}

	var base [16]byte
	if err := mr.readExact(base[:]); err != nil {
		return squashInode{}, err
	}
	typ := binary.LittleEndian.Uint16(base[0:2])
	perm := binary.LittleEndian.Uint16(base[2:4])
	inoNum := binary.LittleEndian.Uint32(base[12:16])

	ino := squashInode{
		ref:      ref,
		typ:      typ,
		inodeNum: inoNum,
		fragment: squashInvalidFrag,
	}

	switch typ {
	case squashTypeDir:
		var b [16]byte
		if err := mr.readExact(b[:]); err != nil {
			return squashInode{}, err
		}
		fileSize := uint64(binary.LittleEndian.Uint16(b[8:10]))
		if fileSize < 3 {
			return squashInode{}, fmt.Errorf("squashfs: basic dir size %d < 3: %w", fileSize, ErrFormat)
		}
		dirOff := binary.LittleEndian.Uint16(b[10:12])
		if dirOff >= squashMetaBlockMax {
			return squashInode{}, fmt.Errorf("squashfs: dir offset %d out of range: %w", dirOff, ErrFormat)
		}
		ino.mode = squashUnixMode(perm) | fs.ModeDir
		ino.dirStart = uint64(binary.LittleEndian.Uint32(b[0:4]))
		ino.dirBytes = fileSize - 3
		ino.dirOff = dirOff

	case squashTypeLDir:
		var b [24]byte
		if err := mr.readExact(b[:]); err != nil {
			return squashInode{}, err
		}
		fileSize := uint64(binary.LittleEndian.Uint32(b[4:8]))
		if fileSize < 3 {
			return squashInode{}, fmt.Errorf("squashfs: extended dir size %d < 3: %w", fileSize, ErrFormat)
		}
		dirOff := binary.LittleEndian.Uint16(b[18:20])
		if dirOff >= squashMetaBlockMax {
			return squashInode{}, fmt.Errorf("squashfs: extended dir offset %d out of range: %w", dirOff, ErrFormat)
		}
		ino.mode = squashUnixMode(perm) | fs.ModeDir
		ino.dirStart = uint64(binary.LittleEndian.Uint32(b[8:12]))
		ino.dirBytes = fileSize - 3
		ino.dirOff = dirOff

	case squashTypeReg:
		var b [16]byte
		if err := mr.readExact(b[:]); err != nil {
			return squashInode{}, err
		}
		ino.mode = squashUnixMode(perm)
		ino.blocksStart = uint64(binary.LittleEndian.Uint32(b[0:4]))
		ino.fragment = binary.LittleEndian.Uint32(b[4:8])
		ino.fragOff = binary.LittleEndian.Uint32(b[8:12])
		ino.fileSize = uint64(binary.LittleEndian.Uint32(b[12:16]))
		if readBlocks {
			if err := s.readFileBlockList(mr, &ino); err != nil {
				return squashInode{}, err
			}
		}

	case squashTypeLReg:
		var b [40]byte
		if err := mr.readExact(b[:]); err != nil {
			return squashInode{}, err
		}
		fileSize := binary.LittleEndian.Uint64(b[8:16])
		if fileSize > uint64(math.MaxInt64) {
			return squashInode{}, fmt.Errorf("squashfs: file size %d overflows int64: %w", fileSize, ErrLimit)
		}
		ino.mode = squashUnixMode(perm)
		ino.blocksStart = binary.LittleEndian.Uint64(b[0:8])
		ino.fileSize = fileSize
		ino.fragment = binary.LittleEndian.Uint32(b[28:32])
		ino.fragOff = binary.LittleEndian.Uint32(b[32:36])
		if readBlocks {
			if err := s.readFileBlockList(mr, &ino); err != nil {
				return squashInode{}, err
			}
		}

	case squashTypeSymlink, squashTypeLSymlink:
		var b [8]byte
		if err := mr.readExact(b[:]); err != nil {
			return squashInode{}, err
		}
		symSize := binary.LittleEndian.Uint32(b[4:8])
		if symSize == 0 {
			return squashInode{}, fmt.Errorf("squashfs: empty symlink target: %w", ErrFormat)
		}
		if symSize > squashMaxSymlinkLen || int64(symSize) > s.lim.MaxMetadata {
			return squashInode{}, fmt.Errorf("squashfs: symlink length %d over limit: %w", symSize, ErrLimit)
		}
		symBytes := int64(symSize)
		s.evictMetaFor(symBytes)
		s.metaReserved += symBytes
		target := make([]byte, int(symSize))
		readErr := mr.readExact(target)
		s.metaReserved -= symBytes
		if readErr != nil {
			return squashInode{}, readErr
		}
		if bytes.IndexByte(target, 0) >= 0 {
			return squashInode{}, fmt.Errorf("squashfs: NUL byte in symlink target: %w", ErrFormat)
		}
		if typ == squashTypeLSymlink {
			var xattr [4]byte
			if err := mr.readExact(xattr[:]); err != nil {
				return squashInode{}, err
			}
		}
		ino.mode = squashUnixMode(perm) | fs.ModeSymlink
		ino.fileSize = uint64(symSize)
		ino.symlink = string(target)

	case squashTypeBlkDev, squashTypeChrDev:
		var b [8]byte
		if err := mr.readExact(b[:]); err != nil {
			return squashInode{}, err
		}
		ino.mode = squashUnixMode(perm) | fs.ModeDevice
		if typ == squashTypeChrDev {
			ino.mode |= fs.ModeCharDevice
		}

	case squashTypeLBlkDev, squashTypeLChrDev:
		var b [12]byte
		if err := mr.readExact(b[:]); err != nil {
			return squashInode{}, err
		}
		ino.mode = squashUnixMode(perm) | fs.ModeDevice
		if typ == squashTypeLChrDev {
			ino.mode |= fs.ModeCharDevice
		}

	case squashTypeFIFO, squashTypeSocket:
		var b [4]byte
		if err := mr.readExact(b[:]); err != nil {
			return squashInode{}, err
		}
		if typ == squashTypeFIFO {
			ino.mode = squashUnixMode(perm) | fs.ModeNamedPipe
		} else {
			ino.mode = squashUnixMode(perm) | fs.ModeSocket
		}

	case squashTypeLFIFO, squashTypeLSocket:
		var b [8]byte
		if err := mr.readExact(b[:]); err != nil {
			return squashInode{}, err
		}
		if typ == squashTypeLFIFO {
			ino.mode = squashUnixMode(perm) | fs.ModeNamedPipe
		} else {
			ino.mode = squashUnixMode(perm) | fs.ModeSocket
		}

	default:
		return squashInode{}, fmt.Errorf("squashfs: unknown inode type %d: %w", typ, ErrFormat)
	}

	return ino, nil
}

func (s *squashFS) readFileBlockList(mr *squashMetaReader, ino *squashInode) error {
	if ino.fileSize > uint64(s.lim.MaxFileSize) {
		return fmt.Errorf("squashfs: file size %d exceeds MaxFileSize %d: %w", ino.fileSize, s.lim.MaxFileSize, ErrLimit)
	}
	blockSize := uint64(s.sb.blockSize)
	var numBlocks uint64
	if ino.fragment == squashInvalidFrag {
		if ino.fileSize > 0 {
			numBlocks = (ino.fileSize-1)/blockSize + 1
		}
	} else {
		if ino.fragment >= s.sb.fragments {
			return fmt.Errorf("squashfs: fragment index %d >= %d: %w", ino.fragment, s.sb.fragments, ErrFormat)
		}
		numBlocks = ino.fileSize / blockSize
	}

	if numBlocks > uint64(s.lim.MaxMetadata)/4 || numBlocks > uint64(math.MaxInt32/4) {
		return fmt.Errorf("squashfs: block list (%d entries) exceeds MaxMetadata: %w", numBlocks, ErrLimit)
	}
	if numBlocks == 0 {
		return nil
	}

	listBytes := int64(numBlocks) * 4
	s.evictMetaFor(listBytes)
	s.metaReserved += listBytes
	defer func() {
		s.metaReserved -= listBytes
	}()

	words := make([]uint32, int(numBlocks))
	curOff := ino.blocksStart
	bytesUsed := uint64(s.sb.bytesUsed)
	var chunk [squashBlockListChunkWords * 4]byte
	for i := uint64(0); i < numBlocks; {
		batch := numBlocks - i
		if batch > squashBlockListChunkWords {
			batch = squashBlockListChunkWords
		}
		if err := mr.readExact(chunk[:batch*4]); err != nil {
			return err
		}
		for j := uint64(0); j < batch; j++ {
			w := binary.LittleEndian.Uint32(chunk[j*4 : j*4+4])
			if w&squashDataReservedMask != 0 {
				return fmt.Errorf("squashfs: invalid block size word 0x%08x: %w", w, ErrFormat)
			}
			diskSize := uint64(w & squashDataSizeMask)
			uncomp := (w & squashDataUncompBit) != 0
			expectedLen := blockSize
			if ino.fragment == squashInvalidFrag && i+j == numBlocks-1 {
				if rem := ino.fileSize % blockSize; rem != 0 {
					expectedLen = rem
				}
			}
			if diskSize > 0 {
				if uncomp && diskSize != expectedLen {
					return fmt.Errorf("squashfs: uncompressed block size %d != expected %d: %w", diskSize, expectedLen, ErrFormat)
				}
				if diskSize > blockSize {
					return fmt.Errorf("squashfs: data block size %d > block_size %d: %w", diskSize, blockSize, ErrFormat)
				}
				if curOff < squashSuperSize || curOff > bytesUsed || diskSize > bytesUsed-curOff {
					return fmt.Errorf("squashfs: data block [%d, +%d) outside image: %w", curOff, diskSize, ErrFormat)
				}
				curOff += diskSize
			}
			words[i+j] = w
		}
		i += batch
	}
	ino.blockWords = words
	return nil
}

type squashDirEntry struct {
	name     string
	inodeRef uint64
	typ      uint16
}

func (s *squashFS) walkDir(dir squashInode, fn func(ent squashDirEntry) (stop bool, err error)) error {
	if !dir.mode.IsDir() {
		return fmt.Errorf("squashfs: not a directory: %w", ErrFormat)
	}
	if dir.dirBytes == 0 {
		return nil
	}
	if dir.dirStart > uint64(s.sb.bytesUsed-s.sb.dirTableStart) {
		return fmt.Errorf("squashfs: dir start_block %d out of range: %w", dir.dirStart, ErrFormat)
	}

	mr := &squashMetaReader{
		fs:       s,
		blockOff: s.sb.dirTableStart + int64(dir.dirStart),
		innerOff: int(dir.dirOff),
	}

	remaining := dir.dirBytes
	totalEntries := 0
	var hdrBuf [squashDirHeaderSize]byte
	var entBuf [squashDirEntryFixed]byte
	var nameBuf [squashMaxNameLen]byte

	for remaining > 0 {
		if remaining < squashDirHeaderSize {
			return fmt.Errorf("squashfs: truncated directory header: %w", ErrFormat)
		}
		if err := mr.readExact(hdrBuf[:]); err != nil {
			return err
		}
		remaining -= squashDirHeaderSize

		count := binary.LittleEndian.Uint32(hdrBuf[0:4])
		if count >= squashDirMaxCount {
			return fmt.Errorf("squashfs: directory header count %d >= %d: %w", count, squashDirMaxCount, ErrFormat)
		}
		startBlock := binary.LittleEndian.Uint32(hdrBuf[4:8])
		if uint64(startBlock) > uint64(s.sb.bytesUsed-s.sb.inodeTableStart) {
			return fmt.Errorf("squashfs: directory entry inode start_block %d out of range: %w", startBlock, ErrFormat)
		}

		for i := uint32(0); i <= count; i++ {
			totalEntries++
			if totalEntries > s.lim.MaxDirEntries {
				return fmt.Errorf("squashfs: directory exceeds MaxDirEntries (%d): %w", s.lim.MaxDirEntries, ErrLimit)
			}
			if remaining < squashDirEntryFixed {
				return fmt.Errorf("squashfs: truncated directory entry: %w", ErrFormat)
			}
			if err := mr.readExact(entBuf[:]); err != nil {
				return err
			}
			remaining -= squashDirEntryFixed

			inOff := binary.LittleEndian.Uint16(entBuf[0:2])
			if inOff >= squashMetaBlockMax {
				return fmt.Errorf("squashfs: directory entry inode offset %d out of range: %w", inOff, ErrFormat)
			}
			entTyp := binary.LittleEndian.Uint16(entBuf[4:6])
			if squashBasicKind(entTyp) == 0 {
				return fmt.Errorf("squashfs: invalid directory entry type %d: %w", entTyp, ErrFormat)
			}
			nameSize := binary.LittleEndian.Uint16(entBuf[6:8])
			if nameSize >= squashMaxNameLen {
				return fmt.Errorf("squashfs: directory entry name length %d out of range: %w", int(nameSize)+1, ErrFormat)
			}
			nameLen := int(nameSize) + 1
			if uint64(nameLen) > remaining {
				return fmt.Errorf("squashfs: truncated directory entry name: %w", ErrFormat)
			}
			if err := mr.readExact(nameBuf[:nameLen]); err != nil {
				return err
			}
			remaining -= uint64(nameLen)

			name := string(nameBuf[:nameLen])
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
				return fmt.Errorf("squashfs: invalid directory entry name %q: %w", name, ErrFormat)
			}

			ent := squashDirEntry{
				name:     name,
				inodeRef: (uint64(startBlock) << 16) | uint64(inOff),
				typ:      entTyp,
			}
			stop, err := fn(ent)
			if err != nil {
				return err
			}
			if stop {
				return nil
			}
		}
	}
	return nil
}

func (s *squashFS) lookupChild(dir squashInode, target string) (squashDirEntry, bool, error) {
	var found squashDirEntry
	var ok bool
	err := s.walkDir(dir, func(ent squashDirEntry) (bool, error) {
		if ent.name == target {
			found = ent
			ok = true
			return true, nil
		}
		return false, nil
	})
	return found, ok, err
}

func squashSplitPath(p string, maxParts int) ([]string, error) {
	if strings.IndexByte(p, 0) >= 0 {
		return nil, fmt.Errorf("squashfs: NUL byte in path: %w", ErrNotFound)
	}
	if p == "" || p == "." || p == "/" {
		return nil, nil
	}
	out, exceeded := fsSplitPathBounded(p, maxParts)
	if exceeded {
		return nil, fmt.Errorf("squashfs: path exceeds MaxDepth (%d): %w", maxParts, ErrLimit)
	}
	return out, nil
}

func squashDirKeyOf(ino squashInode) squashDirKey {
	return squashDirKey{
		inodeRef:  ino.ref,
		dirStart:  ino.dirStart,
		dirOffset: ino.dirOff,
		dirBytes:  ino.dirBytes,
	}
}

func squashHasCycle(stack []squashDirKey, child squashInode) bool {
	for _, anc := range stack {
		if anc.inodeRef == child.ref {
			return true
		}
		if child.dirBytes > 0 && anc.dirBytes > 0 && anc.dirStart == child.dirStart && anc.dirOffset == child.dirOff {
			return true
		}
	}
	return false
}

func (s *squashFS) resolveLocked(p string, followFinal bool, needBlockList bool) (squashInode, string, []squashDirKey, error) {
	pending, err := squashSplitPath(p, s.lim.MaxDepth)
	if err != nil {
		return squashInode{}, "", nil, err
	}

	dirStack := []squashInode{s.root}
	keyStack := []squashDirKey{squashDirKeyOf(s.root)}
	nameStack := []string{"."}

	steps := 0
	symlinks := 0

	for len(pending) > 0 {
		comp := pending[0]
		pending = pending[1:]

		steps++
		if steps > s.lim.MaxDepth {
			return squashInode{}, "", nil, fmt.Errorf("squashfs: path traversal exceeds MaxDepth (%d): %w", s.lim.MaxDepth, ErrLimit)
		}

		if comp == "." {
			continue
		}
		if comp == ".." {
			if len(dirStack) > 1 {
				dirStack = dirStack[:len(dirStack)-1]
				keyStack = keyStack[:len(keyStack)-1]
				nameStack = nameStack[:len(nameStack)-1]
			}
			continue
		}

		curDir := dirStack[len(dirStack)-1]
		ent, ok, err := s.lookupChild(curDir, comp)
		if err != nil {
			return squashInode{}, "", nil, err
		}
		if !ok {
			return squashInode{}, "", nil, fmt.Errorf("squashfs: %q: %w", p, ErrNotFound)
		}

		isLast := len(pending) == 0
		wantBlocks := needBlockList && isLast && squashBasicKind(ent.typ) == squashTypeReg
		child, err := s.readInode(ent.inodeRef, wantBlocks)
		if err != nil {
			return squashInode{}, "", nil, err
		}
		if squashBasicKind(child.typ) != squashBasicKind(ent.typ) {
			return squashInode{}, "", nil, fmt.Errorf("squashfs: directory entry type mismatch for %q: %w", comp, ErrFormat)
		}

		if child.mode&fs.ModeSymlink != 0 && (!isLast || followFinal) {
			symlinks++
			if symlinks > s.lim.MaxSymlinks {
				return squashInode{}, "", nil, fmt.Errorf("squashfs: too many symlinks (>%d): %w", s.lim.MaxSymlinks, ErrLimit)
			}
			target := child.symlink
			if strings.HasPrefix(target, "/") {
				dirStack = dirStack[:1]
				keyStack = keyStack[:1]
				nameStack = nameStack[:1]
			}
			maxMore := s.lim.MaxDepth - steps - len(pending)
			targetComps, err := squashSplitPath(target, maxMore)
			if err != nil {
				if errors.Is(err, ErrLimit) {
					return squashInode{}, "", nil, fmt.Errorf("squashfs: symlink expansion exceeds MaxDepth (%d): %w", s.lim.MaxDepth, ErrLimit)
				}
				return squashInode{}, "", nil, fmt.Errorf("squashfs: invalid symlink target: %w", ErrFormat)
			}
			next := make([]string, 0, len(targetComps)+len(pending))
			next = append(next, targetComps...)
			next = append(next, pending...)
			pending = next
			continue
		}

		if !isLast {
			if !child.mode.IsDir() {
				return squashInode{}, "", nil, fmt.Errorf("squashfs: %q is not a directory: %w", comp, ErrNotFound)
			}
			if squashHasCycle(keyStack, child) {
				return squashInode{}, "", nil, fmt.Errorf("squashfs: directory cycle detected at %q: %w", comp, ErrFormat)
			}
			dirStack = append(dirStack, child)
			keyStack = append(keyStack, squashDirKeyOf(child))
			nameStack = append(nameStack, comp)
			continue
		}

		if child.mode.IsDir() {
			if squashHasCycle(keyStack, child) {
				return squashInode{}, "", nil, fmt.Errorf("squashfs: directory cycle detected at %q: %w", comp, ErrFormat)
			}
			keyStack = append(keyStack, squashDirKeyOf(child))
		}
		return child, comp, keyStack, nil
	}

	return dirStack[len(dirStack)-1], nameStack[len(nameStack)-1], keyStack, nil
}

func (s *squashFS) Lstat(p string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ino, name, _, err := s.resolveLocked(p, false, false)
	if err != nil {
		return Entry{}, err
	}
	var sz int64
	if ino.mode.IsRegular() || ino.mode&fs.ModeSymlink != 0 {
		sz = int64(ino.fileSize)
	}
	return Entry{
		Name: name,
		Mode: ino.mode,
		Size: sz,
	}, nil
}

func (s *squashFS) Readlink(p string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ino, _, _, err := s.resolveLocked(p, false, false)
	if err != nil {
		return "", err
	}
	if ino.mode&fs.ModeSymlink == 0 {
		return "", fmt.Errorf("squashfs: %q is not a symlink: %w", p, ErrFormat)
	}
	return ino.symlink, nil
}

func (s *squashFS) ReadDir(p string) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ino, _, keyStack, err := s.resolveLocked(p, true, false)
	if err != nil {
		return nil, err
	}
	if !ino.mode.IsDir() {
		return nil, fmt.Errorf("squashfs: %q is not a directory: %w", p, ErrFormat)
	}

	var entries []Entry
	var memBytes int64
	defer func() {
		s.metaReserved -= memBytes
	}()
	err = s.walkDir(ino, func(ent squashDirEntry) (bool, error) {
		need := int64(len(ent.name)) + squashDirEntryOverhead
		if need > s.lim.MaxMetadata-memBytes {
			return false, fmt.Errorf("squashfs: directory listing exceeds MaxMetadata: %w", ErrLimit)
		}
		s.evictMetaFor(need)
		memBytes += need
		s.metaReserved += need

		child, err := s.readInode(ent.inodeRef, false)
		if err != nil {
			return false, err
		}
		if squashBasicKind(child.typ) != squashBasicKind(ent.typ) {
			return false, fmt.Errorf("squashfs: directory entry type mismatch for %q: %w", ent.name, ErrFormat)
		}
		if child.mode.IsDir() && squashHasCycle(keyStack, child) {
			return false, fmt.Errorf("squashfs: directory cycle detected at %q: %w", ent.name, ErrFormat)
		}

		var sz int64
		if child.mode.IsRegular() || child.mode&fs.ModeSymlink != 0 {
			sz = int64(child.fileSize)
		}
		entries = append(entries, Entry{
			Name: ent.name,
			Mode: child.mode,
			Size: sz,
		})
		return false, nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

func (s *squashFS) Open(p string) (io.Reader, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ino, _, _, err := s.resolveLocked(p, true, true)
	if err != nil {
		return nil, err
	}
	if !ino.mode.IsRegular() {
		return nil, fmt.Errorf("squashfs: cannot open non-regular file (%v): %w", ino.mode.Type(), ErrUnsupported)
	}
	if ino.fileSize > uint64(s.lim.MaxFileSize) {
		return nil, fmt.Errorf("squashfs: file size %d exceeds MaxFileSize %d: %w", ino.fileSize, s.lim.MaxFileSize, ErrLimit)
	}

	return &squashFileReader{
		fs:         s,
		fileSize:   int64(ino.fileSize),
		blockSize:  int64(s.sb.blockSize),
		blockWords: ino.blockWords,
		curDiskOff: int64(ino.blocksStart),
		fragment:   ino.fragment,
		fragOff:    ino.fragOff,
	}, nil
}

func (s *squashFS) readDataBlock(off, diskSize, expectedLen int64, uncomp bool) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if off < squashSuperSize || off > s.sb.bytesUsed || diskSize > s.sb.bytesUsed-off {
		return nil, fmt.Errorf("squashfs: data block [%d, +%d) out of range: %w", off, diskSize, ErrFormat)
	}
	need := diskSize
	if !uncomp {
		need += expectedLen
	}
	if need > s.lim.MaxMetadata {
		return nil, fmt.Errorf("squashfs: data block buffer (%d bytes) exceeds MaxMetadata (%d): %w", need, s.lim.MaxMetadata, ErrLimit)
	}
	s.evictMetaFor(need)
	raw := make([]byte, int(diskSize))
	if err := s.readExact(off, raw); err != nil {
		return nil, err
	}
	if uncomp {
		if int64(len(raw)) != expectedLen {
			return nil, fmt.Errorf("squashfs: uncompressed data block size %d != %d: %w", len(raw), expectedLen, ErrFormat)
		}
		return raw, nil
	}
	out, err := s.decompress(raw, expectedLen, false)
	if err != nil {
		return nil, err
	}
	if int64(len(out)) != expectedLen {
		return nil, fmt.Errorf("squashfs: decompressed data block size %d != expected %d: %w", len(out), expectedLen, ErrFormat)
	}
	return out, nil
}

func (s *squashFS) readFragmentSlice(fragIdx, fragOff uint32, length int64) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if fragIdx >= s.sb.fragments {
		return nil, fmt.Errorf("squashfs: fragment index %d >= %d: %w", fragIdx, s.sb.fragments, ErrFormat)
	}

	var fragData []byte
	if s.fragCacheValid && s.fragCacheIdx == fragIdx {
		fragData = s.fragCacheData
	} else {
		metaIdx := uint64(fragIdx) / squashFragsPerBlock
		entryIdx := uint64(fragIdx) % squashFragsPerBlock

		ptrOff := s.sb.fragTableStart + int64(metaIdx)*8
		var ptrBuf [8]byte
		if err := s.readExact(ptrOff, ptrBuf[:]); err != nil {
			return nil, err
		}
		metaBlockOffU64 := binary.LittleEndian.Uint64(ptrBuf[:])
		if metaBlockOffU64 < squashSuperSize || metaBlockOffU64 >= uint64(s.sb.bytesUsed) {
			return nil, fmt.Errorf("squashfs: fragment metadata offset %d out of range: %w", metaBlockOffU64, ErrFormat)
		}

		blk, err := s.readMetaBlock(int64(metaBlockOffU64))
		if err != nil {
			return nil, err
		}
		entPos := int(entryIdx) * squashFragEntrySize
		if entPos+squashFragEntrySize > len(blk.data) {
			return nil, fmt.Errorf("squashfs: fragment entry %d overflows metadata block: %w", fragIdx, ErrFormat)
		}
		fragStart := binary.LittleEndian.Uint64(blk.data[entPos : entPos+8])
		fragSizeWord := binary.LittleEndian.Uint32(blk.data[entPos+8 : entPos+12])
		if fragSizeWord&squashDataReservedMask != 0 {
			return nil, fmt.Errorf("squashfs: invalid fragment size word 0x%08x: %w", fragSizeWord, ErrFormat)
		}
		diskSize := int64(fragSizeWord & squashDataSizeMask)
		uncomp := (fragSizeWord & squashDataUncompBit) != 0
		if diskSize == 0 || diskSize > int64(s.sb.blockSize) {
			return nil, fmt.Errorf("squashfs: invalid fragment disk size %d: %w", diskSize, ErrFormat)
		}
		if fragStart < squashSuperSize || fragStart > uint64(s.sb.bytesUsed) || diskSize > s.sb.bytesUsed-int64(fragStart) {
			return nil, fmt.Errorf("squashfs: fragment [%d, +%d) out of range: %w", fragStart, diskSize, ErrFormat)
		}
		need := diskSize
		if !uncomp {
			need += int64(s.sb.blockSize)
		}
		if need > s.lim.MaxMetadata {
			return nil, fmt.Errorf("squashfs: fragment block buffer (%d bytes) exceeds MaxMetadata (%d): %w", need, s.lim.MaxMetadata, ErrLimit)
		}
		s.evictMetaFor(need)

		raw := make([]byte, int(diskSize))
		if err := s.readExact(int64(fragStart), raw); err != nil {
			return nil, err
		}
		if uncomp {
			fragData = raw
		} else {
			fragData, err = s.decompress(raw, int64(s.sb.blockSize), false)
			if err != nil {
				return nil, err
			}
			if len(fragData) == 0 {
				return nil, fmt.Errorf("squashfs: empty fragment block %d: %w", fragIdx, ErrFormat)
			}
			if cap(fragData) > len(fragData) {
				exact := make([]byte, len(fragData))
				copy(exact, fragData)
				fragData = exact
			}
		}

		fragCost := int64(len(fragData)) + squashMetaBlockOverhead
		if fragCost <= s.lim.MaxMetadata/2 {
			s.fragCacheData = nil
			s.fragCacheValid = false
			s.evictMetaFor(fragCost)
			if fragCost <= s.metaAvailLocked() {
				s.fragCacheIdx = fragIdx
				s.fragCacheData = fragData
				s.fragCacheValid = true
			}
		}
	}

	off64 := int64(fragOff)
	if off64 < 0 || off64 > int64(len(fragData)) || length < 0 || length > int64(len(fragData))-off64 {
		return nil, fmt.Errorf("squashfs: fragment slice [%d, +%d) outside block len %d: %w", fragOff, length, len(fragData), ErrFormat)
	}
	return fragData[off64 : off64+length], nil
}

type squashFileReader struct {
	fs         *squashFS
	fileSize   int64
	pos        int64
	blockSize  int64
	blockWords []uint32
	blockIdx   int
	curDiskOff int64
	fragment   uint32
	fragOff    uint32
	curBuf     []byte
	curPos     int
	sparseRem  int64
	fragDone   bool
}

func (r *squashFileReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.pos >= r.fileSize {
		return 0, io.EOF
	}
	for {
		if r.sparseRem > 0 {
			n := int64(len(p))
			if n > r.sparseRem {
				n = r.sparseRem
			}
			if rem := r.fileSize - r.pos; n > rem {
				n = rem
			}
			clear(p[:n])
			r.sparseRem -= n
			r.pos += n
			return int(n), nil
		}
		if r.curPos < len(r.curBuf) {
			avail := r.curBuf[r.curPos:]
			if rem := r.fileSize - r.pos; int64(len(avail)) > rem {
				avail = avail[:rem]
			}
			n := copy(p, avail)
			r.curPos += n
			r.pos += int64(n)
			return n, nil
		}
		if r.blockIdx < len(r.blockWords) {
			w := r.blockWords[r.blockIdx]
			expectedLen := r.blockSize
			if r.fragment == squashInvalidFrag && r.blockIdx == len(r.blockWords)-1 {
				if rem := r.fileSize % r.blockSize; rem != 0 {
					expectedLen = rem
				}
			}
			r.blockIdx++

			diskSize := int64(w & squashDataSizeMask)
			if diskSize == 0 {
				r.sparseRem = expectedLen
				continue
			}
			uncomp := (w & squashDataUncompBit) != 0
			off := r.curDiskOff
			r.curDiskOff += diskSize
			data, err := r.fs.readDataBlock(off, diskSize, expectedLen, uncomp)
			if err != nil {
				return 0, err
			}
			r.curBuf = data
			r.curPos = 0
			continue
		}
		if !r.fragDone && r.fragment != squashInvalidFrag {
			r.fragDone = true
			fragTail := r.fileSize % r.blockSize
			if fragTail > 0 {
				data, err := r.fs.readFragmentSlice(r.fragment, r.fragOff, fragTail)
				if err != nil {
					return 0, err
				}
				r.curBuf = data
				r.curPos = 0
				continue
			}
		}
		return 0, io.EOF
	}
}
