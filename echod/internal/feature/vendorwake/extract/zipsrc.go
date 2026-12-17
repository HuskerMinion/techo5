package extract

import (
	"archive/zip"
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

const (
	zipCDFileHdrSig   uint32 = 0x02014b50
	zipEOCDSig        uint32 = 0x06054b50
	zip64LocatorSig   uint32 = 0x07064b50
	zip64EOCDSig      uint32 = 0x06064b50
	zipEOCDMinLen            = 22
	zip64LocatorLen          = 20
	zip64EOCDMinLen          = 56
	zipCDHeaderMinLen uint64 = 46
	zipSearchWindow          = 65 * 1024

	// zipEntryMetaOverhead is the conservative per-entry memory cost accounted against MaxMetadata.
	zipEntryMetaOverhead int64 = 256
)

// OpenZip opens a zip archive over r after checking its directory bounds against lim.MaxDirEntries
// and lim.MaxMetadata. Compressed entries are capped at lim.MaxReadBytes here; lim.MaxFileSize caps
// a file opened to be kept (OpenZipEntry), not a stream read through (OpenZipStream). Stored
// (uncompressed) entries are bounded by the archive size, so large stored entries such as payload.bin
// can be range-read via OpenZipStored.
func OpenZip(r io.ReaderAt, size int64, lim Limits) (*zip.Reader, error) {
	if r == nil || size < zipEOCDMinLen {
		return nil, fmt.Errorf("%w: zip archive too small", ErrFormat)
	}
	lim, err := normalizeExtractLimits(lim)
	if err != nil {
		return nil, err
	}
	br := containerWrapReaderAt(r, lim.MaxReadBytes)

	if err := zipSrcCheckDirectory(br, size, lim); err != nil {
		return nil, err
	}

	zr, err := zip.NewReader(br, size)
	if err != nil {
		if errors.Is(err, ErrLimit) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrFormat, err)
	}

	if len(zr.File) > lim.MaxDirEntries {
		return nil, fmt.Errorf("%w: zip has %d entries (max %d)", ErrLimit, len(zr.File), lim.MaxDirEntries)
	}

	var metaUsed int64
	for _, f := range zr.File {
		entryMeta := zipEntryMetaOverhead + int64(len(f.Name)) + int64(len(f.Extra)) + int64(len(f.Comment))
		nextMeta, ok := containerAddInt64(metaUsed, entryMeta)
		if !ok || nextMeta > lim.MaxMetadata {
			return nil, fmt.Errorf("%w: zip directory metadata exceeds limit", ErrLimit)
		}
		metaUsed = nextMeta

		if f.UncompressedSize64 > math.MaxInt64 {
			return nil, fmt.Errorf("%w: zip entry %q uncompressed size %d exceeds limit",
				ErrLimit, f.Name, f.UncompressedSize64)
		}
		if f.Method == zip.Store {
			if f.CompressedSize64 != f.UncompressedSize64 || f.UncompressedSize64 > uint64(size) {
				return nil, fmt.Errorf("%w: stored zip entry %q size %d invalid for archive size %d",
					ErrFormat, f.Name, f.UncompressedSize64, size)
			}
			continue
		}
		if f.UncompressedSize64 > uint64(lim.MaxReadBytes) {
			return nil, fmt.Errorf("%w: zip entry %q uncompressed size %d exceeds limit %d",
				ErrLimit, f.Name, f.UncompressedSize64, lim.MaxReadBytes)
		}
	}

	return zr, nil
}

