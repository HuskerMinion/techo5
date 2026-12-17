// Package elfread provides a bounded, standard-library-only ELF32/ELF64 reader
// for inspecting headers and DT_NEEDED library names without invoking
// debug/elf's section reader or zlib decompression.
package elfread

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

var (
	// ErrFormat reports a malformed, unsupported, or forbidden ELF structure
	// (including SHF_COMPRESSED on loadable, dynamic, or string-table sections).
	ErrFormat = errors.New("elfread: malformed ELF")
	// ErrLimit reports an ELF header, table, or entry count exceeding fixed bounds.
	ErrLimit = errors.New("elfread: ELF limit exceeded")
)

const (
	maxProgramHeaders = 1024
	maxSectionHeaders = 4096
	maxTableBytes     = 4 << 20 // 4 MiB cap per dynamic/string table
	maxNeededDefault  = 4096
	maxNameBytes      = 512

	elf32HdrSize  = 52
	elf64HdrSize  = 64
	elf32PhdrSize = 32
	elf64PhdrSize = 56
	elf32ShdrSize = 40
	elf64ShdrSize = 64
	elf32DynSize  = 8
	elf64DynSize  = 16

	elfSHNXIndex = 0xffff
)

// Info holds the ELF header fields and DT_NEEDED library names parsed by the
// bounded ELF32/ELF64 reader.
type Info struct {
	Class   elf.Class
	Machine elf.Machine
	Needed  []string
}

type loadSeg struct {
	vaddr  uint64
	offset uint64
	filesz uint64
}

type sectionMeta struct {
	typ    elf.SectionType
	flags  elf.SectionFlag
	addr   uint64
	offset uint64
	size   uint64
	link   uint32
}

// InspectFile parses an ELF32 or ELF64 regular file on disk without using
// debug/elf's section reader or zlib decompression.
func InspectFile(filePath string, maxNeeded int) (Info, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return Info{}, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return Info{}, err
	}
	if !st.Mode().IsRegular() {
		return Info{}, fmt.Errorf("%w: ELF path is not a regular file", ErrFormat)
	}
	return Parse(f, st.Size(), maxNeeded)
}

// InspectBytes parses an in-memory ELF32 or ELF64 image without using
// debug/elf's section reader or zlib decompression.
func InspectBytes(data []byte, maxNeeded int) (Info, error) {
	return Parse(bytes.NewReader(data), int64(len(data)), maxNeeded)
}

