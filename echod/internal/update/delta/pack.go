package delta

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// Window is the most a blob's zstd frame may ask the decoder to keep: 8 MiB, so a unit decoding a blob
// holds about that and not the whole file.
const Window = 8 << 20

// encoderOptions are fixed: the same tarball has to give the same pack and index on the owner's computer
// and wherever mkmanifest checks it again, so one goroutine, one level, one window.
func newEncoder() (*zstd.Encoder, error) {
	return zstd.NewWriter(nil,
		zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithWindowSize(Window),
		zstd.WithEncoderConcurrency(1),
		zstd.WithEncoderCRC(true),
		zstd.WithZeroFrames(true),
	)
}

// NewDecoder is a decoder held to Window and to one goroutine with the low-memory buffers, as a unit with
// 350 MB of memory needs. A frame that asks for a larger window is refused rather than allocated for.
func NewDecoder(r io.Reader) (*zstd.Decoder, error) {
	return zstd.NewReader(r,
		zstd.WithDecoderMaxWindow(Window),
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxMemory(MaxFileSize+1),
	)
}

// Compress is one file's blob, as the pack holds it.
func Compress(content []byte) ([]byte, error) {
	enc, err := newEncoder()
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	enc.ResetContentSize(&b, int64(len(content)))
	if _, err := enc.Write(content); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Made is what Make wrote: the index (encoded, before gzip) and what the pack is.
type Made struct {
	Index      *Index
	Raw        []byte // Index.Encode()
	PackSHA256 string
	PackSize   int64
}

// Make reads a rootfs tarball (gzip) and writes its pack to pack, returning the index that describes it.
// The same tarball always gives the same bytes. Each distinct content is one blob, compressed alone; the
// blobs go in the order of their first path, with the files Frequent says change every release last.
func Make(tarball io.Reader, version, board string, pack io.Writer) (*Made, error) {
	tsum := sha256.New()
	zr, err := gzip.NewReader(io.TeeReader(tarball, tsum))
	if err != nil {
		return nil, fmt.Errorf("delta: the rootfs is not gzip data: %w", err)
	}
	tr := tar.NewReader(zr)
	var entries []Entry
	content := map[string][]byte{} // by content sha256
	seen := map[string]int{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("delta: reading the rootfs tarball: %w", err)
		}
		p := tarPath(hdr.Name)
		if p == "" {
			continue // the slot directory itself
		}
		if err := ValidPath(p); err != nil {
			return nil, err
		}
		if _, dup := seen[p]; dup {
			return nil, fmt.Errorf("delta: %q is in the tarball twice", p)
		}
		e := Entry{Path: p, Mode: uint32(hdr.Mode) & 0o7777, UID: hdr.Uid, GID: hdr.Gid}
		switch hdr.Typeflag {
		case tar.TypeDir:
			e.Type = TypeDir
		case tar.TypeSymlink:
			e.Type, e.Link = TypeSymlink, hdr.Linkname
		case tar.TypeLink:
			e.Type, e.Link = TypeHardlink, tarPath(hdr.Linkname)
			e.Mode, e.UID, e.GID = 0, 0, 0 // the file's own
		case tar.TypeReg, '\x00': // '\x00' is the old regular-file flag (tar.TypeRegA, deprecated), still seen in old tarballs
			if hdr.Size > MaxFileSize {
				return nil, fmt.Errorf("delta: %q is %d bytes", p, hdr.Size)
			}
			b, err := io.ReadAll(io.LimitReader(tr, hdr.Size+1))
			if err != nil {
				return nil, fmt.Errorf("delta: reading %q from the tarball: %w", p, err)
			}
			if int64(len(b)) != hdr.Size {
				return nil, fmt.Errorf("delta: %q is cut short in the tarball", p)
			}
			e.Type, e.Size, e.SHA256 = TypeFile, hdr.Size, sum(b)
			if hdr.Size > 0 {
				content[e.SHA256] = b
			}
		default:
			return nil, fmt.Errorf("delta: %q is a tar entry of type %q, which a slot never holds", p, hdr.Typeflag)
		}
		seen[p] = len(entries)
		entries = append(entries, e)
	}
	// The rest of the gzip stream, so the tarball's hash covers every byte of it.
	if _, err := io.Copy(io.Discard, zr); err != nil {
		return nil, err
	}
	if _, err := io.Copy(io.Discard, io.TeeReader(tarball, tsum)); err != nil {
		return nil, err
	}

	// Blob order: by (changes every release, path) of the first path with that content.
	type blob struct {
		sha, first string
		frequent   bool
	}
	var order []blob
	placed := map[string]bool{}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	for _, e := range entries {
		if e.Type == TypeFile && e.Size > 0 && !placed[e.SHA256] {
			placed[e.SHA256] = true
			order = append(order, blob{e.SHA256, e.Path, Frequent(e.Path)})
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].frequent != order[j].frequent {
			return !order[i].frequent
		}
		return order[i].first < order[j].first
	})

	psum := sha256.New()
	out := io.MultiWriter(pack, psum)
	type where struct {
		off, n int64
		sha    string
	}
	at := map[string]where{}
	var off int64
	for _, b := range order {
		z, err := Compress(content[b.sha])
		if err != nil {
			return nil, err
		}
		if _, err := out.Write(z); err != nil {
			return nil, err
		}
		at[b.sha] = where{off, int64(len(z)), sum(z)}
		off += int64(len(z))
	}
	for i := range entries {
		e := &entries[i]
		if e.Type == TypeFile && e.Size > 0 {
			w := at[e.SHA256]
			e.Offset, e.Length, e.Blob = w.off, w.n, w.sha
		}
	}

	x := &Index{Header: Header{
		Format:        Format,
		Version:       version,
		Board:         board,
		TarballSHA256: hex.EncodeToString(tsum.Sum(nil)),
		PackSHA256:    hex.EncodeToString(psum.Sum(nil)),
		PackSize:      off,
		Entries:       len(entries),
	}, Entries: entries}
	raw := x.Encode()
	// What a unit will check, checked here first: a tarball the parser would refuse makes no release.
	if _, err := Parse(raw); err != nil {
		return nil, fmt.Errorf("delta: the index made from the tarball does not parse: %w", err)
	}
	return &Made{Index: x, Raw: raw, PackSHA256: x.PackSHA256, PackSize: off}, nil
}