// zipSrcCheckDirectory validates the zip End of Central Directory (matching archive/zip's EOCD and
// ZIP64 selection rules) and walks the central directory headers before archive/zip allocates the
// entry table.
func zipSrcCheckDirectory(r io.ReaderAt, size int64, lim Limits) error {
	var eocdBuf [zipEOCDMinLen]byte
	var eocdPos int64
	found := false

	// Fast path: no archive comment, EOCD is the final 22 bytes (which is necessarily the last valid EOCD).
	if err := containerReadFullAt(r, eocdBuf[:], size-zipEOCDMinLen); err != nil {
		return err
	}
	if binary.LittleEndian.Uint32(eocdBuf[0:4]) == zipEOCDSig &&
		binary.LittleEndian.Uint16(eocdBuf[20:22]) == 0 {
		eocdPos = size - zipEOCDMinLen
		found = true
	}

	var tail []byte
	var tailOff int64
	if !found {
		tailLen := size
		if tailLen > zipSearchWindow {
			tailLen = zipSearchWindow
		}
		tailOff = size - tailLen
		tail = make([]byte, int(tailLen))
		if err := containerReadFullAt(r, tail, tailOff); err != nil {
			return err
		}
		// Match archive/zip: pick the last EOCD signature whose declared comment fits within the tail.
		for pos := len(tail) - zipEOCDMinLen; pos >= 0; pos-- {
			if binary.LittleEndian.Uint32(tail[pos:pos+4]) != zipEOCDSig {
				continue
			}
			commentLen := int(binary.LittleEndian.Uint16(tail[pos+20 : pos+22]))
			if pos+zipEOCDMinLen+commentLen <= len(tail) {
				copy(eocdBuf[:], tail[pos:pos+zipEOCDMinLen])
				eocdPos = tailOff + int64(pos)
				found = true
				break
			}
		}
	}

	if !found {
		return fmt.Errorf("%w: zip end of central directory not found", ErrFormat)
	}

	totalEntries := uint64(binary.LittleEndian.Uint16(eocdBuf[10:12]))
	cdSize := uint64(binary.LittleEndian.Uint32(eocdBuf[12:16]))
	cdOffset := uint64(binary.LittleEndian.Uint32(eocdBuf[16:20]))
	needZip64 := totalEntries == 0xffff || cdSize == 0xffffffff || cdOffset == 0xffffffff
	endOffset := eocdPos

	// Match archive/zip: always check for a ZIP64 EOCD locator immediately before the EOCD.
	if eocdPos >= zip64LocatorLen {
		var loc [zip64LocatorLen]byte
		locOff := eocdPos - zip64LocatorLen
		if tail != nil && locOff >= tailOff {
			copy(loc[:], tail[locOff-tailOff:locOff-tailOff+zip64LocatorLen])
		} else if err := containerReadFullAt(r, loc[:], locOff); err != nil {
			return err
		}
		if binary.LittleEndian.Uint32(loc[0:4]) == zip64LocatorSig {
			z64Off := binary.LittleEndian.Uint64(loc[8:16])
			z64ValidOff := false
			if z64Off <= math.MaxInt64 {
				if z64End, ok := containerAddInt64(int64(z64Off), zip64EOCDMinLen); ok && z64End <= locOff {
					z64ValidOff = true
				}
			}
			if !z64ValidOff {
				if needZip64 {
					return fmt.Errorf("%w: zip64 EOCD outside archive", ErrFormat)
				}
			} else {
				var z64 [zip64EOCDMinLen]byte
				if err := containerReadFullAt(r, z64[:], int64(z64Off)); err != nil {
					return err
				}
				if binary.LittleEndian.Uint32(z64[0:4]) == zip64EOCDSig {
					totalEntries = binary.LittleEndian.Uint64(z64[32:40])
					cdSize = binary.LittleEndian.Uint64(z64[40:48])
					cdOffset = binary.LittleEndian.Uint64(z64[48:56])
					endOffset = int64(z64Off)
				} else if needZip64 {
					return fmt.Errorf("%w: bad zip64 EOCD signature", ErrFormat)
				}
			}
		} else if needZip64 {
			return fmt.Errorf("%w: missing zip64 EOCD locator", ErrFormat)
		}
	} else if needZip64 {
		return fmt.Errorf("%w: missing zip64 EOCD locator", ErrFormat)
	}

	if totalEntries > uint64(lim.MaxDirEntries) {
		return fmt.Errorf("%w: zip has %d entries (max %d)", ErrLimit, totalEntries, lim.MaxDirEntries)
	}
	if cdSize > uint64(lim.MaxMetadata) {
		return fmt.Errorf("%w: zip central directory %d bytes exceeds metadata limit", ErrLimit, cdSize)
	}
	if totalEntries > uint64(lim.MaxMetadata)/uint64(zipEntryMetaOverhead) {
		return fmt.Errorf("%w: zip directory metadata exceeds limit", ErrLimit)
	}
	if cdOffset > uint64(endOffset) || cdSize > uint64(endOffset)-cdOffset {
		return fmt.Errorf("%w: zip central directory exceeds archive size", ErrFormat)
	}
	if totalEntries > cdSize/zipCDHeaderMinLen {
		return fmt.Errorf("%w: zip entry count %d inconsistent with directory size %d",
			ErrFormat, totalEntries, cdSize)
	}
	if cdOffset+cdSize != uint64(endOffset) {
		return fmt.Errorf("%w: zip central directory does not end at EOCD", ErrFormat)
	}

	var count uint64
	var pos uint64
	var metaUsed int64
	if cdSize > 0 {
		bufSize := 32 * 1024
		if cdSize < uint64(bufSize) {
			bufSize = int(cdSize)
		}
		cdR := bufio.NewReaderSize(io.NewSectionReader(r, int64(cdOffset), int64(cdSize)), bufSize)
		var hdr [zipCDHeaderMinLen]byte
		for pos < cdSize {
			if cdSize-pos < zipCDHeaderMinLen {
				return fmt.Errorf("%w: truncated zip central directory header", ErrFormat)
			}
			if _, err := io.ReadFull(cdR, hdr[:]); err != nil {
				if errors.Is(err, ErrLimit) {
					return err
				}
				return fmt.Errorf("%w: read zip central directory: %v", ErrFormat, err)
			}
			if binary.LittleEndian.Uint32(hdr[0:4]) != zipCDFileHdrSig {
				return fmt.Errorf("%w: bad zip central directory signature", ErrFormat)
			}
			count++
			if count > uint64(lim.MaxDirEntries) {
				return fmt.Errorf("%w: zip has more than %d entries", ErrLimit, lim.MaxDirEntries)
			}
			nameLen := uint64(binary.LittleEndian.Uint16(hdr[28:30]))
			extraLen := uint64(binary.LittleEndian.Uint16(hdr[30:32]))
			commentLen := uint64(binary.LittleEndian.Uint16(hdr[32:34]))
			varLen := nameLen + extraLen + commentLen
			recLen := zipCDHeaderMinLen + varLen
			if recLen > cdSize-pos {
				return fmt.Errorf("%w: zip central directory entry exceeds directory size", ErrFormat)
			}
			entryMeta := zipEntryMetaOverhead + int64(varLen)
			nextMeta, ok := containerAddInt64(metaUsed, entryMeta)
			if !ok || nextMeta > lim.MaxMetadata {
				return fmt.Errorf("%w: zip directory metadata exceeds limit", ErrLimit)
			}
			metaUsed = nextMeta
			if varLen > 0 {
				if _, err := io.CopyN(io.Discard, cdR, int64(varLen)); err != nil {
					if errors.Is(err, ErrLimit) {
						return err
					}
					return fmt.Errorf("%w: read zip central directory entry: %v", ErrFormat, err)
				}
			}
			pos += recLen
		}
	}
	if count != totalEntries {
		return fmt.Errorf("%w: zip central directory entry count %d != EOCD count %d",
			ErrFormat, count, totalEntries)
	}
	return nil
}