// Parse reads an ELF32/ELF64 header, program headers, and dynamic dependencies
// within fixed memory and count limits. It never decompresses SHF_COMPRESSED
// sections and refuses SHF_COMPRESSED on loadable, dynamic, or string-table
// sections.
func Parse(r io.ReaderAt, size int64, maxNeeded int) (Info, error) {
	if r == nil {
		return Info{}, fmt.Errorf("%w: nil ELF reader", ErrFormat)
	}
	if maxNeeded <= 0 {
		maxNeeded = maxNeededDefault
	}
	if size < elf32HdrSize {
		return Info{}, fmt.Errorf("%w: ELF file too small (%d bytes)", ErrFormat, size)
	}
	fileSize := uint64(size)

	var ident [16]byte
	if err := readAtFull(r, ident[:], 0); err != nil {
		return Info{}, fmt.Errorf("%w: read ELF ident: %v", ErrFormat, err)
	}
	if ident[0] != 0x7f || ident[1] != 'E' || ident[2] != 'L' || ident[3] != 'F' {
		return Info{}, fmt.Errorf("%w: bad ELF magic", ErrFormat)
	}

	class := elf.Class(ident[elf.EI_CLASS])
	if class != elf.ELFCLASS32 && class != elf.ELFCLASS64 {
		return Info{}, fmt.Errorf("%w: unsupported ELF class %v", ErrFormat, class)
	}
	var bo binary.ByteOrder
	switch elf.Data(ident[elf.EI_DATA]) {
	case elf.ELFDATA2LSB:
		bo = binary.LittleEndian
	case elf.ELFDATA2MSB:
		bo = binary.BigEndian
	default:
		return Info{}, fmt.Errorf("%w: unsupported ELF byte order %v", ErrFormat, elf.Data(ident[elf.EI_DATA]))
	}
	if elf.Version(ident[elf.EI_VERSION]) != elf.EV_CURRENT {
		return Info{}, fmt.Errorf("%w: unsupported ELF ident version %v", ErrFormat, elf.Version(ident[elf.EI_VERSION]))
	}

	var (
		machine   elf.Machine
		phoff     uint64
		shoff     uint64
		phentsize uint16
		phnum     uint64
		shentsize uint16
		shnum     uint64
		shstrndx  uint64
	)

	if class == elf.ELFCLASS32 {
		var hdr [elf32HdrSize]byte
		if err := readAtFull(r, hdr[:], 0); err != nil {
			return Info{}, fmt.Errorf("%w: read ELF32 header: %v", ErrFormat, err)
		}
		if bo.Uint32(hdr[20:24]) != uint32(elf.EV_CURRENT) {
			return Info{}, fmt.Errorf("%w: unsupported ELF32 version", ErrFormat)
		}
		machine = elf.Machine(bo.Uint16(hdr[18:20]))
		phoff = uint64(bo.Uint32(hdr[28:32]))
		shoff = uint64(bo.Uint32(hdr[32:36]))
		phentsize = bo.Uint16(hdr[42:44])
		phnum = uint64(bo.Uint16(hdr[44:46]))
		shentsize = bo.Uint16(hdr[46:48])
		shnum = uint64(bo.Uint16(hdr[48:50]))
		shstrndx = uint64(bo.Uint16(hdr[50:52]))
	} else {
		if size < elf64HdrSize {
			return Info{}, fmt.Errorf("%w: ELF64 file too small (%d bytes)", ErrFormat, size)
		}
		var hdr [elf64HdrSize]byte
		if err := readAtFull(r, hdr[:], 0); err != nil {
			return Info{}, fmt.Errorf("%w: read ELF64 header: %v", ErrFormat, err)
		}
		if bo.Uint32(hdr[20:24]) != uint32(elf.EV_CURRENT) {
			return Info{}, fmt.Errorf("%w: unsupported ELF64 version", ErrFormat)
		}
		machine = elf.Machine(bo.Uint16(hdr[18:20]))
		phoff = bo.Uint64(hdr[32:40])
		shoff = bo.Uint64(hdr[40:48])
		phentsize = bo.Uint16(hdr[54:56])
		phnum = uint64(bo.Uint16(hdr[56:58]))
		shentsize = bo.Uint16(hdr[58:60])
		shnum = uint64(bo.Uint16(hdr[60:62]))
		shstrndx = uint64(bo.Uint16(hdr[62:64]))
	}

	info := Info{
		Class:   class,
		Machine: machine,
	}

	// Validate section headers when present: reject SHF_COMPRESSED on loadable,
	// dynamic, or string-table sections (including shstrtab) and record section
	// metadata for fallback resolution when PT_DYNAMIC is absent.
	var (
		sections  []sectionMeta
		dynSecIdx = -1
	)
	if shoff != 0 {
		wantShent := uint16(elf32ShdrSize)
		if class == elf.ELFCLASS64 {
			wantShent = elf64ShdrSize
		}
		if shentsize < wantShent {
			return Info{}, fmt.Errorf("%w: ELF section header entry size %d < %d", ErrFormat, shentsize, wantShent)
		}
		if shnum == 0 || shstrndx == elfSHNXIndex {
			if !rangeOK(shoff, uint64(shentsize), fileSize) {
				return Info{}, fmt.Errorf("%w: ELF section 0 out of range", ErrFormat)
			}
			sec0Buf := make([]byte, shentsize)
			if err := readAtFull(r, sec0Buf, int64(shoff)); err != nil {
				return Info{}, fmt.Errorf("%w: read ELF section 0: %v", ErrFormat, err)
			}
			sec0 := parseSectionHeader(class, bo, sec0Buf)
			if shnum == 0 {
				shnum = sec0.size
			}
			if shstrndx == elfSHNXIndex {
				shstrndx = uint64(sec0.link)
			}
		}
		if shnum > maxSectionHeaders {
			return Info{}, fmt.Errorf("%w: ELF section count %d exceeds limit %d", ErrLimit, shnum, maxSectionHeaders)
		}
		if shnum > 0 {
			tableBytes := shnum * uint64(shentsize)
			if tableBytes > maxTableBytes {
				return Info{}, fmt.Errorf("%w: ELF section header table (%d bytes) exceeds %d-byte limit", ErrLimit, tableBytes, maxTableBytes)
			}
			if !rangeOK(shoff, tableBytes, fileSize) {
				return Info{}, fmt.Errorf("%w: ELF section header table out of range", ErrFormat)
			}
			rawShdrs := make([]byte, int(tableBytes))
			if err := readAtFull(r, rawShdrs, int64(shoff)); err != nil {
				return Info{}, fmt.Errorf("%w: read ELF section headers: %v", ErrFormat, err)
			}
			sections = make([]sectionMeta, int(shnum))
			for i := uint64(0); i < shnum; i++ {
				off := int(i) * int(shentsize)
				sec := parseSectionHeader(class, bo, rawShdrs[off:off+int(shentsize)])
				sections[i] = sec
				if sec.flags&elf.SHF_COMPRESSED != 0 {
					if sec.flags&elf.SHF_ALLOC != 0 ||
						sec.typ == elf.SHT_DYNAMIC ||
						sec.typ == elf.SHT_STRTAB ||
						i == shstrndx {
						return Info{}, fmt.Errorf("%w: compressed ELF section %d not allowed", ErrFormat, i)
					}
				}
				if sec.typ == elf.SHT_DYNAMIC && dynSecIdx < 0 {
					dynSecIdx = int(i)
				}
			}
		}
	}

	// Parse program headers when present.
	var (
		loads        []loadSeg
		hasPTDynamic bool
		ptDynOff     uint64
		ptDynSize    uint64
	)
	if phoff != 0 && phnum > 0 {
		if phnum > maxProgramHeaders {
			return Info{}, fmt.Errorf("%w: ELF program header count %d exceeds limit %d", ErrLimit, phnum, maxProgramHeaders)
		}
		wantPhent := uint16(elf32PhdrSize)
		if class == elf.ELFCLASS64 {
			wantPhent = elf64PhdrSize
		}
		if phentsize < wantPhent {
			return Info{}, fmt.Errorf("%w: ELF program header entry size %d < %d", ErrFormat, phentsize, wantPhent)
		}
		tableBytes := phnum * uint64(phentsize)
		if tableBytes > maxTableBytes {
			return Info{}, fmt.Errorf("%w: ELF program header table (%d bytes) exceeds %d-byte limit", ErrLimit, tableBytes, maxTableBytes)
		}
		if !rangeOK(phoff, tableBytes, fileSize) {
			return Info{}, fmt.Errorf("%w: ELF program header table out of range", ErrFormat)
		}
		rawPhdrs := make([]byte, int(tableBytes))
		if err := readAtFull(r, rawPhdrs, int64(phoff)); err != nil {
			return Info{}, fmt.Errorf("%w: read ELF program headers: %v", ErrFormat, err)
		}
		for i := uint64(0); i < phnum; i++ {
			off := int(i) * int(phentsize)
			entry := rawPhdrs[off : off+int(phentsize)]
			var (
				pType   elf.ProgType
				pOffset uint64
				pVaddr  uint64
				pFilesz uint64
			)
			if class == elf.ELFCLASS32 {
				pType = elf.ProgType(bo.Uint32(entry[0:4]))
				pOffset = uint64(bo.Uint32(entry[4:8]))
				pVaddr = uint64(bo.Uint32(entry[8:12]))
				pFilesz = uint64(bo.Uint32(entry[16:20]))
			} else {
				pType = elf.ProgType(bo.Uint32(entry[0:4]))
				pOffset = bo.Uint64(entry[8:16])
				pVaddr = bo.Uint64(entry[16:24])
				pFilesz = bo.Uint64(entry[32:40])
			}
			switch pType {
			case elf.PT_LOAD:
				loads = append(loads, loadSeg{
					vaddr:  pVaddr,
					offset: pOffset,
					filesz: pFilesz,
				})
			case elf.PT_DYNAMIC:
				if !hasPTDynamic {
					hasPTDynamic = true
					ptDynOff = pOffset
					ptDynSize = pFilesz
				}
			}
		}
	}

	if hasPTDynamic {
		needed, err := readNeededFromPTDynamic(r, fileSize, class, bo, ptDynOff, ptDynSize, loads, sections, maxNeeded)
		if err != nil {
			return Info{}, err
		}
		info.Needed = needed
		return info, nil
	}

	if dynSecIdx >= 0 {
		needed, err := readNeededFromSection(r, fileSize, class, bo, sections, dynSecIdx, maxNeeded)
		if err != nil {
			return Info{}, err
		}
		info.Needed = needed
		return info, nil
	}

	return info, nil
}

