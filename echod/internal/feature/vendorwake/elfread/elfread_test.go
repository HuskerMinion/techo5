package elfread

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// buildELFWithPTDynamic builds a valid ELF32 or ELF64 binary with PT_LOAD and
// PT_DYNAMIC (DT_STRTAB, DT_STRSZ, DT_NEEDED) and no section headers.
func buildELFWithPTDynamic(class elf.Class, bo binary.ByteOrder, machine elf.Machine, needed []string) []byte {
	var strtab bytes.Buffer
	strtab.WriteByte(0)
	offs := make([]uint64, len(needed))
	for i, s := range needed {
		offs[i] = uint64(strtab.Len())
		strtab.WriteString(s)
		strtab.WriteByte(0)
	}

	var (
		ehdrSize  uint64
		phdrSize  uint64
		dynEntSz  uint64
		vaddrBase uint64 = 0x10000
	)
	if class == elf.ELFCLASS32 {
		ehdrSize = elf32HdrSize
		phdrSize = elf32PhdrSize
		dynEntSz = elf32DynSize
	} else {
		ehdrSize = elf64HdrSize
		phdrSize = elf64PhdrSize
		dynEntSz = elf64DynSize
	}

	phoff := ehdrSize
	strOff := phoff + 2*phdrSize
	dynOff := (strOff + uint64(strtab.Len()) + 7) &^ 7

	// Entries: DT_STRTAB, DT_STRSZ, N x DT_NEEDED, DT_NULL.
	dynCount := uint64(len(needed) + 3)
	dynSize := dynCount * dynEntSz
	total := dynOff + dynSize

	buf := make([]byte, int(total))
	copy(buf[0:4], "\x7fELF")
	buf[elf.EI_CLASS] = byte(class)
	if bo == binary.LittleEndian {
		buf[elf.EI_DATA] = byte(elf.ELFDATA2LSB)
	} else {
		buf[elf.EI_DATA] = byte(elf.ELFDATA2MSB)
	}
	buf[elf.EI_VERSION] = byte(elf.EV_CURRENT)
	bo.PutUint16(buf[16:18], uint16(elf.ET_DYN))
	bo.PutUint16(buf[18:20], uint16(machine))
	bo.PutUint32(buf[20:24], uint32(elf.EV_CURRENT))

	if class == elf.ELFCLASS32 {
		bo.PutUint32(buf[28:32], uint32(phoff))
		bo.PutUint16(buf[40:42], uint16(ehdrSize))
		bo.PutUint16(buf[42:44], uint16(phdrSize))
		bo.PutUint16(buf[44:46], 2)
		// Phdr 0: PT_LOAD covering the whole file at vaddrBase.
		p0 := buf[phoff : phoff+phdrSize]
		bo.PutUint32(p0[0:4], uint32(elf.PT_LOAD))
		bo.PutUint32(p0[4:8], 0)
		bo.PutUint32(p0[8:12], uint32(vaddrBase))
		bo.PutUint32(p0[16:20], uint32(total))
		bo.PutUint32(p0[20:24], uint32(total))
		// Phdr 1: PT_DYNAMIC.
		p1 := buf[phoff+phdrSize : phoff+2*phdrSize]
		bo.PutUint32(p1[0:4], uint32(elf.PT_DYNAMIC))
		bo.PutUint32(p1[4:8], uint32(dynOff))
		bo.PutUint32(p1[8:12], uint32(vaddrBase+dynOff))
		bo.PutUint32(p1[16:20], uint32(dynSize))
		bo.PutUint32(p1[20:24], uint32(dynSize))
	} else {
		bo.PutUint64(buf[32:40], phoff)
		bo.PutUint16(buf[52:54], uint16(ehdrSize))
		bo.PutUint16(buf[54:56], uint16(phdrSize))
		bo.PutUint16(buf[56:58], 2)
		// Phdr 0: PT_LOAD.
		p0 := buf[phoff : phoff+phdrSize]
		bo.PutUint32(p0[0:4], uint32(elf.PT_LOAD))
		bo.PutUint64(p0[8:16], 0)
		bo.PutUint64(p0[16:24], vaddrBase)
		bo.PutUint64(p0[32:40], total)
		bo.PutUint64(p0[40:48], total)
		// Phdr 1: PT_DYNAMIC.
		p1 := buf[phoff+phdrSize : phoff+2*phdrSize]
		bo.PutUint32(p1[0:4], uint32(elf.PT_DYNAMIC))
		bo.PutUint64(p1[8:16], dynOff)
		bo.PutUint64(p1[16:24], vaddrBase+dynOff)
		bo.PutUint64(p1[32:40], dynSize)
		bo.PutUint64(p1[40:48], dynSize)
	}

	copy(buf[strOff:], strtab.Bytes())

	writeDyn := func(idx uint64, tag elf.DynTag, val uint64) {
		p := buf[dynOff+idx*dynEntSz:]
		if class == elf.ELFCLASS32 {
			bo.PutUint32(p[0:4], uint32(tag))
			bo.PutUint32(p[4:8], uint32(val))
		} else {
			bo.PutUint64(p[0:8], uint64(tag))
			bo.PutUint64(p[8:16], val)
		}
	}

	var idx uint64
	writeDyn(idx, elf.DT_STRTAB, vaddrBase+strOff)
	idx++
	writeDyn(idx, elf.DT_STRSZ, uint64(strtab.Len()))
	idx++
	for _, o := range offs {
		writeDyn(idx, elf.DT_NEEDED, o)
		idx++
	}
	writeDyn(idx, elf.DT_NULL, 0)
	return buf
}