// FindZipEntry returns the first entry in zr with the exact name, or ErrNotFound.
func FindZipEntry(zr *zip.Reader, name string) (*zip.File, error) {
	if zr == nil || name == "" {
		return nil, fmt.Errorf("%w: zip entry %q", ErrNotFound, name)
	}
	for _, f := range zr.File {
		if f.Name == name {
			return f, nil
		}
	}
	return nil, fmt.Errorf("%w: zip entry %q", ErrNotFound, name)
}

// OpenZipEntry opens the named entry from zr, a file to be kept whole, and returns a reader capped at
// the entry's declared uncompressed size (and lim.MaxFileSize) along with that size.
func OpenZipEntry(zr *zip.Reader, name string, lim Limits) (io.ReadCloser, int64, error) {
	lim, err := normalizeExtractLimits(lim)
	if err != nil {
		return nil, 0, err
	}
	return openZipEntry(zr, name, lim.MaxFileSize)
}

// OpenZipStream opens the named entry from zr as a stream that is read through rather than kept, such
// as an update's system.new.dat.br, many times the size of any file taken out of it: it is capped at
// the entry's declared size and lim.MaxReadBytes, not lim.MaxFileSize.
func OpenZipStream(zr *zip.Reader, name string, lim Limits) (io.ReadCloser, int64, error) {
	lim, err := normalizeExtractLimits(lim)
	if err != nil {
		return nil, 0, err
	}
	return openZipEntry(zr, name, lim.MaxReadBytes)
}