func parseSectionHeader(class elf.Class, bo binary.ByteOrder, b []byte) sectionMeta {
	if class == elf.ELFCLASS32 {
		return sectionMeta{
			typ:    elf.SectionType(bo.Uint32(b[4:8])),
			flags:  elf.SectionFlag(bo.Uint32(b[8:12])),
			addr:   uint64(bo.Uint32(b[12:16])),
			offset: uint64(bo.Uint32(b[16:20])),
			size:   uint64(bo.Uint32(b[20:24])),
			link:   bo.Uint32(b[24:28]),
		}
	}
	return sectionMeta{
		typ:    elf.SectionType(bo.Uint32(b[4:8])),
		flags:  elf.SectionFlag(bo.Uint64(b[8:16])),
		addr:   bo.Uint64(b[16:24]),
		offset: bo.Uint64(b[24:32]),
		size:   bo.Uint64(b[32:40]),
		link:   bo.Uint32(b[40:44]),
	}
}

func readNeededFromPTDynamic(
	r io.ReaderAt,
	fileSize uint64,
	class elf.Class,
	bo binary.ByteOrder,
	dynOff, dynSize uint64,
	loads []loadSeg,
	sections []sectionMeta,
	maxNeeded int,
) ([]string, error) {
	if dynSize == 0 {
		return nil, nil
	}
	if dynSize > maxTableBytes {
		return nil, fmt.Errorf("%w: ELF PT_DYNAMIC size %d exceeds %d-byte limit", ErrLimit, dynSize, maxTableBytes)
	}
	if !rangeOK(dynOff, dynSize, fileSize) {
		return nil, fmt.Errorf("%w: ELF PT_DYNAMIC out of range", ErrFormat)
	}
	dynBuf := make([]byte, int(dynSize))
	if err := readAtFull(r, dynBuf, int64(dynOff)); err != nil {
		return nil, fmt.Errorf("%w: read ELF PT_DYNAMIC: %v", ErrFormat, err)
	}

	neededOffs, strtabAddr, hasStrtab, strsz, hasStrsz, err := parseDynamicEntries(class, bo, dynBuf, maxNeeded)
	if err != nil {
		return nil, err
	}
	if len(neededOffs) == 0 {
		return nil, nil
	}
	if !hasStrtab || !hasStrsz || strsz == 0 {
		return nil, fmt.Errorf("%w: ELF PT_DYNAMIC missing DT_STRTAB/DT_STRSZ", ErrFormat)
	}
	if strsz > maxTableBytes {
		return nil, fmt.Errorf("%w: ELF DT_STRSZ %d exceeds %d-byte limit", ErrLimit, strsz, maxTableBytes)
	}

	strOff, ok := mapVaddrToOffset(strtabAddr, strsz, loads)
	if !ok {
		for _, sec := range sections {
			if sec.typ == elf.SHT_STRTAB && sec.addr == strtabAddr && sec.size >= strsz {
				if sec.flags&elf.SHF_COMPRESSED != 0 {
					return nil, fmt.Errorf("%w: compressed ELF dynamic string table not allowed", ErrFormat)
				}
				strOff = sec.offset
				ok = true
				break
			}
		}
	}
	if !ok || !rangeOK(strOff, strsz, fileSize) {
		return nil, fmt.Errorf("%w: ELF DT_STRTAB address %#x out of range", ErrFormat, strtabAddr)
	}

	strtab := make([]byte, int(strsz))
	if err := readAtFull(r, strtab, int64(strOff)); err != nil {
		return nil, fmt.Errorf("%w: read ELF DT_STRTAB: %v", ErrFormat, err)
	}
	return resolveStrings(strtab, neededOffs)
}

