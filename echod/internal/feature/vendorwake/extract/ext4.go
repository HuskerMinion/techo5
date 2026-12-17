package extract

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"sort"
	"strings"
	"sync"
)

const (
	ext4SuperOffset = 1024
	ext4SuperSize   = 1024
	ext4SuperMagic  = 0xEF53
	ext4RootInode   = 2

	ext4MaxBlockLog  = 6 // 1024 << 6 = 64 KiB
	ext4MinInodeSize = 128

	ext4RevOld     = 0
	ext4RevDynamic = 1

	// Incompatible feature flags (s_feature_incompat).
	ext4IncompatCompression = 0x0001
	ext4IncompatFiletype    = 0x0002
	ext4IncompatRecover     = 0x0004
	ext4IncompatJournalDev  = 0x0008
	ext4IncompatMetaBG      = 0x0010
	ext4IncompatExtents     = 0x0040
	ext4Incompat64Bit       = 0x0080
	ext4IncompatMMP         = 0x0100
	ext4IncompatFlexBG      = 0x0200
	ext4IncompatEAInode     = 0x0400
	ext4IncompatDirData     = 0x1000
	ext4IncompatCsumSeed    = 0x2000
	ext4IncompatLargeDir    = 0x4000
	ext4IncompatInlineData  = 0x8000
	ext4IncompatEncrypt     = 0x10000

	ext4SupportedIncompat = ext4IncompatFiletype |
		ext4IncompatRecover |
		ext4IncompatExtents |
		ext4Incompat64Bit |
		ext4IncompatMMP |
		ext4IncompatFlexBG |
		ext4IncompatEAInode |
		ext4IncompatCsumSeed |
		ext4IncompatLargeDir

	// Read-only compatible feature flags (s_feature_ro_compat).
	ext4ROCompatHugeFile = 0x0008

	// Inode flags (i_flags).
	ext4InodeFlagCompr      = 0x00000004
	ext4InodeFlagEncrypt    = 0x00000800
	ext4InodeFlagIndex      = 0x00001000
	ext4InodeFlagHugeFile   = 0x00040000
	ext4InodeFlagExtents    = 0x00080000
	ext4InodeFlagInlineData = 0x10000000

	// POSIX file type and special mode bits in i_mode.
	ext4ModeTypeMask = 0xF000
	ext4ModeIFIFO    = 0x1000
	ext4ModeIFCHR    = 0x2000
	ext4ModeIFDIR    = 0x4000
	ext4ModeIFBLK    = 0x6000
	ext4ModeIFREG    = 0x8000
	ext4ModeIFLNK    = 0xA000
	ext4ModeIFSOCK   = 0xC000
	ext4ModeISUID    = 0x0800
	ext4ModeISGID    = 0x0400
	ext4ModeISVTX    = 0x0200

	// Extent tree constants.
	ext4ExtentMagic      = 0xF30A
	ext4ExtentHeaderSize = 12
	ext4ExtentEntrySize  = 12
	ext4MaxExtentDepth   = 5
	ext4ExtentInitMaxLen = 32768

	// Symlink, directory, and read caps.
	ext4FastSymlinkMax = 60
	ext4MaxSymlinkSize = 4096
	ext4MaxNameLen     = 255
	ext4MaxReadChunk   = 16 << 20
	ext4MaxDirScanCap  = 64 << 20

	// Per-entry overhead estimates for metadata accounting.
	ext4CacheEntryOverhead = 160
	ext4DirEntryOverhead   = 96
)

type ext4FS struct {
	readMu sync.Mutex
	cr     CountingReaderAt
	size   int64
	lim    Limits

	rev             uint32
	blockSize       uint32
	blocksCount     uint64
	blocksPerGroup  uint32
	inodesCount     uint32
	inodesPerGroup  uint32
	inodeSize       uint32
	descSize        uint32
	firstDataBlock  uint32
	featureIncompat uint32
	featureROCompat uint32

	inodeTables []uint64
	metaBase    int64
	cache       ext4MetaCache
}

type ext4ExtentSummary struct {
	valid      bool
	entries    uint16
	depth      uint16
	firstBlock uint64
	lastEnd    uint64
}

type ext4CachedBlock struct {
	data   []byte
	extent ext4ExtentSummary
}

type ext4MetaCache struct {
	mu       sync.Mutex
	maxItems int
	maxBytes int64
	itemCost int64
	reserved int64
	entries  map[uint64]ext4CachedBlock
	order    []uint64
	head     int
}

func (c *ext4MetaCache) availLocked() int64 {
	avail := c.maxBytes - c.reserved
	if avail <= 0 {
		return 0
	}
	used := int64(len(c.entries)) * c.itemCost
	if used >= avail {
		return 0
	}
	return avail - used
}

func (c *ext4MetaCache) evictLocked(extra int64, needSlot bool) {
	itemLimit := c.maxItems
	if needSlot && itemLimit > 0 {
		itemLimit--
	}
	for c.head < len(c.order) && (len(c.entries) > itemLimit || extra > c.availLocked()) {
		k := c.order[c.head]
		c.head++
		delete(c.entries, k)
	}
	if c.head == len(c.order) {
		c.order = nil
		c.head = 0
		if len(c.entries) == 0 {
			c.entries = nil
		}
	} else if c.head > 64 && c.head*2 >= len(c.order) {
		n := copy(c.order, c.order[c.head:])
		c.order = c.order[:n]
		c.head = 0
	}
}

func (c *ext4MetaCache) get(blk uint64) (ext4CachedBlock, bool) {
	if c.maxItems <= 0 {
		return ext4CachedBlock{}, false
	}
	c.mu.Lock()
	b, ok := c.entries[blk]
	c.mu.Unlock()
	return b, ok
}

func (c *ext4MetaCache) put(blk uint64, data []byte) {
	if c.maxItems <= 0 {
		return
	}
	c.mu.Lock()
	if _, exists := c.entries[blk]; !exists {
		c.evictLocked(c.itemCost, true)
		if len(c.entries) < c.maxItems && c.itemCost <= c.availLocked() {
			if c.entries == nil {
				c.entries = make(map[uint64]ext4CachedBlock)
			}
			c.entries[blk] = ext4CachedBlock{data: data}
			c.order = append(c.order, blk)
		}
	}
	c.mu.Unlock()
}

func (c *ext4MetaCache) setExtentSummary(blk uint64, sum ext4ExtentSummary) {
	if c.maxItems <= 0 {
		return
	}
	c.mu.Lock()
	if ent, exists := c.entries[blk]; exists {
		ent.extent = sum
		c.entries[blk] = ent
	}
	c.mu.Unlock()
}

func (c *ext4MetaCache) reserve(delta int64) {
	if delta == 0 {
		return
	}
	c.mu.Lock()
	c.reserved += delta
	if c.reserved < 0 {
		c.reserved = 0
	}
	if delta > 0 {
		c.evictLocked(0, false)
	}
	c.mu.Unlock()
}

func (c *ext4MetaCache) bytesUsed() int64 {
	c.mu.Lock()
	n := int64(len(c.entries))*c.itemCost + c.reserved
	c.mu.Unlock()
	return n
}

func (f *ext4FS) metaBytesUsed() int64 {
	return f.metaBase + f.cache.bytesUsed()
}

type ext4Inode struct {
	mode    fs.FileMode
	size    int64
	blocks  uint64
	flags   uint32
	fileACL uint64
	iBlock  [60]byte
}

func (i ext4Inode) isDir() bool     { return i.mode.IsDir() }
func (i ext4Inode) isRegular() bool { return i.mode.IsRegular() }
func (i ext4Inode) isSymlink() bool { return i.mode&fs.ModeSymlink != 0 }

type ext4SuperInfo struct {
	rev             uint32
	blockSize       uint32
	blocksCount     uint64
	blocksPerGroup  uint32
	inodesCount     uint32
	inodesPerGroup  uint32
	inodeSize       uint32
	descSize        uint32
	firstDataBlock  uint32
	featureIncompat uint32
	featureROCompat uint32
	numGroups       uint64
	gdtOffset       int64
	gdtBytes        int64
	metaBase        int64
}

func parseExt4SuperblockHeader(sb []byte, size int64, lim Limits) (ext4SuperInfo, error) {
	if len(sb) < ext4SuperSize {
		return ext4SuperInfo{}, fmt.Errorf("%w: truncated ext4 superblock", ErrFormat)
	}
	magic := binary.LittleEndian.Uint16(sb[0x38:0x3A])
	if magic != ext4SuperMagic {
		return ext4SuperInfo{}, fmt.Errorf("%w: bad ext4 superblock magic 0x%04x", ErrFormat, magic)
	}

	var info ext4SuperInfo
	info.rev = binary.LittleEndian.Uint32(sb[0x4C:0x50])
	if info.rev > ext4RevDynamic {
		return ext4SuperInfo{}, fmt.Errorf("%w: unsupported ext4 revision %d", ErrUnsupported, info.rev)
	}

	logBlockSize := binary.LittleEndian.Uint32(sb[0x18:0x1C])
	if logBlockSize > ext4MaxBlockLog {
		return ext4SuperInfo{}, fmt.Errorf("%w: invalid s_log_block_size %d", ErrFormat, logBlockSize)
	}
	info.blockSize = uint32(1024) << logBlockSize

	info.firstDataBlock = binary.LittleEndian.Uint32(sb[0x14:0x18])
	if (info.blockSize == 1024 && info.firstDataBlock != 1) || (info.blockSize > 1024 && info.firstDataBlock != 0) {
		return ext4SuperInfo{}, fmt.Errorf("%w: unexpected s_first_data_block %d for block size %d", ErrFormat, info.firstDataBlock, info.blockSize)
	}

	if info.rev == ext4RevOld {
		info.inodeSize = ext4MinInodeSize
	} else {
		info.inodeSize = uint32(binary.LittleEndian.Uint16(sb[0x58:0x5A]))
		info.featureIncompat = binary.LittleEndian.Uint32(sb[0x60:0x64])
		info.featureROCompat = binary.LittleEndian.Uint32(sb[0x64:0x68])
	}

	if err := checkExt4Incompat(info.featureIncompat); err != nil {
		return ext4SuperInfo{}, err
	}

	if info.inodeSize < ext4MinInodeSize || info.inodeSize > info.blockSize || info.inodeSize&(info.inodeSize-1) != 0 {
		return ext4SuperInfo{}, fmt.Errorf("%w: invalid s_inode_size %d for block size %d", ErrFormat, info.inodeSize, info.blockSize)
	}

	info.descSize = 32
	if info.featureIncompat&ext4Incompat64Bit != 0 {
		info.descSize = uint32(binary.LittleEndian.Uint16(sb[0xFE:0x100]))
		if info.descSize < 64 || info.descSize > info.blockSize || info.descSize&(info.descSize-1) != 0 {
			return ext4SuperInfo{}, fmt.Errorf("%w: invalid 64-bit s_desc_size %d", ErrFormat, info.descSize)
		}
	}

	blocksLo := uint64(binary.LittleEndian.Uint32(sb[0x04:0x08]))
	blocksHi := uint64(0)
	if info.featureIncompat&ext4Incompat64Bit != 0 {
		blocksHi = uint64(binary.LittleEndian.Uint32(sb[0x150:0x154]))
	}
	info.blocksCount = blocksLo | (blocksHi << 32)
	if info.blocksCount <= uint64(info.firstDataBlock) {
		return ext4SuperInfo{}, fmt.Errorf("%w: invalid s_blocks_count %d", ErrFormat, info.blocksCount)
	}
	if info.blocksCount > uint64(size)/uint64(info.blockSize) {
		return ext4SuperInfo{}, fmt.Errorf("%w: filesystem size (%d blocks of %d) exceeds image size %d", ErrFormat, info.blocksCount, info.blockSize, size)
	}

	info.blocksPerGroup = binary.LittleEndian.Uint32(sb[0x20:0x24])
	if info.blocksPerGroup == 0 {
		return ext4SuperInfo{}, fmt.Errorf("%w: zero s_blocks_per_group", ErrFormat)
	}
	info.inodesCount = binary.LittleEndian.Uint32(sb[0x00:0x04])
	info.inodesPerGroup = binary.LittleEndian.Uint32(sb[0x28:0x2C])
	if info.inodesCount < ext4RootInode || info.inodesPerGroup == 0 {
		return ext4SuperInfo{}, fmt.Errorf("%w: invalid inode counts (%d total, %d per group)", ErrFormat, info.inodesCount, info.inodesPerGroup)
	}

	usableBlocks := info.blocksCount - uint64(info.firstDataBlock)
	numGroups := (usableBlocks-1)/uint64(info.blocksPerGroup) + 1
	info.numGroups = numGroups

	// Group descriptor table immediately follows the superblock block.
	gdtOffset := int64(info.firstDataBlock+1) * int64(info.blockSize)
	if gdtOffset >= size {
		return ext4SuperInfo{}, fmt.Errorf("%w: group descriptor table offset %d out of bounds", ErrFormat, gdtOffset)
	}
	if numGroups > uint64(size-gdtOffset)/uint64(info.descSize) {
		return ext4SuperInfo{}, fmt.Errorf("%w: group descriptor table exceeds image size", ErrFormat)
	}
	info.gdtOffset = gdtOffset
	info.gdtBytes = int64(numGroups * uint64(info.descSize))

	// Check metadata budget before allocating the group inode table index and working buffer.
	if numGroups > uint64(math.MaxInt/8) {
		return ext4SuperInfo{}, fmt.Errorf("%w: group count %d exceeds limit", ErrLimit, numGroups)
	}
	itableMem := int64(numGroups * 8)
	metaBase := int64(ext4SuperSize)
	if metaBase > lim.MaxMetadata-itableMem {
		return ext4SuperInfo{}, fmt.Errorf("%w: group metadata exceeds MaxMetadata (%d)", ErrLimit, lim.MaxMetadata)
	}
	metaBase += itableMem
	if int64(info.blockSize) > lim.MaxMetadata-metaBase {
		return ext4SuperInfo{}, fmt.Errorf("%w: block buffer (%d) exceeds remaining MaxMetadata", ErrLimit, info.blockSize)
	}
	info.metaBase = metaBase

	return info, nil
}

