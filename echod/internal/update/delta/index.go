// Package delta builds a root filesystem slot from a release's per-file pack and its index rather than
// from the whole tarball: only the files a unit does not already have are downloaded, and the ones it
// has are hard linked from the running slot (under /usr, /lib, /bin and /sbin) or copied from it.
//
// A release publishes, per board key, the rootfs tarball as before and two more files written from it by
// cmd/mkpack: the pack (each regular file compressed alone with zstd, one after another) and the index
// (one record per entry of the tree, gzip-compressed). The index is believed only through its sha256 in
// the signed manifest, every blob in the pack only through its sha256 in the index, and every file built
// only through its content sha256 in the index. Nothing is decompressed before its blob's hash matches,
// and the slot is switched to only once the whole tree has been checked against the index.
//
// The format and the builder that makes it live here, with the device side, so the release tooling and
// the daemon read one definition. Everything here builds on Windows too (cmd/mkpack and cmd/mkmanifest
// run on the owner's computer); what needs a Linux stat lives in the _linux files.
package delta

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Format is the index format this code writes and reads. A later format that only adds fields to an
// entry keeps this number: unknown fields are ignored, as they cannot change what is built.
const Format = 1

// Entry types.
const (
	TypeDir      = "d"
	TypeFile     = "f"
	TypeSymlink  = "l"
	TypeHardlink = "h" // another name for a regular file of the same tree (Link names it)
)

// Limits on what an index may describe. They are far above any TECHO5 rootfs (about 1,800 entries and
// 100 MB) and far below what would hurt a unit with 350 MB of memory and a couple of gigabytes of flash.
const (
	MaxIndexGz   = 4 << 20   // the compressed index, as the manifest gives its size
	MaxIndexRaw  = 16 << 20  // the index once decompressed
	MaxEntries   = 50_000    // entries in one tree
	MaxPath      = 1024      // bytes in one path
	MaxLink      = 1024      // bytes in one symlink target
	MaxFileSize  = 256 << 20 // one regular file
	MaxTreeBytes = 1 << 30   // all regular files together
	maxLine      = 8 << 10   // one record of the index
	maxID        = 1<<31 - 1 // uid and gid
)

// TmpSuffix is what a file being written carries until it is whole and proved, and spoolSuffix what a
// blob waiting to be hashed carries. No entry may have tmpMark anywhere in its path, so neither name can
// be an entry's or another entry's temporary name.
const (
	tmpMark     = ".t5delta-"
	TmpSuffix   = tmpMark + "tmp"
	spoolSuffix = tmpMark + "blob"
)

// Header is the first record of an index.
type Header struct {
	Format        int    `json:"format"`
	Version       string `json:"version"`
	Board         string `json:"board"`
	TarballSHA256 string `json:"tarball_sha256"`
	PackSHA256    string `json:"pack_sha256"`
	PackSize      int64  `json:"pack_size"`
	Entries       int    `json:"entries"`
}

// Entry is one record of an index: a directory, a regular file, a symlink, or a second name for a
// regular file. Mode holds the permission bits only (07777), as tar writes them.
type Entry struct {
	Path   string `json:"path"`
	Type   string `json:"type"`
	Mode   uint32 `json:"mode"`
	UID    int    `json:"uid"`
	GID    int    `json:"gid"`
	Size   int64  `json:"size,omitempty"`
	SHA256 string `json:"sha256,omitempty"` // content of a regular file
	Link   string `json:"link,omitempty"`   // a symlink's target, or a hard link's file
	Offset int64  `json:"offset,omitempty"` // the blob in the pack
	Length int64  `json:"length,omitempty"`
	Blob   string `json:"blob,omitempty"` // sha256 of the compressed blob
}

// Index is a parsed, checked index: entries in path order.
type Index struct {
	Header
	Entries []Entry
}