func readNeededFromSection(
	r io.ReaderAt,
	fileSize uint64,
	class elf.Class,
	bo binary.ByteOrder,
	sections []sectionMeta,
	dynIdx int,
	maxNeeded int,
) ([]string, error) {
	dynSec := sections[dynIdx]
	if dynSec.typ == elf.SHT_NOBITS || dynSec.size == 0 {
		return nil, nil
	}
	if dynSec.flags&elf.SHF_COMPRESSED != 0 {
		return nil, fmt.Errorf("%w: compressed ELF .dynamic section not allowed", ErrFormat)
	}
	if dynSec.size > maxTableBytes {
		return nil, fmt.Errorf("%w: ELF .dynamic section (%d bytes) exceeds %d-byte limit", ErrLimit, dynSec.size, maxTableBytes)
	}
	if !rangeOK(dynSec.offset, dynSec.size, fileSize) {
		return nil, fmt.Errorf("%w: ELF .dynamic section out of range", ErrFormat)
	}
	dynBuf := make([]byte, int(dynSec.size))
	if err := readAtFull(r, dynBuf, int64(dynSec.offset)); err != nil {
		return nil, fmt.Errorf("%w: read ELF .dynamic: %v", ErrFormat, err)
	}

	neededOffs, _, _, _, _, err := parseDynamicEntries(class, bo, dynBuf, maxNeeded)
	if err != nil {
		return nil, err
	}
	if len(neededOffs) == 0 {
		return nil, nil
	}

	if uint64(dynSec.link) >= uint64(len(sections)) {
		return nil, fmt.Errorf("%w: ELF .dynamic sh_link %d out of range", ErrFormat, dynSec.link)
	}
	strSec := sections[int(dynSec.link)]
	if strSec.typ != elf.SHT_STRTAB {
		return nil, fmt.Errorf("%w: ELF .dynamic linked section %d is not SHT_STRTAB", ErrFormat, dynSec.link)
	}
	if strSec.flags&elf.SHF_COMPRESSED != 0 {
		return nil, fmt.Errorf("%w: compressed ELF .dynstr section not allowed", ErrFormat)
	}
	if strSec.size == 0 {
		return nil, fmt.Errorf("%w: empty ELF .dynstr section", ErrFormat)
	}
	if strSec.size > maxTableBytes {
		return nil, fmt.Errorf("%w: ELF .dynstr section (%d bytes) exceeds %d-byte limit", ErrLimit, strSec.size, maxTableBytes)
	}
	if !rangeOK(strSec.offset, strSec.size, fileSize) {
		return nil, fmt.Errorf("%w: ELF .dynstr section out of range", ErrFormat)
	}

	strtab := make([]byte, int(strSec.size))
	if err := readAtFull(r, strtab, int64(strSec.offset)); err != nil {
		return nil, fmt.Errorf("%w: read ELF .dynstr: %v", ErrFormat, err)
	}
	return resolveStrings(strtab, neededOffs)
}