// OpenExt4 opens a read-only ext2, ext3, or ext4 filesystem image from r with total byte length size.
// All parsing, allocation, and reads are bounded by lim.
func OpenExt4(r io.ReaderAt, size int64, lim Limits) (FS, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil reader", ErrFormat)
	}
	if size < ext4SuperOffset+ext4SuperSize {
		return nil, fmt.Errorf("%w: image too small (%d bytes)", ErrFormat, size)
	}
	if lim.MaxFileSize < 0 || lim.MaxDirEntries < 0 || lim.MaxDepth < 0 ||
		lim.MaxSymlinks < 0 || lim.MaxMetadata < 0 || lim.MaxReadBytes < 0 {
		return nil, fmt.Errorf("%w: negative limit", ErrLimit)
	}
	if lim == (Limits{}) {
		lim = DefaultLimits() // as the other readers take an empty Limits
	}
	if lim.MaxMetadata < ext4SuperSize {
		return nil, fmt.Errorf("%w: MaxMetadata %d smaller than superblock", ErrLimit, lim.MaxMetadata)
	}

	f := &ext4FS{
		cr:   CountingReaderAt{R: r, Max: lim.MaxReadBytes},
		size: size,
		lim:  lim,
	}

	var sb [ext4SuperSize]byte
	if err := f.readFullAt(sb[:], ext4SuperOffset); err != nil {
		return nil, err
	}

	info, err := parseExt4SuperblockHeader(sb[:], size, lim)
	if err != nil {
		return nil, err
	}
	f.rev = info.rev
	f.blockSize = info.blockSize
	f.blocksCount = info.blocksCount
	f.blocksPerGroup = info.blocksPerGroup
	f.inodesCount = info.inodesCount
	f.inodesPerGroup = info.inodesPerGroup
	f.inodeSize = info.inodeSize
	f.descSize = info.descSize
	f.firstDataBlock = info.firstDataBlock
	f.featureIncompat = info.featureIncompat
	f.featureROCompat = info.featureROCompat
	f.metaBase = info.metaBase
	numGroups := info.numGroups
	gdtOffset := info.gdtOffset

	availCache := lim.MaxMetadata - f.metaBase - int64(f.blockSize)
	itemCost := int64(f.blockSize) + ext4CacheEntryOverhead
	maxCacheItems64 := availCache / itemCost
	if maxCacheItems64 > 1<<20 {
		maxCacheItems64 = 1 << 20
	}
	f.cache = ext4MetaCache{
		maxItems: int(maxCacheItems64),
		maxBytes: availCache,
		itemCost: itemCost,
	}

	// Parse group descriptors in block-sized chunks to stay within MaxMetadata.
	f.inodeTables = make([]uint64, numGroups)
	gdtBuf := make([]byte, f.blockSize)
	descsPerBuf := uint64(f.blockSize) / uint64(f.descSize)
	for g := uint64(0); g < numGroups; {
		chunk := numGroups - g
		if chunk > descsPerBuf {
			chunk = descsPerBuf
		}
		chunkBytes := int(chunk * uint64(f.descSize))
		off := gdtOffset + int64(g*uint64(f.descSize))
		if err := f.readFullAt(gdtBuf[:chunkBytes], off); err != nil {
			return nil, err
		}
		for i := uint64(0); i < chunk; i++ {
			d := gdtBuf[i*uint64(f.descSize) : (i+1)*uint64(f.descSize)]
			lo := uint64(binary.LittleEndian.Uint32(d[0x08:0x0C]))
			hi := uint64(0)
			if f.descSize >= 64 {
				hi = uint64(binary.LittleEndian.Uint32(d[0x28:0x2C]))
			}
			f.inodeTables[g+i] = lo | (hi << 32)
		}
		g += chunk
	}

	// Verify the root inode exists and is a directory.
	rootIno, err := f.readInode(ext4RootInode)
	if err != nil {
		return nil, err
	}
	if !rootIno.isDir() {
		return nil, fmt.Errorf("%w: root inode is not a directory", ErrFormat)
	}

	return f, nil
}

func checkExt4Incompat(incompat uint32) error {
	if incompat&ext4IncompatInlineData != 0 {
		return fmt.Errorf("%w: ext4 inline_data", ErrUnsupported)
	}
	if incompat&ext4IncompatEncrypt != 0 {
		return fmt.Errorf("%w: ext4 encryption", ErrUnsupported)
	}
	if incompat&ext4IncompatMetaBG != 0 {
		return fmt.Errorf("%w: ext4 meta_bg", ErrUnsupported)
	}
	if incompat&ext4IncompatCompression != 0 {
		return fmt.Errorf("%w: ext4 compression", ErrUnsupported)
	}
	if incompat&ext4IncompatJournalDev != 0 {
		return fmt.Errorf("%w: ext4 external journal device", ErrUnsupported)
	}
	if incompat&ext4IncompatDirData != 0 {
		return fmt.Errorf("%w: ext4 dirdata", ErrUnsupported)
	}
	if rem := incompat &^ ext4SupportedIncompat; rem != 0 {
		return fmt.Errorf("%w: unsupported ext4 incompat features 0x%x", ErrUnsupported, rem)
	}
	return nil
}

func (f *ext4FS) blockByteOffset(blockNum uint64, extraOff, length int64) (int64, error) {
	if blockNum >= f.blocksCount {
		return 0, fmt.Errorf("%w: block %d out of range (%d)", ErrFormat, blockNum, f.blocksCount)
	}
	if extraOff < 0 || length < 0 {
		return 0, fmt.Errorf("%w: negative offset or length", ErrFormat)
	}
	if blockNum > uint64(math.MaxInt64)/uint64(f.blockSize) {
		return 0, fmt.Errorf("%w: block offset overflow", ErrFormat)
	}
	base := int64(blockNum * uint64(f.blockSize))
	if extraOff > f.size-base {
		return 0, fmt.Errorf("%w: block offset out of image bounds", ErrFormat)
	}
	off := base + extraOff
	if length > f.size-off {
		return 0, fmt.Errorf("%w: read length out of image bounds", ErrFormat)
	}
	return off, nil
}

func (f *ext4FS) readFullAt(p []byte, off int64) error {
	if len(p) == 0 {
		return nil
	}
	if off < 0 || int64(len(p)) > f.size-off {
		return fmt.Errorf("%w: read of %d bytes at offset %d exceeds image size %d", ErrFormat, len(p), off, f.size)
	}
	f.readMu.Lock()
	if f.cr.Read > f.cr.Max-int64(len(p)) {
		f.readMu.Unlock()
		return ErrLimit
	}
	n, err := f.cr.ReadAt(p, off)
	f.readMu.Unlock()
	if n == len(p) && (err == nil || errors.Is(err, io.EOF)) {
		return nil
	}
	if err == nil {
		return fmt.Errorf("%w: short read at offset %d (%d of %d bytes)", ErrFormat, off, n, len(p))
	}
	if errors.Is(err, ErrLimit) {
		return err
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%w: unexpected EOF at offset %d", ErrFormat, off)
	}
	return err
}

func (f *ext4FS) readMetaBlock(blockNum uint64) ([]byte, error) {
	if blockNum == 0 || blockNum >= f.blocksCount {
		return nil, fmt.Errorf("%w: metadata block %d out of range", ErrFormat, blockNum)
	}
	if cached, ok := f.cache.get(blockNum); ok {
		return cached.data, nil
	}
	off, err := f.blockByteOffset(blockNum, 0, int64(f.blockSize))
	if err != nil {
		return nil, err
	}
	buf := make([]byte, f.blockSize)
	if err := f.readFullAt(buf, off); err != nil {
		return nil, err
	}
	f.cache.put(blockNum, buf)
	return buf, nil
}