// EmptySHA256 is the sha256 of no bytes: an empty regular file has no blob.
var EmptySHA256 = sum(nil)

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Encode writes the index as the release publishes it, before gzip: the header, then one JSON record per
// entry, each on its own line. The same index always encodes to the same bytes.
func (x *Index) Encode() []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	h := x.Header
	h.Entries = len(x.Entries)
	enc.Encode(h)
	for _, e := range x.Entries {
		enc.Encode(e)
	}
	return b.Bytes()
}

// Gzip compresses an encoded index the same way every time: no name, no time, the best level.
func Gzip(raw []byte) []byte {
	var b bytes.Buffer
	w, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	w.Write(raw)
	w.Close()
	return b.Bytes()
}

// Gunzip reads a compressed index, refusing more than MaxIndexRaw bytes once decompressed.
func Gunzip(gz []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, fmt.Errorf("delta: the index is not gzip data: %w", err)
	}
	raw, err := io.ReadAll(io.LimitReader(r, MaxIndexRaw+1))
	if err != nil {
		return nil, fmt.Errorf("delta: reading the index: %w", err)
	}
	if len(raw) > MaxIndexRaw {
		return nil, fmt.Errorf("delta: the index is larger than %d bytes once decompressed", MaxIndexRaw)
	}
	return raw, nil
}

// ParseGz is Gunzip and Parse.
func ParseGz(gz []byte) (*Index, error) {
	if len(gz) > MaxIndexGz {
		return nil, fmt.Errorf("delta: the index is larger than %d bytes", MaxIndexGz)
	}
	raw, err := Gunzip(gz)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// Parse reads and checks an encoded index. Everything the builder relies on is checked here, so a
// parsed index can be trusted to describe a tree inside one directory: relative paths with no "." or
// ".." parts, each once and in byte order, every parent a directory of the index, every hard link to a
// regular file of the index, every blob inside the pack, and sizes and counts within the limits.
func Parse(raw []byte) (*Index, error) {
	if len(raw) > MaxIndexRaw {
		return nil, fmt.Errorf("delta: the index is larger than %d bytes", MaxIndexRaw)
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 4096), maxLine)
	var x Index
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return nil, fmt.Errorf("delta: reading the index header: %w", err)
		}
		return nil, errors.New("delta: the index is empty")
	}
	if err := json.Unmarshal(sc.Bytes(), &x.Header); err != nil {
		return nil, fmt.Errorf("delta: the index header: %w", err)
	}
	h := x.Header
	switch {
	case h.Format != Format:
		return nil, fmt.Errorf("delta: index format %d, this build reads %d", h.Format, Format)
	case h.Version == "" || h.Board == "":
		return nil, errors.New("delta: the index names no version or board")
	case !usableHash(h.TarballSHA256) || !usableHash(h.PackSHA256):
		return nil, errors.New("delta: the index header has no usable tarball or pack sha256")
	case h.PackSize < 0:
		return nil, errors.New("delta: the index gives a negative pack size")
	case h.Entries < 0 || h.Entries > MaxEntries:
		return nil, fmt.Errorf("delta: the index has %d entries, more than %d", h.Entries, MaxEntries)
	}
	types := make(map[string]string, h.Entries)
	blobs := map[int64]Entry{}
	var total int64
	prev := ""
	for sc.Scan() {
		if len(x.Entries) >= h.Entries {
			return nil, fmt.Errorf("delta: the index has more entries than the %d its header says", h.Entries)
		}
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("delta: index entry %d: %w", len(x.Entries)+1, err)
		}
		if err := ValidPath(e.Path); err != nil {
			return nil, err
		}
		if e.Path == SumsFile {
			return nil, fmt.Errorf("delta: the index names %s, which the build writes itself once the tree is proved", SumsFile)
		}
		if len(x.Entries) > 0 && e.Path <= prev {
			return nil, fmt.Errorf("delta: %q is out of order or given twice in the index", e.Path)
		}
		prev = e.Path
		if parent, _, ok := cutLast(e.Path); ok && types[parent] != TypeDir {
			return nil, fmt.Errorf("delta: %q is in %q, which is not a directory of the index", e.Path, parent)
		}
		if e.Mode > 0o7777 {
			return nil, fmt.Errorf("delta: %q has mode %o", e.Path, e.Mode)
		}
		if e.UID < 0 || e.UID > maxID || e.GID < 0 || e.GID > maxID {
			return nil, fmt.Errorf("delta: %q has owner %d:%d", e.Path, e.UID, e.GID)
		}
		if err := checkEntry(e, h.PackSize); err != nil {
			return nil, err
		}
		if e.Type == TypeFile {
			if total += e.Size; total > MaxTreeBytes {
				return nil, fmt.Errorf("delta: the tree is larger than %d bytes", MaxTreeBytes)
			}
			if e.Size > 0 {
				if seen, ok := blobs[e.Offset]; ok && (seen.Length != e.Length || seen.Blob != e.Blob || seen.SHA256 != e.SHA256 || seen.Size != e.Size) {
					return nil, fmt.Errorf("delta: %q and %q name one blob differently", seen.Path, e.Path)
				}
				blobs[e.Offset] = e
			}
		}
		types[e.Path] = e.Type
		x.Entries = append(x.Entries, e)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("delta: reading the index: %w", err)
	}
	if len(x.Entries) != h.Entries {
		return nil, fmt.Errorf("delta: the index has %d entries, its header says %d", len(x.Entries), h.Entries)
	}
	for _, e := range x.Entries {
		if e.Type == TypeHardlink && types[e.Link] != TypeFile {
			return nil, fmt.Errorf("delta: %q is a hard link to %q, which is not a regular file of the index", e.Path, e.Link)
		}
	}
	return &x, nil
}