func openZipEntry(zr *zip.Reader, name string, maxSize int64) (io.ReadCloser, int64, error) {
	f, err := FindZipEntry(zr, name)
	if err != nil {
		return nil, 0, err
	}
	if f.Flags&0x1 != 0 {
		return nil, 0, fmt.Errorf("%w: encrypted zip entry %q", ErrUnsupported, name)
	}
	if f.UncompressedSize64 > uint64(maxSize) || f.UncompressedSize64 > math.MaxInt64 {
		return nil, 0, fmt.Errorf("%w: zip entry %q size %d exceeds limit %d",
			ErrLimit, name, f.UncompressedSize64, maxSize)
	}

	rc, err := f.Open()
	if err != nil {
		if errors.Is(err, ErrLimit) {
			return nil, 0, err
		}
		if errors.Is(err, zip.ErrAlgorithm) {
			return nil, 0, fmt.Errorf("%w: zip entry %q: %v", ErrUnsupported, name, err)
		}
		return nil, 0, fmt.Errorf("%w: zip entry %q: %v", ErrFormat, name, err)
	}
	sz := int64(f.UncompressedSize64)
	return &zipBoundedReadCloser{rc: rc, rem: sz}, sz, nil
}

// OpenZipStored returns a random-access section reader for an uncompressed (Store) zip entry.
func OpenZipStored(r io.ReaderAt, size int64, f *zip.File) (io.ReaderAt, int64, error) {
	if r == nil || f == nil || size < 0 {
		return nil, 0, fmt.Errorf("%w: nil zip source or entry", ErrFormat)
	}
	if f.Flags&0x1 != 0 {
		return nil, 0, fmt.Errorf("%w: encrypted zip entry %q", ErrUnsupported, f.Name)
	}
	if f.Method != zip.Store {
		return nil, 0, fmt.Errorf("%w: zip entry %q is compressed (method %d)", ErrUnsupported, f.Name, f.Method)
	}
	if f.UncompressedSize64 > math.MaxInt64 {
		return nil, 0, fmt.Errorf("%w: zip entry %q size overflow", ErrLimit, f.Name)
	}
	if f.CompressedSize64 != f.UncompressedSize64 {
		return nil, 0, fmt.Errorf("%w: stored zip entry %q size mismatch", ErrFormat, f.Name)
	}
	off, err := f.DataOffset()
	if err != nil {
		if errors.Is(err, ErrLimit) {
			return nil, 0, err
		}
		return nil, 0, fmt.Errorf("%w: zip entry %q offset: %v", ErrFormat, f.Name, err)
	}
	if off < 0 {
		return nil, 0, fmt.Errorf("%w: zip entry %q negative offset", ErrFormat, f.Name)
	}
	sz := int64(f.UncompressedSize64)
	end, ok := containerAddInt64(off, sz)
	if !ok || end > size {
		return nil, 0, fmt.Errorf("%w: zip entry %q extends past archive", ErrFormat, f.Name)
	}
	return io.NewSectionReader(r, off, sz), sz, nil
}

type zipBoundedReadCloser struct {
	rc  io.ReadCloser
	rem int64
}

func (z *zipBoundedReadCloser) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if z.rem <= 0 {
		var extra [1]byte
		for i := 0; i < 4; i++ {
			n, err := z.rc.Read(extra[:])
			if n > 0 {
				return 0, fmt.Errorf("%w: zip entry decompressed past declared size", ErrLimit)
			}
			if err == io.EOF {
				return 0, io.EOF
			}
			if err != nil {
				if errors.Is(err, ErrLimit) {
					return 0, err
				}
				return 0, fmt.Errorf("%w: %v", ErrFormat, err)
			}
		}
		return 0, nil
	}
	if int64(len(p)) > z.rem {
		p = p[:z.rem]
	}
	n, err := z.rc.Read(p)
	z.rem -= int64(n)
	if err == io.EOF && z.rem > 0 {
		return n, fmt.Errorf("%w: zip entry shorter than declared size", ErrFormat)
	}
	if err != nil && err != io.EOF {
		if errors.Is(err, ErrLimit) {
			return n, err
		}
		return n, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	return n, err
}

func (z *zipBoundedReadCloser) Close() error {
	return z.rc.Close()
}