// buildSectionOnlyELF builds a valid ELF32 or ELF64 binary with .dynstr,
// .dynamic, and .shstrtab sections and no program headers.
func buildSectionOnlyELF(class elf.Class, bo binary.ByteOrder, machine elf.Machine, needed []string) []byte {
	shstrtab := []byte("\x00.dynstr\x00.dynamic\x00.shstrtab\x00")

	var dynstr bytes.Buffer
	dynstr.WriteByte(0)
	offs := make([]uint64, len(needed))
	for i, s := range needed {
		offs[i] = uint64(dynstr.Len())
		dynstr.WriteString(s)
		dynstr.WriteByte(0)
	}

	var (
		ehdrSize uint64
		shdrSize uint64
		dynEntSz uint64
	)
	if class == elf.ELFCLASS32 {
		ehdrSize = elf32HdrSize
		shdrSize = elf32ShdrSize
		dynEntSz = elf32DynSize
	} else {
		ehdrSize = elf64HdrSize
		shdrSize = elf64ShdrSize
		dynEntSz = elf64DynSize
	}

	dynSize := uint64(len(needed)+1) * dynEntSz
	dynstrOff := ehdrSize
	dynamicOff := (dynstrOff + uint64(dynstr.Len()) + 7) &^ 7
	shstrOff := dynamicOff + dynSize
	shoff := (shstrOff + uint64(len(shstrtab)) + 7) &^ 7
	total := shoff + 4*shdrSize

	buf := make([]byte, int(total))
	copy(buf[0:4], "\x7fELF")
	buf[elf.EI_CLASS] = byte(class)
	if bo == binary.LittleEndian {
		buf[elf.EI_DATA] = byte(elf.ELFDATA2LSB)
	} else {
		buf[elf.EI_DATA] = byte(elf.ELFDATA2MSB)
	}
	buf[elf.EI_VERSION] = byte(elf.EV_CURRENT)
	bo.PutUint16(buf[16:18], uint16(elf.ET_DYN))
	bo.PutUint16(buf[18:20], uint16(machine))
	bo.PutUint32(buf[20:24], uint32(elf.EV_CURRENT))

	if class == elf.ELFCLASS32 {
		bo.PutUint32(buf[32:36], uint32(shoff))
		bo.PutUint16(buf[40:42], uint16(ehdrSize))
		bo.PutUint16(buf[46:48], uint16(shdrSize))
		bo.PutUint16(buf[48:50], 4)
		bo.PutUint16(buf[50:52], 3)
	} else {
		bo.PutUint64(buf[40:48], shoff)
		bo.PutUint16(buf[52:54], uint16(ehdrSize))
		bo.PutUint16(buf[58:60], uint16(shdrSize))
		bo.PutUint16(buf[60:62], 4)
		bo.PutUint16(buf[62:64], 3)
	}

	copy(buf[dynstrOff:], dynstr.Bytes())
	for i, o := range offs {
		p := buf[dynamicOff+uint64(i)*dynEntSz:]
		if class == elf.ELFCLASS32 {
			bo.PutUint32(p[0:4], uint32(elf.DT_NEEDED))
			bo.PutUint32(p[4:8], uint32(o))
		} else {
			bo.PutUint64(p[0:8], uint64(elf.DT_NEEDED))
			bo.PutUint64(p[8:16], o)
		}
	}
	copy(buf[shstrOff:], shstrtab)

	writeShdr := func(idx uint64, nameOff uint32, typ elf.SectionType, off, size uint64, link uint32, entsize uint64) {
		p := buf[shoff+idx*shdrSize:]
		bo.PutUint32(p[0:4], nameOff)
		bo.PutUint32(p[4:8], uint32(typ))
		if class == elf.ELFCLASS32 {
			bo.PutUint32(p[16:20], uint32(off))
			bo.PutUint32(p[20:24], uint32(size))
			bo.PutUint32(p[24:28], link)
			bo.PutUint32(p[32:36], 4)
			bo.PutUint32(p[36:40], uint32(entsize))
		} else {
			bo.PutUint64(p[24:32], off)
			bo.PutUint64(p[32:40], size)
			bo.PutUint32(p[40:44], link)
			bo.PutUint64(p[48:56], 8)
			bo.PutUint64(p[56:64], entsize)
		}
	}

	writeShdr(1, 1, elf.SHT_STRTAB, dynstrOff, uint64(dynstr.Len()), 0, 0)
	writeShdr(2, 9, elf.SHT_DYNAMIC, dynamicOff, dynSize, 1, dynEntSz)
	writeShdr(3, 18, elf.SHT_STRTAB, shstrOff, uint64(len(shstrtab)), 0, 0)
	return buf
}