// checkEntry checks what each type of entry carries.
func checkEntry(e Entry, packSize int64) error {
	switch e.Type {
	case TypeDir:
		if e.Size != 0 || e.SHA256 != "" || e.Link != "" || e.Blob != "" || e.Offset != 0 || e.Length != 0 {
			return fmt.Errorf("delta: directory %q carries file fields", e.Path)
		}
	case TypeSymlink:
		if e.Link == "" || len(e.Link) > MaxLink || strings.IndexByte(e.Link, 0) >= 0 {
			return fmt.Errorf("delta: symlink %q has an unusable target", e.Path)
		}
		if e.Size != 0 || e.SHA256 != "" || e.Blob != "" || e.Offset != 0 || e.Length != 0 {
			return fmt.Errorf("delta: symlink %q carries file fields", e.Path)
		}
	case TypeHardlink:
		if err := ValidPath(e.Link); err != nil {
			return fmt.Errorf("delta: hard link %q: %w", e.Path, err)
		}
		if e.Size != 0 || e.SHA256 != "" || e.Blob != "" || e.Offset != 0 || e.Length != 0 {
			return fmt.Errorf("delta: hard link %q carries file fields", e.Path)
		}
	case TypeFile:
		if e.Link != "" || !usableHash(e.SHA256) {
			return fmt.Errorf("delta: file %q has no usable sha256", e.Path)
		}
		if e.Size < 0 || e.Size > MaxFileSize {
			return fmt.Errorf("delta: file %q is %d bytes", e.Path, e.Size)
		}
		if e.Size == 0 {
			if e.SHA256 != EmptySHA256 || e.Blob != "" || e.Offset != 0 || e.Length != 0 {
				return fmt.Errorf("delta: empty file %q carries a blob", e.Path)
			}
			return nil
		}
		if !usableHash(e.Blob) || e.Offset < 0 || e.Length <= 0 || e.Length > MaxBlob(e.Size) ||
			e.Offset > packSize || e.Length > packSize-e.Offset {
			return fmt.Errorf("delta: file %q has an unusable blob (%d+%d of a %d-byte pack)", e.Path, e.Offset, e.Length, packSize)
		}
	default:
		return fmt.Errorf("delta: %q has type %q", e.Path, e.Type)
	}
	return nil
}