func (f *ext4FS) readInode(inoNum uint32) (ext4Inode, error) {
	if inoNum == 0 || inoNum > f.inodesCount {
		return ext4Inode{}, fmt.Errorf("%w: inode %d out of range", ErrFormat, inoNum)
	}
	idx := uint64(inoNum - 1)
	group := idx / uint64(f.inodesPerGroup)
	localIdx := idx % uint64(f.inodesPerGroup)
	if group >= uint64(len(f.inodeTables)) {
		return ext4Inode{}, fmt.Errorf("%w: inode %d group %d out of range", ErrFormat, inoNum, group)
	}
	itableBlock := f.inodeTables[group]
	if itableBlock == 0 || itableBlock >= f.blocksCount {
		return ext4Inode{}, fmt.Errorf("%w: group %d inode table block %d invalid", ErrFormat, group, itableBlock)
	}

	relOff := localIdx * uint64(f.inodeSize)
	blkDelta := relOff / uint64(f.blockSize)
	offInBlk := relOff % uint64(f.blockSize)
	if blkDelta >= f.blocksCount-itableBlock {
		return ext4Inode{}, fmt.Errorf("%w: inode %d table block out of range", ErrFormat, inoNum)
	}
	blk, err := f.readMetaBlock(itableBlock + blkDelta)
	if err != nil {
		return ext4Inode{}, err
	}
	if offInBlk+ext4MinInodeSize > uint64(len(blk)) {
		return ext4Inode{}, fmt.Errorf("%w: inode %d crosses block boundary", ErrFormat, inoNum)
	}
	raw := blk[offInBlk : offInBlk+ext4MinInodeSize]

	flags := binary.LittleEndian.Uint32(raw[0x20:0x24])
	if flags&ext4InodeFlagInlineData != 0 {
		return ext4Inode{}, fmt.Errorf("%w: inode %d uses inline_data", ErrUnsupported, inoNum)
	}
	if flags&ext4InodeFlagEncrypt != 0 {
		return ext4Inode{}, fmt.Errorf("%w: inode %d is encrypted", ErrUnsupported, inoNum)
	}
	if flags&ext4InodeFlagCompr != 0 {
		return ext4Inode{}, fmt.Errorf("%w: inode %d is compressed", ErrUnsupported, inoNum)
	}

	rawMode := binary.LittleEndian.Uint16(raw[0x00:0x02])
	mode, ok := ext4ModeToFS(rawMode)
	if !ok {
		return ext4Inode{}, fmt.Errorf("%w: inode %d has invalid mode 0x%04x", ErrFormat, inoNum, rawMode)
	}

	rawType := rawMode & ext4ModeTypeMask
	sizeLo := uint64(binary.LittleEndian.Uint32(raw[0x04:0x08]))
	sizeHi := uint64(0)
	if f.rev >= ext4RevDynamic {
		if rawType == ext4ModeIFREG || (rawType == ext4ModeIFDIR && f.featureIncompat&ext4IncompatLargeDir != 0) {
			sizeHi = uint64(binary.LittleEndian.Uint32(raw[0x6C:0x70]))
		}
	}
	rawSize := sizeLo | (sizeHi << 32)
	if rawSize > math.MaxInt64 {
		return ext4Inode{}, fmt.Errorf("%w: inode %d size overflows int64", ErrFormat, inoNum)
	}

	blocks := uint64(binary.LittleEndian.Uint32(raw[0x1C:0x20]))
	if f.featureROCompat&ext4ROCompatHugeFile != 0 {
		blocks |= uint64(binary.LittleEndian.Uint16(raw[0x74:0x76])) << 32
	}

	fileACL := uint64(binary.LittleEndian.Uint32(raw[0x68:0x6C]))
	if f.rev >= ext4RevDynamic {
		fileACL |= uint64(binary.LittleEndian.Uint16(raw[0x76:0x78])) << 32
	}

	ino := ext4Inode{
		mode:    mode,
		size:    int64(rawSize),
		blocks:  blocks,
		flags:   flags,
		fileACL: fileACL,
	}
	copy(ino.iBlock[:], raw[0x28:0x64])
	return ino, nil
}

func ext4ModeToFS(raw uint16) (fs.FileMode, bool) {
	perm := fs.FileMode(raw & 0x01FF)
	if raw&ext4ModeISUID != 0 {
		perm |= fs.ModeSetuid
	}
	if raw&ext4ModeISGID != 0 {
		perm |= fs.ModeSetgid
	}
	if raw&ext4ModeISVTX != 0 {
		perm |= fs.ModeSticky
	}
	switch raw & ext4ModeTypeMask {
	case ext4ModeIFREG:
		return perm, true
	case ext4ModeIFDIR:
		return perm | fs.ModeDir, true
	case ext4ModeIFLNK:
		return perm | fs.ModeSymlink, true
	case ext4ModeIFIFO:
		return perm | fs.ModeNamedPipe, true
	case ext4ModeIFCHR:
		return perm | fs.ModeDevice | fs.ModeCharDevice, true
	case ext4ModeIFBLK:
		return perm | fs.ModeDevice, true
	case ext4ModeIFSOCK:
		return perm | fs.ModeSocket, true
	default:
		return 0, false
	}
}

func (f *ext4FS) mapBlocks(ino ext4Inode, logicalBlock uint64) (physBlock uint64, runBlocks uint64, isHole bool, err error) {
	if ino.flags&ext4InodeFlagExtents != 0 {
		return f.mapExtent(ino, logicalBlock)
	}
	return f.mapIndirect(ino, logicalBlock)
}

func validateExtentNode(buf []byte, blocksCount uint64) (ext4ExtentSummary, error) {
	if len(buf) < ext4ExtentHeaderSize {
		return ext4ExtentSummary{}, fmt.Errorf("%w: truncated extent header", ErrFormat)
	}
	magic := binary.LittleEndian.Uint16(buf[0:2])
	entries := binary.LittleEndian.Uint16(buf[2:4])
	ehMax := binary.LittleEndian.Uint16(buf[4:6])
	depth := binary.LittleEndian.Uint16(buf[6:8])

	if magic != ext4ExtentMagic {
		return ext4ExtentSummary{}, fmt.Errorf("%w: bad extent magic 0x%04x", ErrFormat, magic)
	}
	if depth > ext4MaxExtentDepth {
		return ext4ExtentSummary{}, fmt.Errorf("%w: extent depth %d exceeds %d", ErrFormat, depth, ext4MaxExtentDepth)
	}
	maxFit := (len(buf) - ext4ExtentHeaderSize) / ext4ExtentEntrySize
	if int(ehMax) > maxFit {
		return ext4ExtentSummary{}, fmt.Errorf("%w: extent eh_max %d exceeds buffer capacity %d", ErrFormat, ehMax, maxFit)
	}
	if entries > ehMax {
		return ext4ExtentSummary{}, fmt.Errorf("%w: extent eh_entries %d exceeds eh_max %d", ErrFormat, entries, ehMax)
	}

	sum := ext4ExtentSummary{
		valid:   true,
		entries: entries,
		depth:   depth,
	}
	if entries == 0 {
		return sum, nil
	}

	if depth == 0 {
		var prevEnd uint64
		for i := 0; i < int(entries); i++ {
			off := ext4ExtentHeaderSize + i*ext4ExtentEntrySize
			eeBlock := uint64(binary.LittleEndian.Uint32(buf[off : off+4]))
			eeLenRaw := binary.LittleEndian.Uint16(buf[off+4 : off+6])
			eeStartHi := uint64(binary.LittleEndian.Uint16(buf[off+6 : off+8]))
			eeStartLo := uint64(binary.LittleEndian.Uint32(buf[off+8 : off+12]))

			if eeLenRaw == 0 {
				return ext4ExtentSummary{}, fmt.Errorf("%w: zero-length extent", ErrFormat)
			}
			unwritten := eeLenRaw > ext4ExtentInitMaxLen
			eeLen := uint64(eeLenRaw)
			if unwritten {
				eeLen -= ext4ExtentInitMaxLen
			}
			eeEnd := eeBlock + eeLen

			if i == 0 {
				sum.firstBlock = eeBlock
			} else if eeBlock < prevEnd {
				return ext4ExtentSummary{}, fmt.Errorf("%w: overlapping or unsorted extents", ErrFormat)
			}
			if !unwritten {
				startBlock := eeStartLo | (eeStartHi << 32)
				if startBlock == 0 || startBlock >= blocksCount || eeLen > blocksCount-startBlock {
					return ext4ExtentSummary{}, fmt.Errorf("%w: extent physical range [%d,+%d) out of bounds", ErrFormat, startBlock, eeLen)
				}
			}
			prevEnd = eeEnd
		}
		sum.lastEnd = prevEnd
		return sum, nil
	}

	var prevEiBlock uint64
	for i := 0; i < int(entries); i++ {
		off := ext4ExtentHeaderSize + i*ext4ExtentEntrySize
		eiBlock := uint64(binary.LittleEndian.Uint32(buf[off : off+4]))
		eiLeafLo := uint64(binary.LittleEndian.Uint32(buf[off+4 : off+8]))
		eiLeafHi := uint64(binary.LittleEndian.Uint16(buf[off+8 : off+10]))
		childBlock := eiLeafLo | (eiLeafHi << 32)

		if i == 0 {
			sum.firstBlock = eiBlock
		} else if eiBlock <= prevEiBlock {
			return ext4ExtentSummary{}, fmt.Errorf("%w: unsorted extent index entries", ErrFormat)
		}
		if childBlock == 0 || childBlock >= blocksCount {
			return ext4ExtentSummary{}, fmt.Errorf("%w: extent child block %d out of range", ErrFormat, childBlock)
		}
		prevEiBlock = eiBlock
	}
	sum.lastEnd = prevEiBlock
	return sum, nil
}

func (f *ext4FS) readExtentBlock(blockNum uint64) ([]byte, ext4ExtentSummary, error) {
	if cached, ok := f.cache.get(blockNum); ok && cached.extent.valid {
		return cached.data, cached.extent, nil
	}
	buf, err := f.readMetaBlock(blockNum)
	if err != nil {
		return nil, ext4ExtentSummary{}, err
	}
	sum, err := validateExtentNode(buf, f.blocksCount)
	if err != nil {
		return nil, ext4ExtentSummary{}, err
	}
	f.cache.setExtentSummary(blockNum, sum)
	return buf, sum, nil
}