func TestParseProgramHeaders(t *testing.T) {
	want := []string{"libc.so", "libm.so", "liblog.so"}

	cases := []struct {
		name    string
		class   elf.Class
		bo      binary.ByteOrder
		machine elf.Machine
	}{
		{"ELF32 LE ARM", elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM},
		{"ELF64 LE AARCH64", elf.ELFCLASS64, binary.LittleEndian, elf.EM_AARCH64},
		{"ELF32 BE ARM", elf.ELFCLASS32, binary.BigEndian, elf.EM_ARM},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := buildELFWithPTDynamic(tc.class, tc.bo, tc.machine, want)
			info, err := InspectBytes(raw, 64)
			if err != nil {
				t.Fatalf("InspectBytes: %v", err)
			}
			if info.Class != tc.class || info.Machine != tc.machine {
				t.Fatalf("got class=%v machine=%v, want %v/%v", info.Class, info.Machine, tc.class, tc.machine)
			}
			if !slices.Equal(info.Needed, want) {
				t.Fatalf("Needed = %v, want %v", info.Needed, want)
			}
		})
	}
}

func TestParseSectionHeaderFallback(t *testing.T) {
	want := []string{"libc.so", "libdl.so"}

	cases := []struct {
		name    string
		class   elf.Class
		bo      binary.ByteOrder
		machine elf.Machine
	}{
		{"ELF32 LE ARM", elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM},
		{"ELF64 LE AARCH64", elf.ELFCLASS64, binary.LittleEndian, elf.EM_AARCH64},
		{"ELF64 BE AARCH64", elf.ELFCLASS64, binary.BigEndian, elf.EM_AARCH64},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := buildSectionOnlyELF(tc.class, tc.bo, tc.machine, want)
			info, err := InspectBytes(raw, 64)
			if err != nil {
				t.Fatalf("InspectBytes: %v", err)
			}
			if info.Class != tc.class || info.Machine != tc.machine {
				t.Fatalf("got class=%v machine=%v, want %v/%v", info.Class, info.Machine, tc.class, tc.machine)
			}
			if !slices.Equal(info.Needed, want) {
				t.Fatalf("Needed = %v, want %v", info.Needed, want)
			}
		})
	}
}