// MaxBlob is the most a compressed blob of a file of size bytes may take: zstd adds at most a few bytes
// per 128 KiB block to data it cannot compress, and a frame header.
func MaxBlob(size int64) int64 { return size + size/64 + 1024 }

// ValidPath says why a path cannot name an entry of a tree inside one directory, or nil.
func ValidPath(p string) error {
	switch {
	case p == "":
		return errors.New("delta: an entry has no path")
	case len(p) > MaxPath:
		return fmt.Errorf("delta: a path is longer than %d bytes", MaxPath)
	case p[0] == '/':
		return fmt.Errorf("delta: %q is an absolute path", p)
	case strings.Contains(p, tmpMark):
		return fmt.Errorf("delta: %q has %s in it, which the builder's own files use", p, tmpMark)
	}
	for i := 0; i < len(p); i++ {
		if c := p[i]; c < 0x20 || c == 0x7f || c == '\\' {
			return fmt.Errorf("delta: %q has a control character or a backslash", p)
		}
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("delta: %q has an empty, \".\" or \"..\" part", p)
		}
	}
	return nil
}

func cutLast(p string) (dir, base string, ok bool) {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return "", p, false
	}
	return p[:i], p[i+1:], true
}

func usableHash(h string) bool {
	return len(h) == 64 && strings.Trim(h, "0123456789abcdef") == ""
}

// Linkable is whether a regular file at path may share its inode with the running slot. Only /usr, /lib,
// /bin and /sbin: nothing writes into them while a slot runs, while /etc is written in place (boot.sh
// appends to /etc/passwd and /etc/group), and a write through a shared inode would change both slots.
func Linkable(path string) bool {
	top, _, _ := strings.Cut(path, "/")
	switch top {
	case "usr", "lib", "bin", "sbin":
		return strings.Contains(path, "/")
	}
	return false
}

// Frequent is whether a file at path is one that changes with nearly every release: the daemon and the
// helpers built with it, the release stamp, the boot scripts and the slot tools. The pack puts these last,
// so the part of it a typical update fetches is one stretch at its end.
func Frequent(path string) bool {
	for _, p := range []string{"usr/local/bin/", "usr/local/sbin/", "usr/local/lib/techo5/", "etc/techo5/"} {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return path == "etc/techo5-release"
}

// Files is the regular files of the index in path order.
func (x *Index) Files() []Entry {
	var out []Entry
	for _, e := range x.Entries {
		if e.Type == TypeFile {
			out = append(out, e)
		}
	}
	return out
}

// Lookup is the entry at path.
func (x *Index) Lookup(path string) (Entry, bool) {
	i := sort.Search(len(x.Entries), func(i int) bool { return x.Entries[i].Path >= path })
	if i < len(x.Entries) && x.Entries[i].Path == path {
		return x.Entries[i], true
	}
	return Entry{}, false
}

// TarSize is about the size of the tar stream the tree's tarball holds (what gzip says it unpacks to):
// a 512-byte header per entry, one more for a name tar cannot hold in its header, each file's bytes in
// 512-byte blocks, and the closing blocks rounded to tar's 10 KiB record. What an in-place install is
// measured against, known from the index before the tarball is downloaded.
func (x *Index) TarSize() int64 {
	var n int64
	for _, e := range x.Entries {
		n += 512
		if len(e.Path) > 99 || len(e.Link) > 99 {
			n += 512 + (int64(len(e.Path)+len(e.Link))+511)/512*512
		}
		if e.Type == TypeFile {
			n += (e.Size + 511) / 512 * 512
		}
	}
	n += 1024
	return (n + 10239) / 10240 * 10240
}
