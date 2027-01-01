// Package extract reads the few files Amazon's wake word engine needs out of an owner's own Fire OS
// backup or Amazon update file, without the whole file ever being stored: an ext4 or SquashFS image, an
// Android sparse image, a block-based update (system.new.dat[.br] and system.transfer.list), an A/B
// payload.bin, or a TWRP tar backup. Everything it reads is untrusted input: every reader bounds what it
// allocates and reads by Limits, refuses what it does not understand with an error, and never panics.
//
// It only reads. What it finds goes through vendorwake.Adopt's checks before anything is kept.
package extract

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync"
)

// Limits bound what one extraction may cost. Readers check them before they allocate or read, not after.
// A zero-value Limits selects DefaultLimits. Negative values in any field are rejected with ErrLimit;
// in a non-zero Limits, explicit zero fields are honored (for example, MaxSymlinks: 0 forbids following
// symlinks).
type Limits struct {
	// MaxFileSize is the largest regular file a reader hands out.
	MaxFileSize int64
	// MaxDirEntries is the most entries one directory may list.
	MaxDirEntries int
	// MaxDepth is the most path components a lookup may walk, symlinks followed included.
	MaxDepth int
	// MaxSymlinks is the most symlinks one lookup may follow.
	MaxSymlinks int
	// MaxMetadata is the most bytes a reader may hold for metadata at once (inode tables, directory
	// blocks, extent trees, chunk tables, manifests, caches).
	MaxMetadata int64
	// MaxReadBytes is the most bytes a reader may read from its source in total; a CountingReaderAt
	// enforces it.
	MaxReadBytes int64
}

// DefaultLimits suit a Fire OS system partition on a unit with about 1 GB of RAM.
func DefaultLimits() Limits {
	return Limits{
		MaxFileSize:   64 << 20,
		MaxDirEntries: 20000,
		MaxDepth:      40,
		MaxSymlinks:   8,
		MaxMetadata:   64 << 20,
		MaxReadBytes:  20 << 30,
	}
}

// normalizeExtractLimits applies DefaultLimits when lim is completely zero, rejects any negative
// field with ErrLimit, and otherwise preserves explicit zero fields.
func normalizeExtractLimits(lim Limits) (Limits, error) {
	if lim == (Limits{}) {
		return DefaultLimits(), nil
	}
	if lim.MaxFileSize < 0 || lim.MaxDirEntries < 0 || lim.MaxDepth < 0 ||
		lim.MaxSymlinks < 0 || lim.MaxMetadata < 0 || lim.MaxReadBytes < 0 {
		return Limits{}, fmt.Errorf("%w: negative limit", ErrLimit)
	}
	return lim, nil
}

// Entry is one name in a tree. Mode carries the type bits (fs.ModeDir, fs.ModeSymlink, regular) and the
// permission bits; Size is the file's length, or the link target's length for a symlink.
type Entry struct {
	Name string
	Mode fs.FileMode
	Size int64
}

// FS is a read-only file tree. Paths are slash-separated and relative to the tree's root ("lib/libc.so",
// "" or "." for the root). Lstat and Readlink do not follow a final symlink; Open and ReadDir follow
// symlinks in every component, within Limits.MaxSymlinks, and never leave the tree (an absolute target
// is taken from the tree's root).
type FS interface {
	Lstat(path string) (Entry, error)
	ReadDir(path string) ([]Entry, error)
	Readlink(path string) (string, error)
	// Open returns a regular file's contents. The reader stops at the file's size.
	Open(path string) (io.Reader, error)
}

var (
	// ErrFormat is a file that is not what its reader expects, or is damaged.
	ErrFormat = errors.New("extract: not a valid file of this kind")
	// ErrUnsupported is a valid file using a feature these readers do not handle.
	ErrUnsupported = errors.New("extract: a feature this reader does not handle")
	// ErrLimit is a file that would take more than Limits allow.
	ErrLimit = errors.New("extract: over a limit")
	// ErrNotFound is a path that is not in the tree.
	ErrNotFound = fs.ErrNotExist
)

// CountingReaderAt wraps an io.ReaderAt and fails with ErrLimit once more than Max bytes have been read
// through it in total. It is safe for concurrent ReadAt calls.
type CountingReaderAt struct {
	mu   sync.Mutex
	R    io.ReaderAt
	Max  int64
	Read int64
}

func (c *CountingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if c == nil || c.R == nil {
		return 0, ErrFormat
	}
	need := int64(len(p))
	c.mu.Lock()
	if c.Max < 0 || c.Read < 0 || c.Read > c.Max || need > c.Max-c.Read {
		c.mu.Unlock()
		return 0, ErrLimit
	}
	c.Read += need
	c.mu.Unlock()

	n, err := c.R.ReadAt(p, off)
	got := int64(n)
	if got < 0 {
		got = 0
	}
	if got > need {
		got = need
	}
	if short := need - got; short > 0 {
		c.mu.Lock()
		c.Read -= short
		if c.Read < 0 {
			c.Read = 0
		}
		c.mu.Unlock()
	}
	return n, err
}
