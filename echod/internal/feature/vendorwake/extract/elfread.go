package extract

import (
	"errors"
	"fmt"
	"io"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/elfread"
)

// ELFInfo holds the ELF header fields and DT_NEEDED library names parsed by
// the bounded ELF32/ELF64 reader.
type ELFInfo = elfread.Info

// InspectELFFile parses an ELF32 or ELF64 file on disk via elfread and maps
// elfread sentinels onto extract.ErrFormat / extract.ErrLimit.
func InspectELFFile(filePath string, maxNeeded int) (ELFInfo, error) {
	info, err := elfread.InspectFile(filePath, maxNeeded)
	if err != nil {
		return ELFInfo{}, wrapELFReadErr(err)
	}
	return info, nil
}

// InspectELFBytes parses an in-memory ELF32 or ELF64 image via elfread and maps
// elfread sentinels onto extract.ErrFormat / extract.ErrLimit.
func InspectELFBytes(data []byte, maxNeeded int) (ELFInfo, error) {
	info, err := elfread.InspectBytes(data, maxNeeded)
	if err != nil {
		return ELFInfo{}, wrapELFReadErr(err)
	}
	return info, nil
}

// ParseELF parses an ELF32/ELF64 image from r via elfread and maps elfread
// sentinels onto extract.ErrFormat / extract.ErrLimit.
func ParseELF(r io.ReaderAt, size int64, maxNeeded int) (ELFInfo, error) {
	info, err := elfread.Parse(r, size, maxNeeded)
	if err != nil {
		return ELFInfo{}, wrapELFReadErr(err)
	}
	return info, nil
}

func wrapELFReadErr(err error) error {
	if errors.Is(err, elfread.ErrLimit) {
		return fmt.Errorf("%w: %w", ErrLimit, err)
	}
	if errors.Is(err, elfread.ErrFormat) {
		return fmt.Errorf("%w: %w", ErrFormat, err)
	}
	return err
}