func (f *ext4FS) mapExtent(ino ext4Inode, logicalBlock uint64) (uint64, uint64, bool, error) {
	if logicalBlock > math.MaxUint32 {
		return 0, 1, true, nil
	}

	buf := ino.iBlock[:]
	sum, err := validateExtentNode(buf, f.blocksCount)
	if err != nil {
		return 0, 0, false, err
	}
	expectedDepth := -1
	var minBlock uint64
	hasMax := false
	var maxBlock uint64

	for {
		if expectedDepth >= 0 && int(sum.depth) != expectedDepth {
			return 0, 0, false, fmt.Errorf("%w: extent depth %d does not match expected %d", ErrFormat, sum.depth, expectedDepth)
		}
		if sum.entries == 0 {
			if hasMax && logicalBlock < maxBlock {
				return 0, maxBlock - logicalBlock, true, nil
			}
			return 0, 1, true, nil
		}

		n := int(sum.entries)
		if sum.depth == 0 {
			if sum.firstBlock < minBlock {
				return 0, 0, false, fmt.Errorf("%w: extent block %d before subtree start %d", ErrFormat, sum.firstBlock, minBlock)
			}
			if hasMax && sum.lastEnd > maxBlock {
				return 0, 0, false, fmt.Errorf("%w: extent end %d exceeds subtree limit %d", ErrFormat, sum.lastEnd, maxBlock)
			}

			idx := sort.Search(n, func(i int) bool {
				off := ext4ExtentHeaderSize + i*ext4ExtentEntrySize
				eeBlock := uint64(binary.LittleEndian.Uint32(buf[off : off+4]))
				return eeBlock > logicalBlock
			})
			if idx > 0 {
				off := ext4ExtentHeaderSize + (idx-1)*ext4ExtentEntrySize
				eeBlock := uint64(binary.LittleEndian.Uint32(buf[off : off+4]))
				eeLenRaw := binary.LittleEndian.Uint16(buf[off+4 : off+6])
				eeStartHi := uint64(binary.LittleEndian.Uint16(buf[off+6 : off+8]))
				eeStartLo := uint64(binary.LittleEndian.Uint32(buf[off+8 : off+12]))
				unwritten := eeLenRaw > ext4ExtentInitMaxLen
				eeLen := uint64(eeLenRaw)
				if unwritten {
					eeLen -= ext4ExtentInitMaxLen
				}
				eeEnd := eeBlock + eeLen
				if logicalBlock < eeEnd {
					delta := logicalBlock - eeBlock
					resRun := eeLen - delta
					if unwritten {
						return 0, resRun, true, nil
					}
					startBlock := eeStartLo | (eeStartHi << 32)
					return startBlock + delta, resRun, false, nil
				}
			}
			if idx < n {
				off := ext4ExtentHeaderSize + idx*ext4ExtentEntrySize
				nextBlock := uint64(binary.LittleEndian.Uint32(buf[off : off+4]))
				return 0, nextBlock - logicalBlock, true, nil
			}
			if hasMax && logicalBlock < maxBlock {
				return 0, maxBlock - logicalBlock, true, nil
			}
			return 0, 1, true, nil
		}

		// Internal index node (depth > 0).
		if sum.firstBlock < minBlock {
			return 0, 0, false, fmt.Errorf("%w: extent index %d before subtree start %d", ErrFormat, sum.firstBlock, minBlock)
		}
		if hasMax && sum.lastEnd >= maxBlock {
			return 0, 0, false, fmt.Errorf("%w: extent index %d exceeds subtree limit %d", ErrFormat, sum.lastEnd, maxBlock)
		}

		idx := sort.Search(n, func(i int) bool {
			off := ext4ExtentHeaderSize + i*ext4ExtentEntrySize
			eiBlock := uint64(binary.LittleEndian.Uint32(buf[off : off+4]))
			return eiBlock > logicalBlock
		})
		if idx == 0 {
			return 0, sum.firstBlock - logicalBlock, true, nil
		}

		chosenOff := ext4ExtentHeaderSize + (idx-1)*ext4ExtentEntrySize
		chosenMin := uint64(binary.LittleEndian.Uint32(buf[chosenOff : chosenOff+4]))
		eiLeafLo := uint64(binary.LittleEndian.Uint32(buf[chosenOff+4 : chosenOff+8]))
		eiLeafHi := uint64(binary.LittleEndian.Uint16(buf[chosenOff+8 : chosenOff+10]))
		chosenBlock := eiLeafLo | (eiLeafHi << 32)

		childHasMax := hasMax
		childMax := maxBlock
		if idx < n {
			nextOff := ext4ExtentHeaderSize + idx*ext4ExtentEntrySize
			childHasMax = true
			childMax = uint64(binary.LittleEndian.Uint32(buf[nextOff : nextOff+4]))
		}

		nextDepth := int(sum.depth) - 1
		childBuf, childSum, err := f.readExtentBlock(chosenBlock)
		if err != nil {
			return 0, 0, false, err
		}
		buf = childBuf
		sum = childSum
		expectedDepth = nextDepth
		minBlock = chosenMin
		hasMax = childHasMax
		maxBlock = childMax
	}
}

func (f *ext4FS) mapIndirect(ino ext4Inode, logicalBlock uint64) (uint64, uint64, bool, error) {
	lb := logicalBlock
	if lb < 12 {
		p := uint64(binary.LittleEndian.Uint32(ino.iBlock[lb*4 : lb*4+4]))
		if p == 0 {
			return 0, 1, true, nil
		}
		if p >= f.blocksCount {
			return 0, 0, false, fmt.Errorf("%w: direct block %d out of range", ErrFormat, p)
		}
		return p, 1, false, nil
	}
	lb -= 12

	p1 := uint64(f.blockSize) / 4
	if lb < p1 {
		ind := uint64(binary.LittleEndian.Uint32(ino.iBlock[12*4 : 13*4]))
		if ind == 0 {
			return 0, p1 - lb, true, nil
		}
		return f.readIndirectEntry(ind, lb)
	}
	lb -= p1

	p2 := p1 * p1
	if lb < p2 {
		dind := uint64(binary.LittleEndian.Uint32(ino.iBlock[13*4 : 14*4]))
		if dind == 0 {
			return 0, p2 - lb, true, nil
		}
		i1 := lb / p1
		i0 := lb % p1
		ind, _, isHole, err := f.readIndirectEntry(dind, i1)
		if err != nil {
			return 0, 0, false, err
		}
		if isHole {
			return 0, p1 - i0, true, nil
		}
		return f.readIndirectEntry(ind, i0)
	}
	lb -= p2

	p3 := p2 * p1
	if lb < p3 {
		tind := uint64(binary.LittleEndian.Uint32(ino.iBlock[14*4 : 15*4]))
		if tind == 0 {
			return 0, p3 - lb, true, nil
		}
		i2 := lb / p2
		rem := lb % p2
		i1 := rem / p1
		i0 := rem % p1
		dind, _, isHole, err := f.readIndirectEntry(tind, i2)
		if err != nil {
			return 0, 0, false, err
		}
		if isHole {
			return 0, p2 - rem, true, nil
		}
		ind, _, isHole, err := f.readIndirectEntry(dind, i1)
		if err != nil {
			return 0, 0, false, err
		}
		if isHole {
			return 0, p1 - i0, true, nil
		}
		return f.readIndirectEntry(ind, i0)
	}

	return 0, 0, false, fmt.Errorf("%w: logical block %d exceeds indirect map range", ErrFormat, logicalBlock)
}

func (f *ext4FS) readIndirectEntry(indBlock, idx uint64) (uint64, uint64, bool, error) {
	blk, err := f.readMetaBlock(indBlock)
	if err != nil {
		return 0, 0, false, err
	}
	off := idx * 4
	if off+4 > uint64(len(blk)) {
		return 0, 0, false, fmt.Errorf("%w: indirect index %d out of block range", ErrFormat, idx)
	}
	p := uint64(binary.LittleEndian.Uint32(blk[off : off+4]))
	if p == 0 {
		return 0, 1, true, nil
	}
	if p >= f.blocksCount {
		return 0, 0, false, fmt.Errorf("%w: indirect target block %d out of range", ErrFormat, p)
	}
	return p, 1, false, nil
}

func (f *ext4FS) isFastSymlink(ino ext4Inode) bool {
	if ino.size < 0 || ino.size > ext4FastSymlinkMax {
		return false
	}
	eaBlocks := uint64(0)
	if ino.fileACL != 0 {
		if ino.flags&ext4InodeFlagHugeFile != 0 {
			eaBlocks = 1
		} else {
			eaBlocks = uint64(f.blockSize) / 512
		}
	}
	return ino.blocks == 0 || ino.blocks == eaBlocks
}

func (f *ext4FS) readSymlinkTarget(ino ext4Inode) (string, error) {
	if !ino.isSymlink() {
		return "", fmt.Errorf("%w: inode is not a symlink", ErrFormat)
	}
	if ino.size <= 0 {
		return "", fmt.Errorf("%w: empty symlink target", ErrFormat)
	}
	if ino.size > ext4MaxSymlinkSize {
		return "", fmt.Errorf("%w: symlink target length %d exceeds limit", ErrLimit, ino.size)
	}
	if f.isFastSymlink(ino) {
		raw := ino.iBlock[:ino.size]
		if bytes.IndexByte(raw, 0) >= 0 {
			return "", fmt.Errorf("%w: NUL byte in symlink target", ErrFormat)
		}
		return string(raw), nil
	}
	if ino.size > f.lim.MaxMetadata-f.metaBase {
		return "", fmt.Errorf("%w: slow symlink target exceeds MaxMetadata", ErrLimit)
	}
	f.cache.reserve(ino.size)
	defer f.cache.reserve(-ino.size)
	buf := make([]byte, ino.size)
	r := &ext4FileReader{fs: f, ino: ino}
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	if bytes.IndexByte(buf, 0) >= 0 {
		return "", fmt.Errorf("%w: NUL byte in symlink target", ErrFormat)
	}
	return string(buf), nil
}

func (f *ext4FS) scanDir(dirIno ext4Inode, fn func(name string, inoNum uint32) (bool, error)) error {
	if !dirIno.isDir() {
		return fmt.Errorf("%w: not a directory", ErrFormat)
	}
	if dirIno.size < 0 || dirIno.size%int64(f.blockSize) != 0 {
		return fmt.Errorf("%w: directory size %d not aligned to block size %d", ErrFormat, dirIno.size, f.blockSize)
	}

	var maxDirBytes int64
	if int64(f.lim.MaxDirEntries) > ext4MaxDirScanCap/1024 {
		maxDirBytes = ext4MaxDirScanCap
	} else {
		maxDirBytes = int64(f.lim.MaxDirEntries) * 1024
	}
	if maxDirBytes < 4<<20 {
		maxDirBytes = 4 << 20
	}
	if maxDirBytes > f.lim.MaxMetadata {
		maxDirBytes = f.lim.MaxMetadata
	}
	if maxDirBytes > f.lim.MaxReadBytes {
		maxDirBytes = f.lim.MaxReadBytes
	}
	if dirIno.size > maxDirBytes {
		return fmt.Errorf("%w: directory size %d exceeds scan limit %d", ErrLimit, dirIno.size, maxDirBytes)
	}

	numBlocks := uint64(dirIno.size) / uint64(f.blockSize)
	entriesSeen := 0

	for lb := uint64(0); lb < numBlocks; lb++ {
		physBlock, _, isHole, err := f.mapBlocks(dirIno, lb)
		if err != nil {
			return err
		}
		if isHole {
			return fmt.Errorf("%w: hole in directory at block %d", ErrFormat, lb)
		}
		blk, err := f.readMetaBlock(physBlock)
		if err != nil {
			return err
		}

		for off := uint32(0); off < f.blockSize; {
			if f.blockSize-off < 8 {
				return fmt.Errorf("%w: truncated directory entry at offset %d", ErrFormat, off)
			}
			entryIno := binary.LittleEndian.Uint32(blk[off : off+4])
			rawRecLen := binary.LittleEndian.Uint16(blk[off+4 : off+6])
			recLen := uint32(rawRecLen)
			if rawRecLen == 0xFFFF && f.blockSize == 65536 {
				recLen = 65536
			}
			if recLen < 8 || recLen&3 != 0 || recLen > f.blockSize-off {
				return fmt.Errorf("%w: invalid directory entry rec_len %d at offset %d", ErrFormat, recLen, off)
			}

			if entryIno != 0 {
				var nameLen uint32
				if f.featureIncompat&ext4IncompatFiletype != 0 {
					nameLen = uint32(blk[off+6])
				} else {
					nameLen = uint32(binary.LittleEndian.Uint16(blk[off+6 : off+8]))
				}
				if nameLen == 0 || nameLen > ext4MaxNameLen || nameLen > recLen-8 {
					return fmt.Errorf("%w: invalid directory entry name_len %d", ErrFormat, nameLen)
				}
				if entryIno > f.inodesCount {
					return fmt.Errorf("%w: directory entry inode %d out of range", ErrFormat, entryIno)
				}
				nameBytes := blk[off+8 : off+8+nameLen]
				if bytes.IndexByte(nameBytes, 0) >= 0 || bytes.IndexByte(nameBytes, '/') >= 0 {
					return fmt.Errorf("%w: invalid character in directory entry name", ErrFormat)
				}
				name := string(nameBytes)
				if name != "." && name != ".." {
					entriesSeen++
					if entriesSeen > f.lim.MaxDirEntries {
						return fmt.Errorf("%w: directory exceeds MaxDirEntries (%d)", ErrLimit, f.lim.MaxDirEntries)
					}
					stop, err := fn(name, entryIno)
					if err != nil {
						return err
					}
					if stop {
						return nil
					}
				}
			}

			off += recLen
		}
	}

	return nil
}

