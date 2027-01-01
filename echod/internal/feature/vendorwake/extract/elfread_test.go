package extract

import (
	"debug/elf"
	"encoding/binary"
	"errors"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/elfread"
)

func TestInspectELFErrorWrapping(t *testing.T) {
	base := stageTestBuildARM32ELF([]string{"libc.so", "libm.so"}, 0)

	info, err := InspectELFBytes(base, 64)
	if err != nil {
		t.Fatalf("InspectELFBytes(valid): %v", err)
	}
	if !slices.Equal(info.Needed, []string{"libc.so", "libm.so"}) {
		t.Fatalf("Needed = %v, want [libc.so libm.so]", info.Needed)
	}

	t.Run("SHF_COMPRESSED maps to extract.ErrFormat", func(t *testing.T) {
		mal := append([]byte(nil), base...)
		shoff := int(binary.LittleEndian.Uint32(mal[32:36]))
		flagsOff := shoff + 40 + 8 // section 1 (.dynstr) sh_flags
		binary.LittleEndian.PutUint32(mal[flagsOff:flagsOff+4], uint32(elf.SHF_COMPRESSED))

		_, err := InspectELFBytes(mal, 64)
		if !errors.Is(err, ErrFormat) || !errors.Is(err, elfread.ErrFormat) {
			t.Fatalf("err = %v, want both extract.ErrFormat and elfread.ErrFormat", err)
		}
	})

	t.Run("DT_NEEDED limit maps to extract.ErrLimit", func(t *testing.T) {
		_, err := InspectELFBytes(base, 1)
		if !errors.Is(err, ErrLimit) || !errors.Is(err, elfread.ErrLimit) {
			t.Fatalf("err = %v, want both extract.ErrLimit and elfread.ErrLimit", err)
		}
	})
}