func TestParseRejectsSHFCompressed(t *testing.T) {
	// Mark each sensitive section with SHF_COMPRESSED (0x800). The parser must
	// refuse immediately without attempting any decompression.
	base := buildSectionOnlyELF(elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM, []string{"libc.so"})
	shoff := int(binary.LittleEndian.Uint32(base[32:36]))

	for _, tc := range []struct {
		name   string
		secIdx int
		flags  elf.SectionFlag
	}{
		{"compressed .dynstr", 1, elf.SHF_COMPRESSED},
		{"compressed .dynamic", 2, elf.SHF_COMPRESSED},
		{"compressed .shstrtab", 3, elf.SHF_COMPRESSED},
		{"compressed alloc section", 1, elf.SHF_ALLOC | elf.SHF_COMPRESSED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mal := append([]byte(nil), base...)
			flagsOff := shoff + tc.secIdx*elf32ShdrSize + 8
			binary.LittleEndian.PutUint32(mal[flagsOff:flagsOff+4], uint32(tc.flags))

			_, err := InspectBytes(mal, 64)
			if !errors.Is(err, ErrFormat) {
				t.Fatalf("InspectBytes(%s) err = %v, want ErrFormat", tc.name, err)
			}
		})
	}
}

func TestParseRejectsOversizeTablesAndHeaders(t *testing.T) {
	t.Run("DT_STRSZ exceeds cap", func(t *testing.T) {
		raw := buildELFWithPTDynamic(elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM, []string{"libc.so"})
		phoff := elf32HdrSize
		dynOff := int(binary.LittleEndian.Uint32(raw[phoff+elf32PhdrSize+4 : phoff+elf32PhdrSize+8]))
		binary.LittleEndian.PutUint32(raw[dynOff+elf32DynSize+4:dynOff+elf32DynSize+8], uint32(maxTableBytes+1))

		_, err := InspectBytes(raw, 64)
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("err = %v, want ErrLimit", err)
		}
	})

	t.Run("PT_DYNAMIC exceeds cap", func(t *testing.T) {
		raw := buildELFWithPTDynamic(elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM, []string{"libc.so"})
		phoff := elf32HdrSize
		binary.LittleEndian.PutUint32(raw[phoff+elf32PhdrSize+16:phoff+elf32PhdrSize+20], uint32(maxTableBytes+8))

		_, err := InspectBytes(raw, 64)
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("err = %v, want ErrLimit", err)
		}
	})

	t.Run("excessive program headers", func(t *testing.T) {
		raw := buildELFWithPTDynamic(elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM, nil)
		binary.LittleEndian.PutUint16(raw[44:46], uint16(maxProgramHeaders+1))

		_, err := InspectBytes(raw, 64)
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("err = %v, want ErrLimit", err)
		}
	})

	t.Run("excessive section headers", func(t *testing.T) {
		raw := buildSectionOnlyELF(elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM, nil)
		binary.LittleEndian.PutUint16(raw[48:50], uint16(maxSectionHeaders+1))

		_, err := InspectBytes(raw, 64)
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("err = %v, want ErrLimit", err)
		}
	})

	t.Run("DT_NEEDED count exceeds maxNeeded", func(t *testing.T) {
		raw := buildELFWithPTDynamic(elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM, []string{"a.so", "b.so", "c.so"})
		_, err := InspectBytes(raw, 2)
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("err = %v, want ErrLimit", err)
		}
	})

	t.Run("high-bit sh_link rejected safely", func(t *testing.T) {
		raw := buildSectionOnlyELF(elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM, []string{"libc.so"})
		shoff := int(binary.LittleEndian.Uint32(raw[32:36]))
		linkOff := shoff + 2*elf32ShdrSize + 24
		binary.LittleEndian.PutUint32(raw[linkOff:linkOff+4], 0xffffffff)

		_, err := InspectBytes(raw, 64)
		if !errors.Is(err, ErrFormat) {
			t.Fatalf("err = %v, want ErrFormat", err)
		}
	})
}

func TestInspectFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "libtest.so")
	raw := buildELFWithPTDynamic(elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM, []string{"libc.so"})
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write ELF: %v", err)
	}

	info, err := InspectFile(path, 64)
	if err != nil {
		t.Fatalf("InspectFile: %v", err)
	}
	if info.Class != elf.ELFCLASS32 || info.Machine != elf.EM_ARM {
		t.Fatalf("got class=%v machine=%v, want ELFCLASS32/EM_ARM", info.Class, info.Machine)
	}
	if !slices.Equal(info.Needed, []string{"libc.so"}) {
		t.Fatalf("Needed = %v, want [libc.so]", info.Needed)
	}

	if _, err := InspectFile(dir, 64); !errors.Is(err, ErrFormat) {
		t.Fatalf("InspectFile(dir) err = %v, want ErrFormat", err)
	}
}

func TestParseELF64HighBitDynTagsNotTruncated(t *testing.T) {
	// Build an ELF64 PT_DYNAMIC binary containing two entries whose upper 32
	// bits are non-zero while their low 32 bits collide with DT_NULL (0) and
	// DT_NEEDED (1). On 32-bit architectures, truncating uint64 d_tag to int
	// would either terminate early or fabricate a bogus DT_NEEDED entry.
	raw := buildELFWithPTDynamic(elf.ELFCLASS64, binary.LittleEndian, elf.EM_AARCH64, []string{"bogus.so", "skip.so", "libc.so"})
	phoff := elf64HdrSize
	dynOff := int(binary.LittleEndian.Uint64(raw[phoff+elf64PhdrSize+8 : phoff+elf64PhdrSize+16]))
	// Entry 2 was DT_NEEDED("bogus.so"); change tag to 0x1_0000_0000 (low 32 bits == DT_NULL).
	binary.LittleEndian.PutUint64(raw[dynOff+2*elf64DynSize:dynOff+2*elf64DynSize+8], 0x100000000)
	// Entry 3 was DT_NEEDED("skip.so"); change tag to 0x1_0000_0001 (low 32 bits == DT_NEEDED).
	binary.LittleEndian.PutUint64(raw[dynOff+3*elf64DynSize:dynOff+3*elf64DynSize+8], 0x100000001)

	info, err := InspectBytes(raw, 64)
	if err != nil {
		t.Fatalf("InspectBytes: %v", err)
	}
	if want := []string{"libc.so"}; !slices.Equal(info.Needed, want) {
		t.Fatalf("Needed = %v, want %v (high-bit ELF64 tags must not truncate to DT_NULL/DT_NEEDED)", info.Needed, want)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(buildELFWithPTDynamic(elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM, []string{"libc.so", "libm.so"}))
	f.Add(buildELFWithPTDynamic(elf.ELFCLASS64, binary.LittleEndian, elf.EM_AARCH64, []string{"libc.so"}))
	f.Add(buildELFWithPTDynamic(elf.ELFCLASS32, binary.BigEndian, elf.EM_ARM, []string{"libc.so"}))
	f.Add(buildSectionOnlyELF(elf.ELFCLASS32, binary.LittleEndian, elf.EM_ARM, []string{"libc.so"}))
	f.Add(buildSectionOnlyELF(elf.ELFCLASS64, binary.LittleEndian, elf.EM_AARCH64, []string{"libc.so"}))
	f.Add([]byte("\x7fELF\x01\x01\x01"))
	f.Add([]byte("not an elf"))

	f.Fuzz(func(t *testing.T, data []byte) {
		const maxNeeded = 64
		info, err := InspectBytes(data, maxNeeded)
		if err != nil {
			return
		}
		if info.Class != elf.ELFCLASS32 && info.Class != elf.ELFCLASS64 {
			t.Fatalf("unexpected ELF class %v", info.Class)
		}
		if len(info.Needed) > maxNeeded {
			t.Fatalf("Needed len %d exceeds cap %d", len(info.Needed), maxNeeded)
		}
		for _, name := range info.Needed {
			if len(name) > maxNameBytes {
				t.Fatalf("DT_NEEDED name len %d exceeds cap %d", len(name), maxNameBytes)
			}
			if strings.ContainsRune(name, 0) {
				t.Fatalf("DT_NEEDED name %q contains NUL", name)
			}
		}
	})
}