func (f *ext4FS) lookupDir(dirIno ext4Inode, target string) (uint32, error) {
	var foundIno uint32
	found := false
	err := f.scanDir(dirIno, func(name string, inoNum uint32) (bool, error) {
		if name == target {
			foundIno = inoNum
			found = true
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, fmt.Errorf("%w: %q", ErrNotFound, target)
	}
	return foundIno, nil
}

func ext4HasInode(inodes []uint32, target uint32) bool {
	for _, n := range inodes {
		if n == target {
			return true
		}
	}
	return false
}

func (f *ext4FS) resolvePath(p string, followLast bool) (uint32, ext4Inode, string, []uint32, error) {
	if strings.IndexByte(p, 0) >= 0 {
		return 0, ext4Inode{}, "", nil, fmt.Errorf("%w: NUL byte in path", ErrNotFound)
	}

	trimmed := strings.TrimRight(p, "/")
	trailingSlash := len(p) > 0 && len(trimmed) > 0 && len(trimmed) < len(p)

	rootIno, err := f.readInode(ext4RootInode)
	if err != nil {
		return 0, ext4Inode{}, "", nil, err
	}
	if !rootIno.isDir() {
		return 0, ext4Inode{}, "", nil, fmt.Errorf("%w: root inode is not a directory", ErrFormat)
	}

	rawParts, exceeded := fsSplitPathBounded(trimmed, f.lim.MaxDepth)
	if exceeded {
		return 0, ext4Inode{}, "", nil, fmt.Errorf("%w: path exceeds MaxDepth (%d)", ErrLimit, f.lim.MaxDepth)
	}
	rem := make([]string, len(rawParts))
	for i := range rawParts {
		rem[len(rawParts)-1-i] = rawParts[i]
	}

	type dirFrame struct {
		num  uint32
		ino  ext4Inode
		name string
	}
	stack := []dirFrame{{num: ext4RootInode, ino: rootIno, name: "."}}
	stackHas := func(num uint32) bool {
		for _, fr := range stack {
			if fr.num == num {
				return true
			}
		}
		return false
	}
	stackInodes := func(extra uint32, includeExtra bool) []uint32 {
		n := len(stack)
		if includeExtra {
			n++
		}
		out := make([]uint32, 0, n)
		for _, fr := range stack {
			out = append(out, fr.num)
		}
		if includeExtra {
			out = append(out, extra)
		}
		return out
	}

	steps := 0
	symlinks := 0

	for len(rem) > 0 {
		comp := rem[len(rem)-1]
		rem = rem[:len(rem)-1]

		steps++
		if steps > f.lim.MaxDepth {
			return 0, ext4Inode{}, "", nil, fmt.Errorf("%w: path lookup exceeds MaxDepth (%d)", ErrLimit, f.lim.MaxDepth)
		}

		if comp == "." {
			continue
		}
		if comp == ".." {
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			continue
		}

		cur := stack[len(stack)-1]
		childNum, err := f.lookupDir(cur.ino, comp)
		if err != nil {
			return 0, ext4Inode{}, "", nil, err
		}
		childIno, err := f.readInode(childNum)
		if err != nil {
			return 0, ext4Inode{}, "", nil, err
		}

		isLast := len(rem) == 0
		if childIno.isSymlink() && (!isLast || followLast) {
			symlinks++
			if symlinks > f.lim.MaxSymlinks {
				return 0, ext4Inode{}, "", nil, fmt.Errorf("%w: symlink lookup exceeds MaxSymlinks (%d)", ErrLimit, f.lim.MaxSymlinks)
			}
			target, err := f.readSymlinkTarget(childIno)
			if err != nil {
				return 0, ext4Inode{}, "", nil, err
			}
			if strings.HasPrefix(target, "/") {
				stack = stack[:1]
			}
			tTrimmed := strings.TrimRight(target, "/")
			if isLast && len(tTrimmed) > 0 && len(tTrimmed) < len(target) {
				trailingSlash = true
			}
			maxMore := f.lim.MaxDepth - steps - len(rem)
			tParts, exceeded := fsSplitPathBounded(tTrimmed, maxMore)
			if exceeded {
				return 0, ext4Inode{}, "", nil, fmt.Errorf("%w: symlink expansion exceeds MaxDepth (%d)", ErrLimit, f.lim.MaxDepth)
			}
			for i := len(tParts) - 1; i >= 0; i-- {
				rem = append(rem, tParts[i])
			}
			continue
		}

		if isLast {
			if followLast && trailingSlash && !childIno.isDir() {
				return 0, ext4Inode{}, "", nil, fmt.Errorf("%w: %q is not a directory", ErrNotFound, p)
			}
			if childIno.isDir() {
				if stackHas(childNum) {
					return 0, ext4Inode{}, "", nil, fmt.Errorf("%w: directory cycle detected at %q (inode %d)", ErrFormat, comp, childNum)
				}
				return childNum, childIno, comp, stackInodes(childNum, true), nil
			}
			return childNum, childIno, comp, stackInodes(0, false), nil
		}

		if !childIno.isDir() {
			return 0, ext4Inode{}, "", nil, fmt.Errorf("%w: %q is not a directory", ErrNotFound, comp)
		}
		if stackHas(childNum) {
			return 0, ext4Inode{}, "", nil, fmt.Errorf("%w: directory cycle detected at %q (inode %d)", ErrFormat, comp, childNum)
		}
		stack = append(stack, dirFrame{num: childNum, ino: childIno, name: comp})
	}

	cur := stack[len(stack)-1]
	return cur.num, cur.ino, cur.name, stackInodes(0, false), nil
}

func (f *ext4FS) Lstat(path string) (Entry, error) {
	_, ino, name, _, err := f.resolvePath(path, false)
	if err != nil {
		return Entry{}, err
	}
	return Entry{
		Name: name,
		Mode: ino.mode,
		Size: ino.size,
	}, nil
}

func (f *ext4FS) Readlink(path string) (string, error) {
	_, ino, _, _, err := f.resolvePath(path, false)
	if err != nil {
		return "", err
	}
	if !ino.isSymlink() {
		return "", fmt.Errorf("%w: %q is not a symlink", ErrFormat, path)
	}
	return f.readSymlinkTarget(ino)
}

func (f *ext4FS) ReadDir(path string) ([]Entry, error) {
	_, ino, _, ancestors, err := f.resolvePath(path, true)
	if err != nil {
		return nil, err
	}
	if !ino.isDir() {
		return nil, fmt.Errorf("%w: %q is not a directory", ErrFormat, path)
	}

	budget := f.lim.MaxMetadata - f.metaBase - int64(f.blockSize)
	var entries []Entry
	var entriesMem int64
	defer func() {
		f.cache.reserve(-entriesMem)
	}()

	err = f.scanDir(ino, func(name string, inoNum uint32) (bool, error) {
		need := int64(len(name)) + ext4DirEntryOverhead
		if budget < 0 || need > budget-entriesMem {
			return false, fmt.Errorf("%w: directory listing exceeds MaxMetadata", ErrLimit)
		}
		entriesMem += need
		f.cache.reserve(need)

		childIno, err := f.readInode(inoNum)
		if err != nil {
			return false, err
		}
		if childIno.isDir() && ext4HasInode(ancestors, inoNum) {
			return false, fmt.Errorf("%w: directory cycle detected at %q (inode %d)", ErrFormat, name, inoNum)
		}
		entries = append(entries, Entry{
			Name: name,
			Mode: childIno.mode,
			Size: childIno.size,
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

func (f *ext4FS) Open(path string) (io.Reader, error) {
	_, ino, _, _, err := f.resolvePath(path, true)
	if err != nil {
		return nil, err
	}
	if !ino.isRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file", ErrFormat, path)
	}
	if ino.size > f.lim.MaxFileSize {
		return nil, fmt.Errorf("%w: %q size %d exceeds MaxFileSize (%d)", ErrLimit, path, ino.size, f.lim.MaxFileSize)
	}
	return &ext4FileReader{
		fs:  f,
		ino: ino,
	}, nil
}

type ext4FileReader struct {
	fs        *ext4FS
	ino       ext4Inode
	pos       int64
	hasRun    bool
	runStart  uint64
	runEnd    uint64
	physStart uint64
	runHole   bool
}

func (r *ext4FileReader) Read(p []byte) (int, error) {
	if r.pos >= r.ino.size {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}

	rem := r.ino.size - r.pos
	want := int64(len(p))
	if want > rem {
		want = rem
	}
	if want > ext4MaxReadChunk {
		want = ext4MaxReadChunk
	}

	bs := uint64(r.fs.blockSize)
	logicalBlock := uint64(r.pos) / bs
	blkOff := r.pos % int64(r.fs.blockSize)

	var physBlock, runBlocks uint64
	var isHole bool
	if r.hasRun && logicalBlock >= r.runStart && logicalBlock < r.runEnd {
		runBlocks = r.runEnd - logicalBlock
		isHole = r.runHole
		if !isHole {
			physBlock = r.physStart + (logicalBlock - r.runStart)
		}
	} else {
		var err error
		physBlock, runBlocks, isHole, err = r.fs.mapBlocks(r.ino, logicalBlock)
		if err != nil {
			return 0, err
		}
		if runBlocks == 0 {
			return 0, fmt.Errorf("%w: zero-length block run", ErrFormat)
		}
		r.hasRun = true
		r.runStart = logicalBlock
		if runBlocks > math.MaxUint64-logicalBlock {
			r.runEnd = math.MaxUint64
		} else {
			r.runEnd = logicalBlock + runBlocks
		}
		r.physStart = physBlock
		r.runHole = isHole
	}

	maxNeededBlocks := uint64(want)/bs + 2
	if runBlocks > maxNeededBlocks {
		runBlocks = maxNeededBlocks
	}
	avail := int64(runBlocks)*int64(r.fs.blockSize) - blkOff
	if avail > want {
		avail = want
	}
	if avail <= 0 {
		return 0, fmt.Errorf("%w: invalid read span", ErrFormat)
	}

	if isHole {
		clear(p[:avail])
		r.pos += avail
		return int(avail), nil
	}

	diskOff, err := r.fs.blockByteOffset(physBlock, blkOff, avail)
	if err != nil {
		return 0, err
	}
	if err := r.fs.readFullAt(p[:avail], diskOff); err != nil {
		return 0, err
	}
	r.pos += avail
	return int(avail), nil
}

func ext4GroupInodeTableByteRange(sb ext4SuperInfo, group uint64, itableBlock uint64, imageSize int64) (int64, int64, bool) {
	if itableBlock == 0 || itableBlock >= sb.blocksCount {
		return 0, 0, false
	}
	if sb.inodesPerGroup == 0 || group > math.MaxUint64/uint64(sb.inodesPerGroup) {
		return 0, 0, false
	}
	groupStartIno := group * uint64(sb.inodesPerGroup)
	if groupStartIno >= uint64(sb.inodesCount) {
		return 0, 0, false
	}
	inodesInGroup := uint64(sb.inodesPerGroup)
	if rem := uint64(sb.inodesCount) - groupStartIno; inodesInGroup > rem {
		inodesInGroup = rem
	}
	if inodesInGroup > math.MaxUint64/uint64(sb.inodeSize) {
		return 0, 0, false
	}
	itableBytes := inodesInGroup * uint64(sb.inodeSize)
	bs := uint64(sb.blockSize)
	itableBlocks := (itableBytes + bs - 1) / bs
	if itableBlocks == 0 {
		return 0, 0, false
	}
	if maxRem := sb.blocksCount - itableBlock; itableBlocks > maxRem {
		itableBlocks = maxRem
	}
	if itableBlock > uint64(math.MaxInt64)/bs || itableBlocks > uint64(math.MaxInt64)/bs {
		return 0, 0, false
	}
	startByte := int64(itableBlock * bs)
	if startByte >= imageSize {
		return 0, 0, false
	}
	byteLen := int64(itableBlocks * bs)
	if byteLen > imageSize-startByte {
		byteLen = imageSize - startByte
	}
	if byteLen <= 0 {
		return 0, 0, false
	}
	return startByte, startByte + byteLen, true
}

func parseExt4RawInode(raw []byte, rev, featureIncompat, featureROCompat uint32) (ext4Inode, bool) {
	if len(raw) < ext4MinInodeSize {
		return ext4Inode{}, false
	}
	flags := binary.LittleEndian.Uint32(raw[0x20:0x24])
	if flags&(ext4InodeFlagInlineData|ext4InodeFlagEncrypt|ext4InodeFlagCompr) != 0 {
		return ext4Inode{}, false
	}
	rawMode := binary.LittleEndian.Uint16(raw[0x00:0x02])
	mode, ok := ext4ModeToFS(rawMode)
	if !ok {
		return ext4Inode{}, false
	}
	rawType := rawMode & ext4ModeTypeMask
	sizeLo := uint64(binary.LittleEndian.Uint32(raw[0x04:0x08]))
	sizeHi := uint64(0)
	if rev >= ext4RevDynamic {
		if rawType == ext4ModeIFREG || (rawType == ext4ModeIFDIR && featureIncompat&ext4IncompatLargeDir != 0) {
			sizeHi = uint64(binary.LittleEndian.Uint32(raw[0x6C:0x70]))
		}
	}
	rawSize := sizeLo | (sizeHi << 32)
	if rawSize > math.MaxInt64 {
		return ext4Inode{}, false
	}
	blocks := uint64(binary.LittleEndian.Uint32(raw[0x1C:0x20]))
	if featureROCompat&ext4ROCompatHugeFile != 0 {
		blocks |= uint64(binary.LittleEndian.Uint16(raw[0x74:0x76])) << 32
	}
	fileACL := uint64(binary.LittleEndian.Uint32(raw[0x68:0x6C]))
	if rev >= ext4RevDynamic {
		fileACL |= uint64(binary.LittleEndian.Uint16(raw[0x76:0x78])) << 32
	}
	ino := ext4Inode{
		mode:    mode,
		size:    int64(rawSize),
		blocks:  blocks,
		flags:   flags,
		fileACL: fileACL,
	}
	copy(ino.iBlock[:], raw[0x28:0x64])
	return ino, true
}

// ext4PrefetchBlockOTAPass1 executes Pass 1 over a block OTA MultiPass stream: it fetches the
// first 8 KiB (superblock + start of GDT) and, as block 0 and the GDT blocks arrive in stream
// order, dynamically expands the pass to fetch the full GDT and all block group inode tables
// (for ext4) or the metadata table region (for SquashFS), bounded by metaCapBlks.
func ext4PrefetchBlockOTAPass1(mp *MultiPass, lim Limits, metaCapBlks int64) error {
	if mp.Size() <= 0 || metaCapBlks <= 0 {
		return nil
	}
	probeLen := mp.Size()
	if probeLen > 8192 {
		probeLen = 8192
	}
	lastProbeBlk := (probeLen - 1) / BlockOTABlockSize
	mp.queueCoveredRange(0, lastProbeBlk, metaCapBlks)

	var (
		sbParsed      bool
		isExt4        bool
		sbInfo        ext4SuperInfo
		gdtFirstBlk   int64
		gdtLastBlk    int64
		itablesQueued bool
	)

	discoverLocked := func() []int64 {
		var added []int64
		if !sbParsed {
			var sbBuf [ext4SuperSize]byte
			if mp.Size() >= ext4SuperOffset+ext4SuperSize && mp.readCachedBytesLocked(ext4SuperOffset, sbBuf[:]) {
				sbParsed = true
				if info, err := parseExt4SuperblockHeader(sbBuf[:], mp.Size(), lim); err == nil {
					isExt4 = true
					sbInfo = info
					gdtFirstBlk = info.gdtOffset / BlockOTABlockSize
					gdtLastBlk = (info.gdtOffset + info.gdtBytes - 1) / BlockOTABlockSize
					extra, _ := mp.queueCoveredRangeLocked(gdtFirstBlk, gdtLastBlk, metaCapBlks)
					added = append(added, extra...)
				}
			}
			if !isExt4 && mp.Size() >= squashSuperSize {
				var sqBuf [squashSuperSize]byte
				if mp.readCachedBytesLocked(0, sqBuf[:]) {
					sbParsed = true
					if binary.LittleEndian.Uint32(sqBuf[0:4]) == squashMagic {
						bytesUsed := binary.LittleEndian.Uint64(sqBuf[40:48])
						inodeStart := binary.LittleEndian.Uint64(sqBuf[64:72])
						if bytesUsed >= squashSuperSize && bytesUsed <= uint64(mp.Size()) &&
							inodeStart >= squashSuperSize && inodeStart < bytesUsed {
							firstBlk := int64(inodeStart) / BlockOTABlockSize
							lastBlk := int64(bytesUsed-1) / BlockOTABlockSize
							extra, _ := mp.queueCoveredRangeLocked(firstBlk, lastBlk, metaCapBlks)
							added = append(added, extra...)
						}
					}
				}
			}
		}

		if isExt4 && !itablesQueued && mp.allCoveredCachedLocked(gdtFirstBlk, gdtLastBlk) {
			itablesQueued = true
			desc := make([]byte, sbInfo.descSize)
			for g := uint64(0); g < sbInfo.numGroups; g++ {
				off := sbInfo.gdtOffset + int64(g*uint64(sbInfo.descSize))
				if !mp.readCachedBytesLocked(off, desc) {
					break
				}
				lo := uint64(binary.LittleEndian.Uint32(desc[0x08:0x0C]))
				hi := uint64(0)
				if sbInfo.descSize >= 64 {
					hi = uint64(binary.LittleEndian.Uint32(desc[0x28:0x2C]))
				}
				itableBlk := lo | (hi << 32)
				startByte, endByte, ok := ext4GroupInodeTableByteRange(sbInfo, g, itableBlk, mp.Size())
				if !ok {
					continue
				}
				firstBlk := startByte / BlockOTABlockSize
				lastBlk := (endByte - 1) / BlockOTABlockSize
				extra, capped := mp.queueCoveredRangeLocked(firstBlk, lastBlk, metaCapBlks)
				added = append(added, extra...)
				if capped {
					break
				}
			}
		}
		return added
	}

	onBlock := func(_ int64, _ []byte) []int64 {
		return discoverLocked()
	}

	// If block 0 was uncovered (all zeros) or already cached, try discovery before passing.
	mp.mu.Lock()
	discoverLocked()
	mp.mu.Unlock()

	for iter := 0; iter < 3 && mp.hasWanted(); iter++ {
		if err := mp.runPassWithHook(onBlock); err != nil {
			return err
		}
		if !mp.disjoint {
			mp.mu.Lock()
			discoverLocked()
			mp.mu.Unlock()
		}
	}
	return nil
}

type ext4PrefetchExtentNode struct {
	expectedDepth int
	maxLogical    uint64
	watchDirRole  uint8
}

type ext4PrefetchIndirectNode struct {
	depth        int
	watchDirRole uint8
}

// prefetchBlockOTADirsAndSymlinks executes Pass 2 for an ext4 filesystem inside a block OTA:
// it scans cached inode table blocks (bounded by metaCapBlks) and queues all directory blocks,
// directory extent/indirect index blocks, and slow symlink data blocks so the full namespace
// is cached in memory without further stream passes. While directory blocks arrive, it also
// opportunistically queues build.prop (at root or under system/) in the same pass.
func (f *ext4FS) prefetchBlockOTADirsAndSymlinks(mp *MultiPass, metaCapBlks int64) error {
	if metaCapBlks <= 0 {
		return nil
	}

	var maxDirBytes int64
	if int64(f.lim.MaxDirEntries) > ext4MaxDirScanCap/1024 {
		maxDirBytes = ext4MaxDirScanCap
	} else {
		maxDirBytes = int64(f.lim.MaxDirEntries) * 1024
	}
	if maxDirBytes < 4<<20 {
		maxDirBytes = 4 << 20
	}
	if maxDirBytes > f.lim.MaxMetadata {
		maxDirBytes = f.lim.MaxMetadata
	}
	if maxDirBytes > f.lim.MaxReadBytes {
		maxDirBytes = f.lim.MaxReadBytes
	}

	bs := uint64(f.blockSize)
	fsBlockToOTARange := func(physBlock, count uint64) (int64, int64, bool) {
		if physBlock == 0 || physBlock >= f.blocksCount || count == 0 {
			return 0, 0, false
		}
		if rem := f.blocksCount - physBlock; count > rem {
			count = rem
		}
		if physBlock > uint64(math.MaxInt64)/bs || count > uint64(math.MaxInt64)/bs {
			return 0, 0, false
		}
		startByte := int64(physBlock * bs)
		if startByte >= mp.Size() {
			return 0, 0, false
		}
		byteLen := int64(count * bs)
		if byteLen > mp.Size()-startByte {
			byteLen = mp.Size() - startByte
		}
		if byteLen <= 0 {
			return 0, 0, false
		}
		return startByte / BlockOTABlockSize, (startByte + byteLen - 1) / BlockOTABlockSize, true
	}

	sbInfo := ext4SuperInfo{
		rev:             f.rev,
		blockSize:       f.blockSize,
		blocksCount:     f.blocksCount,
		blocksPerGroup:  f.blocksPerGroup,
		inodesCount:     f.inodesCount,
		inodesPerGroup:  f.inodesPerGroup,
		inodeSize:       f.inodeSize,
		descSize:        f.descSize,
		firstDataBlock:  f.firstDataBlock,
		featureIncompat: f.featureIncompat,
		featureROCompat: f.featureROCompat,
		numGroups:       uint64(len(f.inodeTables)),
	}

	pendingExtents := make(map[uint64]ext4PrefetchExtentNode)
	otaToExtents := make(map[int64][]uint64)
	pendingIndirect := make(map[uint64]ext4PrefetchIndirectNode)
	otaToIndirect := make(map[int64][]uint64)

	const maxWatchedDirBlocks = 16
	watchedDirFSBlocks := make(map[uint64]uint8)
	scannedDirFSBlocks := make(map[uint64]struct{})
	otaToWatchedDir := make(map[int64][]uint64)
	speculativeBuildPropBlks := make(map[int64]struct{})
	var (
		systemDirIno    uint32
		buildPropQueued bool
		metaCapped      bool
	)

	maxPendingNodes := int(metaCapBlks)
	if maxPendingNodes > 65536 {
		maxPendingNodes = 65536
	}

	readCachedInodeLocked := func(inoNum uint32) (ext4Inode, bool) {
		if inoNum == 0 || inoNum > f.inodesCount {
			return ext4Inode{}, false
		}
		idx := uint64(inoNum - 1)
		group := idx / uint64(f.inodesPerGroup)
		localIdx := idx % uint64(f.inodesPerGroup)
		if group >= uint64(len(f.inodeTables)) {
			return ext4Inode{}, false
		}
		itableBlock := f.inodeTables[group]
		if itableBlock == 0 || itableBlock >= f.blocksCount {
			return ext4Inode{}, false
		}
		relOff := localIdx * uint64(f.inodeSize)
		blkDelta := relOff / bs
		offInBlk := relOff % bs
		if blkDelta >= f.blocksCount-itableBlock || offInBlk+ext4MinInodeSize > bs {
			return ext4Inode{}, false
		}
		if itableBlock+blkDelta > uint64(math.MaxInt64)/bs {
			return ext4Inode{}, false
		}
		diskOff := int64((itableBlock+blkDelta)*bs) + int64(offInBlk)
		var raw [ext4MinInodeSize]byte
		if !mp.readCachedBytesLocked(diskOff, raw[:]) {
			return ext4Inode{}, false
		}
		return parseExt4RawInode(raw[:], f.rev, f.featureIncompat, f.featureROCompat)
	}

	registerWatchDirFSBlockLocked := func(fsBlk uint64, role uint8) {
		if role == 0 || len(watchedDirFSBlocks)+len(scannedDirFSBlocks) >= maxWatchedDirBlocks {
			return
		}
		if _, done := scannedDirFSBlocks[fsBlk]; done {
			return
		}
		if _, exists := watchedDirFSBlocks[fsBlk]; exists {
			return
		}
		firstOTA, lastOTA, ok := fsBlockToOTARange(fsBlk, 1)
		if !ok {
			return
		}
		watchedDirFSBlocks[fsBlk] = role
		for b := firstOTA; b <= lastOTA; b++ {
			otaToWatchedDir[b] = append(otaToWatchedDir[b], fsBlk)
		}
	}

	registerPendingExtentLocked := func(childBlk uint64, node ext4PrefetchExtentNode) {
		if len(pendingExtents) >= maxPendingNodes {
			return
		}
		if _, exists := pendingExtents[childBlk]; exists {
			return
		}
		firstOTA, lastOTA, ok := fsBlockToOTARange(childBlk, 1)
		if !ok {
			return
		}
		pendingExtents[childBlk] = node
		for b := firstOTA; b <= lastOTA; b++ {
			otaToExtents[b] = append(otaToExtents[b], childBlk)
		}
	}

	registerPendingIndirectLocked := func(indBlk uint64, node ext4PrefetchIndirectNode) {
		if len(pendingIndirect) >= maxPendingNodes {
			return
		}
		if _, exists := pendingIndirect[indBlk]; exists {
			return
		}
		firstOTA, lastOTA, ok := fsBlockToOTARange(indBlk, 1)
		if !ok {
			return
		}
		pendingIndirect[indBlk] = node
		for b := firstOTA; b <= lastOTA; b++ {
			otaToIndirect[b] = append(otaToIndirect[b], indBlk)
		}
	}

	queueRangeLocked := func(physBlock, count uint64, speculative bool) []int64 {
		if metaCapped {
			return nil
		}
		firstOTA, lastOTA, ok := fsBlockToOTARange(physBlock, count)
		if !ok {
			return nil
		}
		extra, capped := mp.queueCoveredRangeLocked(firstOTA, lastOTA, metaCapBlks)
		if capped {
			metaCapped = true
		}
		if speculative {
			for _, b := range extra {
				speculativeBuildPropBlks[b] = struct{}{}
			}
		}
		return extra
	}

	queueExtentBufferLocked := func(buf []byte, expectedDepth int, maxLogical uint64, watchDirRole uint8, speculative bool) []int64 {
		sum, err := validateExtentNode(buf, f.blocksCount)
		if err != nil || sum.entries == 0 {
			return nil
		}
		if expectedDepth >= 0 && int(sum.depth) != expectedDepth {
			return nil
		}
		var added []int64
		if sum.depth == 0 {
			for i := 0; i < int(sum.entries); i++ {
				off := ext4ExtentHeaderSize + i*ext4ExtentEntrySize
				eeBlock := uint64(binary.LittleEndian.Uint32(buf[off : off+4]))
				eeLenRaw := binary.LittleEndian.Uint16(buf[off+4 : off+6])
				if eeLenRaw == 0 || eeLenRaw > ext4ExtentInitMaxLen {
					continue
				}
				if eeBlock >= maxLogical {
					break
				}
				eeLen := uint64(eeLenRaw)
				if rem := maxLogical - eeBlock; eeLen > rem {
					eeLen = rem
				}
				eeStartHi := uint64(binary.LittleEndian.Uint16(buf[off+6 : off+8]))
				eeStartLo := uint64(binary.LittleEndian.Uint32(buf[off+8 : off+12]))
				startBlock := eeStartLo | (eeStartHi << 32)
				added = append(added, queueRangeLocked(startBlock, eeLen, speculative)...)
				if watchDirRole != 0 {
					for d := uint64(0); d < eeLen && len(watchedDirFSBlocks)+len(scannedDirFSBlocks) < maxWatchedDirBlocks; d++ {
						registerWatchDirFSBlockLocked(startBlock+d, watchDirRole)
					}
				}
				if metaCapped {
					break
				}
			}
			return added
		}
		if speculative {
			return nil
		}
		for i := 0; i < int(sum.entries); i++ {
			off := ext4ExtentHeaderSize + i*ext4ExtentEntrySize
			eiLeafLo := uint64(binary.LittleEndian.Uint32(buf[off+4 : off+8]))
			eiLeafHi := uint64(binary.LittleEndian.Uint16(buf[off+8 : off+10]))
			childBlock := eiLeafLo | (eiLeafHi << 32)
			added = append(added, queueRangeLocked(childBlock, 1, false)...)
			registerPendingExtentLocked(childBlock, ext4PrefetchExtentNode{
				expectedDepth: int(sum.depth) - 1,
				maxLogical:    maxLogical,
				watchDirRole:  watchDirRole,
			})
			if metaCapped {
				break
			}
		}
		return added
	}

	queueInodeBlocksLocked := func(ino ext4Inode, maxBlocks uint64, watchDirRole uint8, speculative bool) []int64 {
		if maxBlocks == 0 || metaCapped {
			return nil
		}
		if ino.flags&ext4InodeFlagExtents != 0 {
			return queueExtentBufferLocked(ino.iBlock[:], -1, maxBlocks, watchDirRole, speculative)
		}
		var added []int64
		directCount := maxBlocks
		if directCount > 12 {
			directCount = 12
		}
		for i := uint64(0); i < directCount; i++ {
			p := uint64(binary.LittleEndian.Uint32(ino.iBlock[i*4 : i*4+4]))
			if p == 0 || p >= f.blocksCount {
				continue
			}
			added = append(added, queueRangeLocked(p, 1, speculative)...)
			if watchDirRole != 0 {
				registerWatchDirFSBlockLocked(p, watchDirRole)
			}
			if metaCapped {
				return added
			}
		}
		if speculative || maxBlocks <= 12 {
			return added
		}
		p1 := bs / 4
		if ind := uint64(binary.LittleEndian.Uint32(ino.iBlock[12*4 : 13*4])); ind > 0 && ind < f.blocksCount {
			added = append(added, queueRangeLocked(ind, 1, false)...)
			registerPendingIndirectLocked(ind, ext4PrefetchIndirectNode{depth: 1, watchDirRole: watchDirRole})
		}
		if maxBlocks > 12+p1 {
			if dind := uint64(binary.LittleEndian.Uint32(ino.iBlock[13*4 : 14*4])); dind > 0 && dind < f.blocksCount {
				added = append(added, queueRangeLocked(dind, 1, false)...)
				registerPendingIndirectLocked(dind, ext4PrefetchIndirectNode{depth: 2, watchDirRole: watchDirRole})
			}
		}
		if p1 <= math.MaxUint64/p1 && maxBlocks > 12+p1+p1*p1 {
			if tind := uint64(binary.LittleEndian.Uint32(ino.iBlock[14*4 : 15*4])); tind > 0 && tind < f.blocksCount {
				added = append(added, queueRangeLocked(tind, 1, false)...)
				registerPendingIndirectLocked(tind, ext4PrefetchIndirectNode{depth: 3, watchDirRole: watchDirRole})
			}
		}
		return added
	}

	var scanWatchedDirFSBlockLocked func(fsBlk uint64, role uint8) []int64
	scanWatchedDirFSBlockLocked = func(fsBlk uint64, role uint8) []int64 {
		if _, done := scannedDirFSBlocks[fsBlk]; done {
			return nil
		}
		firstOTA, lastOTA, ok := fsBlockToOTARange(fsBlk, 1)
		if !ok || !mp.allCoveredCachedLocked(firstOTA, lastOTA) {
			return nil
		}
		delete(watchedDirFSBlocks, fsBlk)
		scannedDirFSBlocks[fsBlk] = struct{}{}
		buf := make([]byte, f.blockSize)
		if !mp.readCachedBytesLocked(int64(fsBlk*bs), buf) {
			return nil
		}
		var added []int64
		for off := uint32(0); off < f.blockSize; {
			if f.blockSize-off < 8 {
				break
			}
			entryIno := binary.LittleEndian.Uint32(buf[off : off+4])
			rawRecLen := binary.LittleEndian.Uint16(buf[off+4 : off+6])
			recLen := uint32(rawRecLen)
			if rawRecLen == 0xFFFF && f.blockSize == 65536 {
				recLen = 65536
			}
			if recLen < 8 || recLen&3 != 0 || recLen > f.blockSize-off {
				break
			}
			if entryIno != 0 && entryIno <= f.inodesCount {
				var nameLen uint32
				if f.featureIncompat&ext4IncompatFiletype != 0 {
					nameLen = uint32(buf[off+6])
				} else {
					nameLen = uint32(binary.LittleEndian.Uint16(buf[off+6 : off+8]))
				}
				if nameLen > 0 && nameLen <= ext4MaxNameLen && nameLen <= recLen-8 {
					name := string(buf[off+8 : off+8+nameLen])
					if name == "build.prop" && !buildPropQueued {
						if bpIno, ok := readCachedInodeLocked(entryIno); ok && bpIno.isRegular() && bpIno.size > 0 && bpIno.size <= openSystemPropMaxBytes {
							buildPropQueued = true
							numBlks := (uint64(bpIno.size) + bs - 1) / bs
							added = append(added, queueInodeBlocksLocked(bpIno, numBlks, 0, true)...)
						}
					} else if role == 1 && name == "system" && systemDirIno == 0 {
						if sysIno, ok := readCachedInodeLocked(entryIno); ok && sysIno.isDir() && sysIno.size > 0 && sysIno.size <= maxDirBytes && sysIno.size%int64(f.blockSize) == 0 {
							systemDirIno = entryIno
							numBlks := uint64(sysIno.size) / bs
							added = append(added, queueInodeBlocksLocked(sysIno, numBlks, 2, false)...)
							// Check if any newly registered system/ dir blocks are already cached.
							for candBlk, candRole := range watchedDirFSBlocks {
								if candRole == 2 {
									added = append(added, scanWatchedDirFSBlockLocked(candBlk, 2)...)
								}
							}
						}
					}
				}
			}
			off += recLen
		}
		return added
	}

	expandPendingExtentLocked := func(extBlk uint64) []int64 {
		node, exists := pendingExtents[extBlk]
		if !exists {
			return nil
		}
		firstOTA, lastOTA, ok := fsBlockToOTARange(extBlk, 1)
		if !ok || !mp.allCoveredCachedLocked(firstOTA, lastOTA) {
			return nil
		}
		delete(pendingExtents, extBlk)
		buf := make([]byte, f.blockSize)
		if !mp.readCachedBytesLocked(int64(extBlk*bs), buf) {
			return nil
		}
		return queueExtentBufferLocked(buf, node.expectedDepth, node.maxLogical, node.watchDirRole, false)
	}

	expandPendingIndirectLocked := func(indBlk uint64) []int64 {
		node, exists := pendingIndirect[indBlk]
		if !exists {
			return nil
		}
		firstOTA, lastOTA, ok := fsBlockToOTARange(indBlk, 1)
		if !ok || !mp.allCoveredCachedLocked(firstOTA, lastOTA) {
			return nil
		}
		delete(pendingIndirect, indBlk)
		buf := make([]byte, f.blockSize)
		if !mp.readCachedBytesLocked(int64(indBlk*bs), buf) {
			return nil
		}
		var added []int64
		ptrs := len(buf) / 4
		for i := 0; i < ptrs; i++ {
			p := uint64(binary.LittleEndian.Uint32(buf[i*4 : i*4+4]))
			if p == 0 || p >= f.blocksCount {
				continue
			}
			added = append(added, queueRangeLocked(p, 1, false)...)
			if node.depth > 1 {
				registerPendingIndirectLocked(p, ext4PrefetchIndirectNode{
					depth:        node.depth - 1,
					watchDirRole: node.watchDirRole,
				})
			} else if node.watchDirRole != 0 {
				registerWatchDirFSBlockLocked(p, node.watchDirRole)
			}
			if metaCapped {
				break
			}
		}
		return added
	}

	expandAllReadyLocked := func() {
		for depth := 0; depth <= ext4MaxExtentDepth; depth++ {
			progressed := false
			for extBlk := range pendingExtents {
				expandPendingExtentLocked(extBlk)
				if _, stillPending := pendingExtents[extBlk]; !stillPending {
					progressed = true
				}
			}
			for indBlk := range pendingIndirect {
				expandPendingIndirectLocked(indBlk)
				if _, stillPending := pendingIndirect[indBlk]; !stillPending {
					progressed = true
				}
			}
			beforeScanned := len(scannedDirFSBlocks)
			for dirBlk, role := range watchedDirFSBlocks {
				scanWatchedDirFSBlockLocked(dirBlk, role)
			}
			if len(scannedDirFSBlocks) != beforeScanned {
				progressed = true
			}
			if !progressed {
				break
			}
		}
	}

	// Step A: scan only cached inode table blocks across all block groups.
	mp.mu.Lock()
	var rawIno [ext4MinInodeSize]byte
	for g, itableBlk := range f.inodeTables {
		if metaCapped {
			break
		}
		startByte, endByte, ok := ext4GroupInodeTableByteRange(sbInfo, uint64(g), itableBlk, mp.Size())
		if !ok {
			continue
		}
		firstOTA := startByte / BlockOTABlockSize
		lastOTA := (endByte - 1) / BlockOTABlockSize
		inoSz := int64(f.inodeSize)
		for otaBlk := firstOTA; otaBlk <= lastOTA && !metaCapped; otaBlk++ {
			if _, cached := mp.cache[otaBlk]; !cached {
				continue
			}
			blkStart := otaBlk * BlockOTABlockSize
			blkEnd := blkStart + BlockOTABlockSize
			if blkStart < startByte {
				blkStart = startByte
			}
			if blkEnd > endByte {
				blkEnd = endByte
			}
			firstLocal := (blkStart - startByte) / inoSz
			for inoOff := startByte + firstLocal*inoSz; inoOff < blkEnd && !metaCapped; inoOff += inoSz {
				if inoOff < blkStart {
					continue
				}
				if !mp.readCachedBytesLocked(inoOff, rawIno[:]) {
					continue
				}
				ino, ok := parseExt4RawInode(rawIno[:], f.rev, f.featureIncompat, f.featureROCompat)
				if !ok {
					continue
				}
				localIdx := uint64((inoOff - startByte) / inoSz)
				inoNum := uint32(uint64(g)*uint64(f.inodesPerGroup) + localIdx + 1)
				if ino.isDir() && ino.size > 0 && ino.size <= maxDirBytes && ino.size%int64(f.blockSize) == 0 {
					var role uint8
					if inoNum == ext4RootInode {
						role = 1
					}
					queueInodeBlocksLocked(ino, uint64(ino.size)/bs, role, false)
				} else if ino.isSymlink() && !f.isFastSymlink(ino) && ino.size > 0 && ino.size <= ext4MaxSymlinkSize {
					numBlks := (uint64(ino.size) + bs - 1) / bs
					queueInodeBlocksLocked(ino, numBlks, 0, false)
				}
			}
		}
	}
	expandAllReadyLocked()
	mp.mu.Unlock()

	onDirBlock := func(otaBlk int64, _ []byte) []int64 {
		var added []int64
		if extBlks, ok := otaToExtents[otaBlk]; ok {
			delete(otaToExtents, otaBlk)
			for _, extBlk := range extBlks {
				added = append(added, expandPendingExtentLocked(extBlk)...)
			}
		}
		if indBlks, ok := otaToIndirect[otaBlk]; ok {
			delete(otaToIndirect, otaBlk)
			for _, indBlk := range indBlks {
				added = append(added, expandPendingIndirectLocked(indBlk)...)
			}
		}
		if dirBlks, ok := otaToWatchedDir[otaBlk]; ok {
			delete(otaToWatchedDir, otaBlk)
			for _, dirBlk := range dirBlks {
				if role, exists := watchedDirFSBlocks[dirBlk]; exists {
					added = append(added, scanWatchedDirFSBlockLocked(dirBlk, role)...)
				}
			}
		}
		return added
	}

	hasNonSpeculativeWanted := func() bool {
		mp.mu.Lock()
		defer mp.mu.Unlock()
		for b := range mp.wanted {
			if _, spec := speculativeBuildPropBlks[b]; !spec {
				return true
			}
		}
		return false
	}

	// Step B: fetch directory blocks and any dynamically expanded extent/indirect blocks.
	for iter := 0; iter <= ext4MaxExtentDepth; iter++ {
		if iter == 0 {
			if !mp.hasWanted() {
				break
			}
		} else if !hasNonSpeculativeWanted() {
			break
		}
		if err := mp.runPassWithHook(onDirBlock); err != nil {
			return err
		}
		if !mp.disjoint {
			mp.mu.Lock()
			expandAllReadyLocked()
			mp.mu.Unlock()
		}
	}

	if len(speculativeBuildPropBlks) > 0 {
		mp.mu.Lock()
		for b := range speculativeBuildPropBlks {
			delete(mp.wanted, b)
		}
		mp.mu.Unlock()
	}
	return nil
}

// collectFileOTARanges resolves p in f and returns all 4 KiB OTA block ranges [firstBlk, lastBlk]
// holding p's non-hole file data. If resolving or mapping p encounters an uncached metadata block
// (ErrNeedPass), needMetaPass is true and MultiPass.wanted already contains the missing block(s).
func (f *ext4FS) collectFileOTARanges(mp *MultiPass, p string) ([][2]int64, bool) {
	_, ino, _, _, err := f.resolvePath(p, true)
	if errors.Is(err, ErrNeedPass) {
		return nil, true
	}
	if err != nil {
		return nil, false
	}
	return f.collectInodeOTARangesFrom(mp, ino, 0)
}

func (f *ext4FS) collectInodeOTARangesFrom(mp *MultiPass, ino ext4Inode, fromOff int64) ([][2]int64, bool) {
	if !ino.isRegular() || ino.size <= 0 || ino.size > f.lim.MaxFileSize {
		return nil, false
	}
	if fromOff < 0 {
		fromOff = 0
	}
	if fromOff >= ino.size {
		return nil, false
	}

	bs := uint64(f.blockSize)
	totalLogical := (uint64(ino.size) + bs - 1) / bs
	startLogical := uint64(fromOff) / bs
	var ranges [][2]int64
	for logical := startLogical; logical < totalLogical; {
		physBlock, runBlocks, isHole, err := f.mapBlocks(ino, logical)
		if errors.Is(err, ErrNeedPass) {
			return ranges, true
		}
		if err != nil || runBlocks == 0 {
			return ranges, false
		}
		if runBlocks > totalLogical-logical {
			runBlocks = totalLogical - logical
		}
		if !isHole && physBlock <= uint64(mp.Size())/bs {
			startByte := physBlock * bs
			maxRem := uint64(mp.Size()) - startByte
			var byteLen uint64
			if runBlocks > maxRem/bs {
				byteLen = maxRem
			} else {
				byteLen = runBlocks * bs
			}
			endByte := startByte + byteLen
			if endByte > startByte {
				firstBlk := int64(startByte) / BlockOTABlockSize
				lastBlk := int64(endByte-1) / BlockOTABlockSize
				if n := len(ranges); n > 0 && firstBlk >= ranges[n-1][0] && firstBlk <= ranges[n-1][1]+1 {
					if lastBlk > ranges[n-1][1] {
						ranges[n-1][1] = lastBlk
					}
				} else {
					ranges = append(ranges, [2]int64{firstBlk, lastBlk})
				}
			}
		}
		logical += runBlocks
	}
	return ranges, false
}

func (r *ext4FileReader) collectRemainingOTARanges(mp *MultiPass) ([][2]int64, bool) {
	return r.fs.collectInodeOTARangesFrom(mp, r.ino, r.pos)
}