// tarPath is a tar member's name as a path of the tree: no "./" in front, no "/" behind.
func tarPath(name string) string {
	p := strings.TrimPrefix(name, "./")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = strings.TrimSuffix(p, "/")
	if p == "." {
		return ""
	}
	return p
}

// CheckPack reads every blob the index names from pack and proves it: the blob's sha256, then the file it
// decompresses to, its size and its content sha256. With an index equal to the one Make gives for the
// tarball, this is the tree rebuilt from the pack and compared with the tarball's.
func CheckPack(x *Index, pack io.ReaderAt) error {
	done := map[int64]bool{}
	for _, e := range x.Files() {
		if e.Size == 0 || done[e.Offset] {
			continue
		}
		done[e.Offset] = true
		z := make([]byte, e.Length)
		if _, err := pack.ReadAt(z, e.Offset); err != nil {
			return fmt.Errorf("delta: reading the blob of %q: %w", e.Path, err)
		}
		if got := sum(z); got != e.Blob {
			return fmt.Errorf("delta: the blob of %q hashes to %s, the index says %s", e.Path, got, e.Blob)
		}
		d, err := NewDecoder(bytes.NewReader(z))
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(d, e.Size+1))
		d.Close()
		if err != nil {
			return fmt.Errorf("delta: decompressing %q: %w", e.Path, err)
		}
		if n != e.Size || hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
			return fmt.Errorf("delta: %q decompresses to %d bytes that are not the file the index names", e.Path, n)
		}
	}
	return nil
}