func parseDynamicEntries(
	class elf.Class,
	bo binary.ByteOrder,
	dynBuf []byte,
	maxNeeded int,
) (neededOffs []uint64, strtab uint64, hasStrtab bool, strsz uint64, hasStrsz bool, err error) {
	entSize := elf32DynSize
	if class == elf.ELFCLASS64 {
		entSize = elf64DynSize
	}
	for off := 0; off+entSize <= len(dynBuf); off += entSize {
		var (
			rawTag uint64
			val    uint64
		)
		if class == elf.ELFCLASS32 {
			rawTag = uint64(bo.Uint32(dynBuf[off : off+4]))
			val = uint64(bo.Uint32(dynBuf[off+4 : off+8]))
		} else {
			rawTag = bo.Uint64(dynBuf[off : off+8])
			val = bo.Uint64(dynBuf[off+8 : off+16])
		}
		if rawTag == uint64(elf.DT_NULL) {
			break
		}
		switch rawTag {
		case uint64(elf.DT_NEEDED):
			if len(neededOffs) >= maxNeeded {
				return nil, 0, false, 0, false, fmt.Errorf("%w: ELF DT_NEEDED count exceeds limit %d", ErrLimit, maxNeeded)
			}
			neededOffs = append(neededOffs, val)
		case uint64(elf.DT_STRTAB):
			strtab = val
			hasStrtab = true
		case uint64(elf.DT_STRSZ):
			strsz = val
			hasStrsz = true
		}
	}
	return neededOffs, strtab, hasStrtab, strsz, hasStrsz, nil
}

func mapVaddrToOffset(vaddr, length uint64, loads []loadSeg) (uint64, bool) {
	for _, seg := range loads {
		if vaddr < seg.vaddr {
			continue
		}
		delta := vaddr - seg.vaddr
		if delta > seg.filesz || length > seg.filesz-delta {
			continue
		}
		if seg.offset > ^uint64(0)-delta {
			continue
		}
		return seg.offset + delta, true
	}
	return 0, false
}

func resolveStrings(strtab []byte, offs []uint64) ([]string, error) {
	out := make([]string, 0, len(offs))
	for _, off := range offs {
		if off >= uint64(len(strtab)) {
			return nil, fmt.Errorf("%w: ELF DT_NEEDED string offset %d out of range", ErrFormat, off)
		}
		rest := strtab[int(off):]
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			return nil, fmt.Errorf("%w: unterminated ELF DT_NEEDED string at offset %d", ErrFormat, off)
		}
		if end > maxNameBytes {
			return nil, fmt.Errorf("%w: ELF DT_NEEDED name length %d exceeds limit %d", ErrLimit, end, maxNameBytes)
		}
		out = append(out, string(rest[:end]))
	}
	return out, nil
}

func rangeOK(off, length, fileSize uint64) bool {
	return off <= fileSize && length <= fileSize-off
}

func readAtFull(r io.ReaderAt, dst []byte, off int64) error {
	if len(dst) == 0 {
		return nil
	}
	n, err := r.ReadAt(dst, off)
	if n == len(dst) && (err == nil || err == io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}
