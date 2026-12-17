package extract

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadGzipTestImage(tb testing.TB, name string) []byte {
	tb.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		tb.Fatalf("open testdata/%s: %v", name, err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		tb.Fatalf("gzip reader testdata/%s: %v", name, err)
	}
	defer gz.Close()

	data, err := io.ReadAll(gz)
	if err != nil {
		tb.Fatalf("gunzip testdata/%s: %v", name, err)
	}
	return data
}

func loadManifest(t *testing.T) map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "MANIFEST.sha256"))
	if err != nil {
		t.Fatalf("open MANIFEST.sha256: %v", err)
	}
	defer f.Close()

	out := make(map[string]string)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("unexpected manifest line: %q", line)
		}
		out[fields[1]] = fields[0]
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan MANIFEST.sha256: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("MANIFEST.sha256 is empty")
	}
	return out
}

type symlinkSpec struct {
	path   string
	target string
}

func loadSymlinks(t *testing.T) []symlinkSpec {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "SYMLINKS.txt"))
	if err != nil {
		t.Fatalf("open SYMLINKS.txt: %v", err)
	}
	defer f.Close()

	var out []symlinkSpec
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " -> ", 2)
		if len(parts) != 2 {
			t.Fatalf("unexpected SYMLINKS.txt line: %q", line)
		}
		out = append(out, symlinkSpec{path: parts[0], target: parts[1]})
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan SYMLINKS.txt: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("SYMLINKS.txt is empty")
	}
	return out
}

func readFileSHA256(t *testing.T, fsys FS, path string) (string, int64) {
	t.Helper()
	r, err := fsys.Open(path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		t.Fatalf("read(%q): %v", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), n
}

func TestExt4Images(t *testing.T) {
	manifest := loadManifest(t)
	symlinks := loadSymlinks(t)

	cases := []struct {
		name        string
		image       string
		stripPrefix string
		sar         bool
	}{
		{
			name:        "ext4-4k",
			image:       "ext4-4k.img.gz",
			stripPrefix: "./system/",
			sar:         false,
		},
		{
			name:        "ext2-1k-indirect",
			image:       "ext2-1k-indirect.img.gz",
			stripPrefix: "./system/",
			sar:         false,
		},
		{
			name:        "ext4-sar",
			image:       "ext4-sar.img.gz",
			stripPrefix: "./",
			sar:         true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := loadGzipTestImage(t, tc.image)
			fsys, err := OpenExt4(bytes.NewReader(raw), int64(len(raw)), DefaultLimits())
			if err != nil {
				t.Fatalf("OpenExt4(%s): %v", tc.image, err)
			}

			// Verify every regular file in MANIFEST.sha256 by sha256 and Lstat size.
			for mPath, wantHash := range manifest {
				p := strings.TrimPrefix(mPath, tc.stripPrefix)
				ent, err := fsys.Lstat(p)
				if err != nil {
					t.Fatalf("Lstat(%q): %v", p, err)
				}
				if !ent.Mode.IsRegular() {
					t.Fatalf("Lstat(%q) mode = %v, want regular", p, ent.Mode)
				}
				gotHash, n := readFileSHA256(t, fsys, p)
				if gotHash != wantHash {
					t.Fatalf("sha256(%q) = %s, want %s", p, gotHash, wantHash)
				}
				if n != ent.Size {
					t.Fatalf("read(%q) = %d bytes, Lstat size = %d", p, n, ent.Size)
				}
			}

			// Verify every symlink target and symlink resolution behavior.
			for _, s := range symlinks {
				p := strings.TrimPrefix(s.path, tc.stripPrefix)
				ent, err := fsys.Lstat(p)
				if err != nil {
					t.Fatalf("Lstat(%q): %v", p, err)
				}
				if ent.Mode&fs.ModeSymlink == 0 {
					t.Fatalf("Lstat(%q) mode = %v, want symlink", p, ent.Mode)
				}
				if ent.Size != int64(len(s.target)) {
					t.Fatalf("Lstat(%q) size = %d, want %d", p, ent.Size, len(s.target))
				}
				gotTarget, err := fsys.Readlink(p)
				if err != nil {
					t.Fatalf("Readlink(%q): %v", p, err)
				}
				if gotTarget != s.target {
					t.Fatalf("Readlink(%q) = %q, want %q", p, gotTarget, s.target)
				}
			}

			// Follow relative symlinks through Open.
			prefix := ""
			if tc.sar {
				prefix = "system/"
			}
			gotBar, _ := readFileSHA256(t, fsys, prefix+"lib/libbar.so")
			if want := manifest["./system/lib/libfoo.so"]; gotBar != want {
				t.Fatalf("Open(libbar.so) sha256 = %s, want %s", gotBar, want)
			}
			gotPryon, _ := readFileSHA256(t, fsys, prefix+"lib64/libpryon.AMAZON.so")
			if want := manifest["./system/lib/libpryon.so"]; gotPryon != want {
				t.Fatalf("Open(libpryon.AMAZON.so) sha256 = %s, want %s", gotPryon, want)
			}

			// Absolute symlink target: /system/bin/linker exists in SAR, not in root-based images.
			if tc.sar {
				gotLinker, _ := readFileSHA256(t, fsys, "system/bin/linker_abs")
				if want := manifest["./system/bin/linker"]; gotLinker != want {
					t.Fatalf("Open(system/bin/linker_abs) sha256 = %s, want %s", gotLinker, want)
				}
			} else {
				_, err := fsys.Open("bin/linker_abs")
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("Open(bin/linker_abs) on root image = %v, want ErrNotFound", err)
				}
			}

			// Verify ".." clamping at root and leading slashes.
			gotProp, _ := readFileSHA256(t, fsys, "../../../"+prefix+"build.prop")
			if want := manifest["./system/build.prop"]; gotProp != want {
				t.Fatalf("Open(../../../build.prop) sha256 = %s, want %s", gotProp, want)
			}
			gotPropAbs, _ := readFileSHA256(t, fsys, "/"+prefix+"build.prop")
			if want := manifest["./system/build.prop"]; gotPropAbs != want {
				t.Fatalf("Open(/build.prop) sha256 = %s, want %s", gotPropAbs, want)
			}

			// Verify directory listings, including manydir (400 entries).
			rootEnt, err := fsys.Lstat("")
			if err != nil || !rootEnt.Mode.IsDir() {
				t.Fatalf("Lstat(\"\") = (%+v, %v), want dir", rootEnt, err)
			}
			dotEnt, err := fsys.Lstat(".")
			if err != nil || !dotEnt.Mode.IsDir() {
				t.Fatalf("Lstat(\".\") = (%+v, %v), want dir", dotEnt, err)
			}
			rootEntries, err := fsys.ReadDir("")
			if err != nil || len(rootEntries) == 0 {
				t.Fatalf("ReadDir(\"\") = (%d entries, %v), want non-empty", len(rootEntries), err)
			}
			dotEntries, err := fsys.ReadDir(".")
			if err != nil || len(dotEntries) != len(rootEntries) {
				t.Fatalf("ReadDir(\".\") = (%d, %v), want %d", len(dotEntries), err, len(rootEntries))
			}

			manyEntries, err := fsys.ReadDir(prefix + "manydir")
			if err != nil {
				t.Fatalf("ReadDir(manydir): %v", err)
			}
			if len(manyEntries) != 400 {
				t.Fatalf("ReadDir(manydir) count = %d, want 400", len(manyEntries))
			}
			for i, e := range manyEntries {
				wantName := fmt.Sprintf("f%03d.txt", i)
				if e.Name != wantName {
					t.Fatalf("manydir[%d].Name = %q, want %q", i, e.Name, wantName)
				}
				if !e.Mode.IsRegular() {
					t.Fatalf("manydir[%d] (%s) mode = %v, want regular", i, e.Name, e.Mode)
				}
			}

			// Verify not-found and wrong-type errors.
			notFoundPaths := []string{
				"does-not-exist",
				prefix + "lib/no-such-file.so",
				prefix + "build.prop/child",
				prefix + "manydir/f999.txt",
				"bad\x00path",
			}
			for _, nfp := range notFoundPaths {
				if _, err := fsys.Lstat(nfp); !errors.Is(err, ErrNotFound) {
					t.Errorf("Lstat(%q) = %v, want ErrNotFound", nfp, err)
				}
				if _, err := fsys.Open(nfp); !errors.Is(err, ErrNotFound) {
					t.Errorf("Open(%q) = %v, want ErrNotFound", nfp, err)
				}
			}
			if _, err := fsys.Readlink(prefix + "build.prop"); !errors.Is(err, ErrFormat) {
				t.Errorf("Readlink(regular) = %v, want ErrFormat", err)
			}
			if _, err := fsys.ReadDir(prefix + "build.prop"); !errors.Is(err, ErrFormat) {
				t.Errorf("ReadDir(regular) = %v, want ErrFormat", err)
			}
			if _, err := fsys.Open(prefix + "manydir"); !errors.Is(err, ErrFormat) {
				t.Errorf("Open(dir) = %v, want ErrFormat", err)
			}
		})
	}
}

func TestExt4DamagedInputs(t *testing.T) {
	images := []struct {
		name      string
		file      string
		gdtOffset int
	}{
		{name: "ext4-4k", file: "ext4-4k.img.gz", gdtOffset: 4096},
		{name: "ext2-1k", file: "ext2-1k-indirect.img.gz", gdtOffset: 2048},
	}

	for _, img := range images {
		t.Run(img.name, func(t *testing.T) {
			raw := loadGzipTestImage(t, img.file)

			// Truncated images must fail with ErrFormat, never panic.
			truncLens := []int{0, 1, 512, 1024, 1500, 2047, 2048, 4096, len(raw) / 4, len(raw) / 2, len(raw) - 1}
			for _, n := range truncLens {
				if n >= len(raw) {
					continue
				}
				trunc := raw[:n]
				_, err := OpenExt4(bytes.NewReader(trunc), int64(len(trunc)), DefaultLimits())
				if !errors.Is(err, ErrFormat) {
					t.Errorf("OpenExt4(truncated to %d) = %v, want ErrFormat", n, err)
				}
			}

			// Targeted header corruptions must return errors.
			rev := binary.LittleEndian.Uint32(raw[1024+0x4C : 1024+0x50])
			corruptions := []struct {
				name     string
				rev1Only bool
				mutate   func(b []byte)
				wantErr  error
			}{
				{
					name: "bad-magic",
					mutate: func(b []byte) {
						b[1024+0x38] ^= 0xFF
					},
					wantErr: ErrFormat,
				},
				{
					name: "bad-log-block-size",
					mutate: func(b []byte) {
						binary.LittleEndian.PutUint32(b[1024+0x18:1024+0x1C], 9)
					},
					wantErr: ErrFormat,
				},
				{
					name: "zero-blocks-per-group",
					mutate: func(b []byte) {
						binary.LittleEndian.PutUint32(b[1024+0x20:1024+0x24], 0)
					},
					wantErr: ErrFormat,
				},
				{
					name: "zero-inodes-per-group",
					mutate: func(b []byte) {
						binary.LittleEndian.PutUint32(b[1024+0x28:1024+0x2C], 0)
					},
					wantErr: ErrFormat,
				},
				{
					name:     "bad-inode-size",
					rev1Only: true,
					mutate: func(b []byte) {
						binary.LittleEndian.PutUint16(b[1024+0x58:1024+0x5A], 64)
					},
					wantErr: ErrFormat,
				},
				{
					name: "bad-gdt-inode-table",
					mutate: func(b []byte) {
						binary.LittleEndian.PutUint32(b[img.gdtOffset+0x08:img.gdtOffset+0x0C], 0xFFFFFFFF)
					},
					wantErr: ErrFormat,
				},
				{
					name:     "incompat-inline-data",
					rev1Only: true,
					mutate: func(b []byte) {
						cur := binary.LittleEndian.Uint32(b[1024+0x60 : 1024+0x64])
						binary.LittleEndian.PutUint32(b[1024+0x60:1024+0x64], cur|ext4IncompatInlineData)
					},
					wantErr: ErrUnsupported,
				},
				{
					name:     "incompat-encrypt",
					rev1Only: true,
					mutate: func(b []byte) {
						cur := binary.LittleEndian.Uint32(b[1024+0x60 : 1024+0x64])
						binary.LittleEndian.PutUint32(b[1024+0x60:1024+0x64], cur|ext4IncompatEncrypt)
					},
					wantErr: ErrUnsupported,
				},
				{
					name:     "incompat-meta-bg",
					rev1Only: true,
					mutate: func(b []byte) {
						cur := binary.LittleEndian.Uint32(b[1024+0x60 : 1024+0x64])
						binary.LittleEndian.PutUint32(b[1024+0x60:1024+0x64], cur|ext4IncompatMetaBG)
					},
					wantErr: ErrUnsupported,
				},
				{
					name:     "incompat-unknown",
					rev1Only: true,
					mutate: func(b []byte) {
						cur := binary.LittleEndian.Uint32(b[1024+0x60 : 1024+0x64])
						binary.LittleEndian.PutUint32(b[1024+0x60:1024+0x64], cur|0x00800000)
					},
					wantErr: ErrUnsupported,
				},
			}

			for _, c := range corruptions {
				if c.rev1Only && rev == ext4RevOld {
					continue
				}
				t.Run(c.name, func(t *testing.T) {
					buf := append([]byte(nil), raw...)
					c.mutate(buf)
					_, err := OpenExt4(bytes.NewReader(buf), int64(len(buf)), DefaultLimits())
					if !errors.Is(err, c.wantErr) {
						t.Fatalf("OpenExt4(%s) = %v, want %v", c.name, err, c.wantErr)
					}
				})
			}

			// Single-byte flips across superblock and GDT must never panic.
			lim := DefaultLimits()
			lim.MaxReadBytes = int64(len(raw)) * 2
			for _, off := range []int{
				1024, 1028, 1044, 1048, 1056, 1064, 1080, 1100, 1112, 1120, 1278, 1360,
				img.gdtOffset, img.gdtOffset + 8, img.gdtOffset + 40,
			} {
				if off >= len(raw) {
					continue
				}
				buf := append([]byte(nil), raw...)
				buf[off] ^= 0xA5
				fsys, err := OpenExt4(bytes.NewReader(buf), int64(len(buf)), lim)
				if err != nil {
					continue
				}
				_, _ = fsys.ReadDir("")
				_, _ = fsys.ReadDir("manydir")
				if r, err := fsys.Open("build.prop"); err == nil {
					_, _ = io.Copy(io.Discard, r)
				}
			}
		})
	}
}

func TestExt4NeedsRecoveryAllowed(t *testing.T) {
	raw := loadGzipTestImage(t, "ext4-4k.img.gz")
	cur := binary.LittleEndian.Uint32(raw[1024+0x60 : 1024+0x64])
	binary.LittleEndian.PutUint32(raw[1024+0x60:1024+0x64], cur|ext4IncompatRecover)

	fsys, err := OpenExt4(bytes.NewReader(raw), int64(len(raw)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenExt4 with INCOMPAT_RECOVER failed: %v", err)
	}
	if _, err := fsys.Lstat("build.prop"); err != nil {
		t.Fatalf("Lstat(build.prop) with INCOMPAT_RECOVER: %v", err)
	}
}

func TestExt4Limits(t *testing.T) {
	raw := loadGzipTestImage(t, "ext4-4k.img.gz")

	t.Run("MaxFileSize", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxFileSize = 1
		fsys, err := OpenExt4(bytes.NewReader(raw), int64(len(raw)), lim)
		if err != nil {
			t.Fatalf("OpenExt4: %v", err)
		}
		// Empty file still opens.
		if r, err := fsys.Open("empty"); err != nil {
			t.Fatalf("Open(empty): %v", err)
		} else if b, err := io.ReadAll(r); err != nil || len(b) != 0 {
			t.Fatalf("ReadAll(empty) = (%d, %v), want (0, nil)", len(b), err)
		}
		// Larger file must fail with ErrLimit.
		if _, err := fsys.Open("build.prop"); !errors.Is(err, ErrLimit) {
			t.Fatalf("Open(build.prop) with MaxFileSize=1 = %v, want ErrLimit", err)
		}
	})

	t.Run("MaxDirEntries", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxDirEntries = 50
		fsys, err := OpenExt4(bytes.NewReader(raw), int64(len(raw)), lim)
		if err != nil {
			t.Fatalf("OpenExt4: %v", err)
		}
		if _, err := fsys.ReadDir("manydir"); !errors.Is(err, ErrLimit) {
			t.Fatalf("ReadDir(manydir) with MaxDirEntries=50 = %v, want ErrLimit", err)
		}
	})

	t.Run("MaxDepth", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxDepth = 2
		fsys, err := OpenExt4(bytes.NewReader(raw), int64(len(raw)), lim)
		if err != nil {
			t.Fatalf("OpenExt4: %v", err)
		}
		if _, err := fsys.Lstat("local/models/keyword/en-US/ALEXA.bin"); !errors.Is(err, ErrLimit) {
			t.Fatalf("deep Lstat with MaxDepth=2 = %v, want ErrLimit", err)
		}
	})

	t.Run("MaxSymlinks", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxSymlinks = 0
		fsys, err := OpenExt4(bytes.NewReader(raw), int64(len(raw)), lim)
		if err != nil {
			t.Fatalf("OpenExt4: %v", err)
		}
		if _, err := fsys.Open("lib/libbar.so"); !errors.Is(err, ErrLimit) {
			t.Fatalf("Open(symlink) with MaxSymlinks=0 = %v, want ErrLimit", err)
		}
		// Lstat and Readlink do not follow the final symlink.
		if _, err := fsys.Lstat("lib/libbar.so"); err != nil {
			t.Fatalf("Lstat(symlink) with MaxSymlinks=0: %v", err)
		}
		if _, err := fsys.Readlink("lib/libbar.so"); err != nil {
			t.Fatalf("Readlink(symlink) with MaxSymlinks=0: %v", err)
		}
	})

	t.Run("MaxMetadata", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxMetadata = 512
		if _, err := OpenExt4(bytes.NewReader(raw), int64(len(raw)), lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenExt4 with MaxMetadata=512 = %v, want ErrLimit", err)
		}

		// Tight metadata limit that allows working buffer but zero cache slots.
		lim = DefaultLimits()
		lim.MaxMetadata = 8192
		fsys, err := OpenExt4(bytes.NewReader(raw), int64(len(raw)), lim)
		if err != nil {
			t.Fatalf("OpenExt4 with MaxMetadata=8192: %v", err)
		}
		if _, err := fsys.Lstat("build.prop"); err != nil {
			t.Fatalf("Lstat(build.prop) with tight cache: %v", err)
		}
		ef := fsys.(*ext4FS)
		if used := ef.metaBytesUsed(); used > lim.MaxMetadata {
			t.Fatalf("metaBytesUsed = %d > MaxMetadata %d", used, lim.MaxMetadata)
		}
	})

	t.Run("MaxReadBytes", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxReadBytes = 2048
		if _, err := OpenExt4(bytes.NewReader(raw), int64(len(raw)), lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenExt4 with MaxReadBytes=2048 = %v, want ErrLimit", err)
		}
	})
}

// synthExt4 builds minimal in-memory ext4 images to test corner cases
// (holes, unwritten extents, multi-level extents, slow symlinks, symlink loops,
// 64 KiB blocks, inode flags, and extent corruption).
type synthExt4 struct {
	buf         []byte
	blockSize   uint32
	inodeSize   uint32
	itableBlock uint64
}

type synthDirEnt struct {
	ino      uint32
	name     string
	fileType byte
}

func newSynthExt4(blockLog uint32, incompat uint32, inodeSize uint32, numBlocks uint64) *synthExt4 {
	bs := uint32(1024) << blockLog
	buf := make([]byte, numBlocks*uint64(bs))

	firstData := uint32(0)
	itableBlock := uint64(2)
	if bs == 1024 {
		firstData = 1
		itableBlock = 4
	}

	sb := buf[1024:2048]
	binary.LittleEndian.PutUint32(sb[0x00:0x04], 16)                // s_inodes_count
	binary.LittleEndian.PutUint32(sb[0x04:0x08], uint32(numBlocks)) // s_blocks_count_lo
	binary.LittleEndian.PutUint32(sb[0x14:0x18], firstData)         // s_first_data_block
	binary.LittleEndian.PutUint32(sb[0x18:0x1C], blockLog)          // s_log_block_size
	binary.LittleEndian.PutUint32(sb[0x20:0x24], uint32(numBlocks)) // s_blocks_per_group
	binary.LittleEndian.PutUint32(sb[0x28:0x2C], 16)                // s_inodes_per_group
	binary.LittleEndian.PutUint16(sb[0x38:0x3A], ext4SuperMagic)    // s_magic
	binary.LittleEndian.PutUint32(sb[0x4C:0x50], ext4RevDynamic)    // s_rev_level
	binary.LittleEndian.PutUint16(sb[0x58:0x5A], uint16(inodeSize)) // s_inode_size
	binary.LittleEndian.PutUint32(sb[0x60:0x64], incompat)          // s_feature_incompat
	if incompat&ext4Incompat64Bit != 0 {
		binary.LittleEndian.PutUint16(sb[0xFE:0x100], 64) // s_desc_size
	}

	gdtOff := int(firstData+1) * int(bs)
	binary.LittleEndian.PutUint32(buf[gdtOff+0x08:gdtOff+0x0C], uint32(itableBlock))
	if incompat&ext4Incompat64Bit != 0 {
		binary.LittleEndian.PutUint32(buf[gdtOff+0x28:gdtOff+0x2C], uint32(itableBlock>>32))
	}

	return &synthExt4{
		buf:         buf,
		blockSize:   bs,
		inodeSize:   inodeSize,
		itableBlock: itableBlock,
	}
}

func (s *synthExt4) blockSlice(blk uint64) []byte {
	off := blk * uint64(s.blockSize)
	return s.buf[off : off+uint64(s.blockSize)]
}

func (s *synthExt4) setInode(ino uint32, mode uint16, size uint64, blocks uint32, flags uint32, iBlock []byte) {
	off := s.itableBlock*uint64(s.blockSize) + uint64(ino-1)*uint64(s.inodeSize)
	raw := s.buf[off : off+128]
	binary.LittleEndian.PutUint16(raw[0x00:0x02], mode)
	binary.LittleEndian.PutUint32(raw[0x04:0x08], uint32(size))
	binary.LittleEndian.PutUint16(raw[0x1A:0x1C], 1)
	binary.LittleEndian.PutUint32(raw[0x1C:0x20], blocks)
	binary.LittleEndian.PutUint32(raw[0x20:0x24], flags)
	copy(raw[0x28:0x64], iBlock)
	binary.LittleEndian.PutUint32(raw[0x6C:0x70], uint32(size>>32))
}

func (s *synthExt4) writeDirBlock(blk uint64, entries []synthDirEnt) {
	b := s.blockSlice(blk)
	var off uint32
	for i, e := range entries {
		recLen := uint32((8 + len(e.name) + 3) &^ 3)
		if i == len(entries)-1 {
			recLen = s.blockSize - off
		}
		rawRecLen := uint16(recLen)
		if recLen == 65536 {
			rawRecLen = 0xFFFF
		}
		binary.LittleEndian.PutUint32(b[off:off+4], e.ino)
		binary.LittleEndian.PutUint16(b[off+4:off+6], rawRecLen)
		b[off+6] = byte(len(e.name))
		b[off+7] = e.fileType
		copy(b[off+8:off+8+uint32(len(e.name))], e.name)
		off += recLen
	}
}

func writeExtentHeader(buf []byte, entries, ehMax, depth uint16) {
	binary.LittleEndian.PutUint16(buf[0:2], ext4ExtentMagic)
	binary.LittleEndian.PutUint16(buf[2:4], entries)
	binary.LittleEndian.PutUint16(buf[4:6], ehMax)
	binary.LittleEndian.PutUint16(buf[6:8], depth)
}

func writeExtentLeaf(buf []byte, idx int, eeBlock uint32, eeLen uint16, startBlock uint64) {
	off := 12 + idx*12
	binary.LittleEndian.PutUint32(buf[off:off+4], eeBlock)
	binary.LittleEndian.PutUint16(buf[off+4:off+6], eeLen)
	binary.LittleEndian.PutUint16(buf[off+6:off+8], uint16(startBlock>>32))
	binary.LittleEndian.PutUint32(buf[off+8:off+12], uint32(startBlock))
}

func writeExtentIndex(buf []byte, idx int, eiBlock uint32, childBlock uint64) {
	off := 12 + idx*12
	binary.LittleEndian.PutUint32(buf[off:off+4], eiBlock)
	binary.LittleEndian.PutUint32(buf[off+4:off+8], uint32(childBlock))
	binary.LittleEndian.PutUint16(buf[off+8:off+10], uint16(childBlock>>32))
}

func singleExtentIBlock(eeBlock uint32, eeLen uint16, startBlock uint64) []byte {
	var ib [60]byte
	writeExtentHeader(ib[:], 1, 4, 0)
	writeExtentLeaf(ib[:], 0, eeBlock, eeLen, startBlock)
	return ib[:]
}

func TestExt4SyntheticFeatures(t *testing.T) {
	incompat := uint32(ext4IncompatFiletype | ext4IncompatExtents | ext4Incompat64Bit | ext4IncompatFlexBG)
	s := newSynthExt4(2, incompat, 256, 32) // 4 KiB blocks, 64-bit GDT, 256-byte inodes

	// Root dir (inode 2) at block 4.
	s.setInode(2, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 4))
	s.writeDirBlock(4, []synthDirEnt{
		{ino: 2, name: ".", fileType: 2},
		{ino: 2, name: "..", fileType: 2},
		{ino: 3, name: "sparse_ext", fileType: 1},
		{ino: 4, name: "depth1", fileType: 1},
		{ino: 5, name: "slow_link", fileType: 7},
		{ino: 6, name: "dir_link", fileType: 7},
		{ino: 7, name: "subdir", fileType: 2},
		{ino: 8, name: "loop_a", fileType: 7},
		{ino: 9, name: "loop_b", fileType: 7},
		{ino: 10, name: "encrypted", fileType: 1},
		{ino: 11, name: "inlined", fileType: 1},
		{ino: 12, name: "sparse_ind", fileType: 1},
	})

	// Inode 3: extent file with hole at block 0, initialized block 1 (phys 5),
	// unwritten extent at block 2 (length 1 -> ee_len = 32768+1), initialized block 3 (phys 6).
	copy(s.blockSlice(5), bytes.Repeat([]byte("A"), 4096))
	copy(s.blockSlice(6), bytes.Repeat([]byte("B"), 4096))
	var ib3 [60]byte
	writeExtentHeader(ib3[:], 3, 4, 0)
	writeExtentLeaf(ib3[:], 0, 1, 1, 5)
	writeExtentLeaf(ib3[:], 1, 2, ext4ExtentInitMaxLen+1, 7) // unwritten -> zeros
	writeExtentLeaf(ib3[:], 2, 3, 1, 6)
	s.setInode(3, ext4ModeIFREG|0644, 4*4096, 24, ext4InodeFlagExtents, ib3[:])

	// Inode 4: depth-1 extent tree (root index -> child leaf at block 8 -> data at block 9).
	copy(s.blockSlice(9), []byte("hello from depth 1"))
	leaf8 := s.blockSlice(8)
	writeExtentHeader(leaf8, 1, 340, 0)
	writeExtentLeaf(leaf8, 0, 0, 1, 9)
	var ib4 [60]byte
	writeExtentHeader(ib4[:], 1, 4, 1)
	writeExtentIndex(ib4[:], 0, 0, 8)
	s.setInode(4, ext4ModeIFREG|0644, 18, 16, ext4InodeFlagExtents, ib4[:])

	// Inode 5: slow symlink (> 60 bytes stored in block 10) targeting subdir/target.txt via redundant slashes.
	slowTarget := "/" + strings.Repeat("subdir/../", 6) + "subdir/target.txt" // 78 bytes
	copy(s.blockSlice(10), []byte(slowTarget))
	s.setInode(5, ext4ModeIFLNK|0777, uint64(len(slowTarget)), 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 10))

	// Inode 6: fast symlink to "subdir".
	s.setInode(6, ext4ModeIFLNK|0777, 6, 0, 0, []byte("subdir"))

	// Inode 7: subdir at block 11 containing target.txt (inode 13 at block 12).
	s.setInode(7, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 11))
	s.writeDirBlock(11, []synthDirEnt{
		{ino: 7, name: ".", fileType: 2},
		{ino: 2, name: "..", fileType: 2},
		{ino: 13, name: "target.txt", fileType: 1},
	})
	copy(s.blockSlice(12), []byte("reached through symlink"))
	s.setInode(13, ext4ModeIFREG|0644, 23, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 12))

	// Inodes 8 and 9: symlink loop (loop_a -> loop_b -> loop_a).
	s.setInode(8, ext4ModeIFLNK|0777, 6, 0, 0, []byte("loop_b"))
	s.setInode(9, ext4ModeIFLNK|0777, 6, 0, 0, []byte("loop_a"))

	// Inode 10: encrypted file -> ErrUnsupported.
	s.setInode(10, ext4ModeIFREG|0644, 10, 0, ext4InodeFlagEncrypt, nil)

	// Inode 11: inline_data file -> ErrUnsupported.
	s.setInode(11, ext4ModeIFREG|0644, 10, 0, ext4InodeFlagInlineData, nil)

	// Inode 12: indirect block-map file with direct hole (block 0), direct data (block 1 = phys 13),
	// and single-indirect block at phys 14 pointing to data block 15 at logical block 12.
	copy(s.blockSlice(13), bytes.Repeat([]byte("C"), 4096))
	copy(s.blockSlice(15), bytes.Repeat([]byte("D"), 4096))
	binary.LittleEndian.PutUint32(s.blockSlice(14)[0:4], 15)
	var ib12 [60]byte
	binary.LittleEndian.PutUint32(ib12[1*4:2*4], 13)   // direct block 1
	binary.LittleEndian.PutUint32(ib12[12*4:13*4], 14) // single indirect block
	s.setInode(12, ext4ModeIFREG|0644, 13*4096, 24, 0, ib12[:])

	fsys, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenExt4(synthetic): %v", err)
	}

	// Sparse + unwritten extent file.
	r, err := fsys.Open("sparse_ext")
	if err != nil {
		t.Fatalf("Open(sparse_ext): %v", err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll(sparse_ext): %v", err)
	}
	want := make([]byte, 4*4096)
	copy(want[4096:8192], bytes.Repeat([]byte("A"), 4096))
	copy(want[12288:16384], bytes.Repeat([]byte("B"), 4096))
	if !bytes.Equal(got, want) {
		t.Fatalf("sparse_ext content mismatch")
	}

	// Depth-1 extent tree.
	r, err = fsys.Open("depth1")
	if err != nil {
		t.Fatalf("Open(depth1): %v", err)
	}
	got, err = io.ReadAll(r)
	if err != nil || string(got) != "hello from depth 1" {
		t.Fatalf("depth1 = (%q, %v), want %q", string(got), err, "hello from depth 1")
	}

	// Slow symlink (> 60 bytes).
	gotLink, err := fsys.Readlink("slow_link")
	if err != nil || gotLink != slowTarget {
		t.Fatalf("Readlink(slow_link) = (%q, %v), want %q", gotLink, err, slowTarget)
	}
	r, err = fsys.Open("slow_link")
	if err != nil {
		t.Fatalf("Open(slow_link): %v", err)
	}
	got, err = io.ReadAll(r)
	if err != nil || string(got) != "reached through symlink" {
		t.Fatalf("Open(slow_link) = (%q, %v)", string(got), err)
	}

	// Intermediate directory symlink.
	r, err = fsys.Open("dir_link/target.txt")
	if err != nil {
		t.Fatalf("Open(dir_link/target.txt): %v", err)
	}
	got, err = io.ReadAll(r)
	if err != nil || string(got) != "reached through symlink" {
		t.Fatalf("Open(dir_link/target.txt) = (%q, %v)", string(got), err)
	}

	// Symlink loop must fail with ErrLimit.
	if _, err := fsys.Open("loop_a"); !errors.Is(err, ErrLimit) {
		t.Fatalf("Open(loop_a) = %v, want ErrLimit", err)
	}
	if _, err := fsys.Lstat("loop_a/x"); !errors.Is(err, ErrLimit) {
		t.Fatalf("Lstat(loop_a/x) = %v, want ErrLimit", err)
	}

	// Encrypted and inline_data inodes must fail with ErrUnsupported.
	if _, err := fsys.Open("encrypted"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Open(encrypted) = %v, want ErrUnsupported", err)
	}
	if _, err := fsys.Open("inlined"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Open(inlined) = %v, want ErrUnsupported", err)
	}

	// Indirect block-map file with holes.
	r, err = fsys.Open("sparse_ind")
	if err != nil {
		t.Fatalf("Open(sparse_ind): %v", err)
	}
	got, err = io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll(sparse_ind): %v", err)
	}
	wantInd := make([]byte, 13*4096)
	copy(wantInd[4096:8192], bytes.Repeat([]byte("C"), 4096))
	copy(wantInd[12*4096:13*4096], bytes.Repeat([]byte("D"), 4096))
	if !bytes.Equal(got, wantInd) {
		t.Fatalf("sparse_ind content mismatch")
	}
}

func TestExt464KiBBlocksAndRecLenFFFF(t *testing.T) {
	incompat := uint32(ext4IncompatFiletype | ext4IncompatExtents | ext4Incompat64Bit)
	s := newSynthExt4(6, incompat, 512, 8) // 64 KiB blocks, 512-byte inodes

	// Root dir has 2 blocks (block 4 = fake empty/dx_node with rec_len=0xFFFF, block 5 = real entries).
	s.setInode(2, ext4ModeIFDIR|0755, 2*65536, 256, ext4InodeFlagExtents, singleExtentIBlock(0, 2, 4))
	s.writeDirBlock(4, []synthDirEnt{
		{ino: 0, name: "", fileType: 0}, // rec_len encodes as 0xFFFF for 65536
	})
	s.writeDirBlock(5, []synthDirEnt{
		{ino: 2, name: ".", fileType: 2},
		{ino: 2, name: "..", fileType: 2},
		{ino: 3, name: "bigblock.txt", fileType: 1},
	})
	copy(s.blockSlice(6), []byte("64k block ok"))
	s.setInode(3, ext4ModeIFREG|0644, 12, 128, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 6))

	fsys, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenExt4(64k): %v", err)
	}
	r, err := fsys.Open("bigblock.txt")
	if err != nil {
		t.Fatalf("Open(bigblock.txt): %v", err)
	}
	got, err := io.ReadAll(r)
	if err != nil || string(got) != "64k block ok" {
		t.Fatalf("bigblock.txt = (%q, %v), want %q", string(got), err, "64k block ok")
	}
}

func TestExt4CorruptExtents(t *testing.T) {
	cases := []struct {
		name  string
		setup func(s *synthExt4)
	}{
		{
			name: "bad-magic",
			setup: func(s *synthExt4) {
				var ib [60]byte
				binary.LittleEndian.PutUint16(ib[0:2], 0xDEAD)
				s.setInode(3, ext4ModeIFREG|0644, 10, 8, ext4InodeFlagExtents, ib[:])
			},
		},
		{
			name: "depth-over-5",
			setup: func(s *synthExt4) {
				var ib [60]byte
				writeExtentHeader(ib[:], 1, 4, 6)
				writeExtentIndex(ib[:], 0, 0, 5)
				s.setInode(3, ext4ModeIFREG|0644, 10, 8, ext4InodeFlagExtents, ib[:])
			},
		},
		{
			name: "entries-over-max",
			setup: func(s *synthExt4) {
				var ib [60]byte
				writeExtentHeader(ib[:], 5, 4, 0)
				s.setInode(3, ext4ModeIFREG|0644, 10, 8, ext4InodeFlagExtents, ib[:])
			},
		},
		{
			name: "max-over-container",
			setup: func(s *synthExt4) {
				var ib [60]byte
				writeExtentHeader(ib[:], 1, 10, 0)
				writeExtentLeaf(ib[:], 0, 0, 1, 5)
				s.setInode(3, ext4ModeIFREG|0644, 10, 8, ext4InodeFlagExtents, ib[:])
			},
		},
		{
			name: "overlapping-extents",
			setup: func(s *synthExt4) {
				var ib [60]byte
				writeExtentHeader(ib[:], 2, 4, 0)
				writeExtentLeaf(ib[:], 0, 0, 2, 5)
				writeExtentLeaf(ib[:], 1, 1, 1, 7)
				s.setInode(3, ext4ModeIFREG|0644, 8192, 24, ext4InodeFlagExtents, ib[:])
			},
		},
		{
			name: "child-depth-cycle",
			setup: func(s *synthExt4) {
				// Index at depth 1 points to block 5 which also claims depth 1.
				blk5 := s.blockSlice(5)
				writeExtentHeader(blk5, 1, 340, 1)
				writeExtentIndex(blk5, 0, 0, 5)
				var ib [60]byte
				writeExtentHeader(ib[:], 1, 4, 1)
				writeExtentIndex(ib[:], 0, 0, 5)
				s.setInode(3, ext4ModeIFREG|0644, 10, 8, ext4InodeFlagExtents, ib[:])
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			incompat := uint32(ext4IncompatFiletype | ext4IncompatExtents | ext4Incompat64Bit)
			s := newSynthExt4(2, incompat, 256, 16)
			s.setInode(2, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 4))
			s.writeDirBlock(4, []synthDirEnt{
				{ino: 2, name: ".", fileType: 2},
				{ino: 2, name: "..", fileType: 2},
				{ino: 3, name: "bad", fileType: 1},
			})
			tc.setup(s)

			fsys, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), DefaultLimits())
			if err != nil {
				t.Fatalf("OpenExt4: %v", err)
			}
			r, err := fsys.Open("bad")
			if err != nil {
				if !errors.Is(err, ErrFormat) {
					t.Fatalf("Open(bad) = %v, want ErrFormat", err)
				}
				return
			}
			if _, err := io.ReadAll(r); !errors.Is(err, ErrFormat) {
				t.Fatalf("ReadAll(bad) = %v, want ErrFormat", err)
			}
		})
	}
}

func fuzzReadFile(t *testing.T, fsys FS, path string, maxFileSize int64) {
	t.Helper()
	r, err := fsys.Open(path)
	if err != nil {
		return
	}
	n, err := io.CopyN(io.Discard, r, maxFileSize+1)
	if n > maxFileSize {
		t.Fatalf("Open(%q) returned %d bytes, exceeds MaxFileSize %d", path, n, maxFileSize)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return
	}
}

func FuzzExt4(f *testing.F) {
	for _, name := range []string{
		"ext4-4k.img.gz",
		"ext2-1k-indirect.img.gz",
		"ext4-sar.img.gz",
	} {
		f.Add(loadGzipTestImage(f, name))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		lim := Limits{
			MaxFileSize:   4 << 20,
			MaxDirEntries: 500,
			MaxDepth:      16,
			MaxSymlinks:   4,
			MaxMetadata:   4 << 20,
			MaxReadBytes:  8 << 20,
		}
		cr := &CountingReaderAt{R: bytes.NewReader(data), Max: lim.MaxReadBytes}
		fsys, err := OpenExt4(cr, int64(len(data)), lim)
		if cr.Read > lim.MaxReadBytes {
			t.Fatalf("OpenExt4 exceeded MaxReadBytes: %d > %d", cr.Read, lim.MaxReadBytes)
		}
		if err != nil {
			return
		}

		ef := fsys.(*ext4FS)
		checkLimits := func() {
			if cr.Read > lim.MaxReadBytes {
				t.Fatalf("exceeded MaxReadBytes: %d > %d", cr.Read, lim.MaxReadBytes)
			}
			if used := ef.metaBytesUsed(); used > lim.MaxMetadata {
				t.Fatalf("exceeded MaxMetadata: %d > %d", used, lim.MaxMetadata)
			}
		}
		checkLimits()

		_, _ = fsys.Lstat("")
		_, _ = fsys.Lstat(".")
		entries, err := fsys.ReadDir("")
		checkLimits()
		if err == nil {
			if len(entries) > lim.MaxDirEntries {
				t.Fatalf("ReadDir(\"\") returned %d entries, MaxDirEntries=%d", len(entries), lim.MaxDirEntries)
			}
			filesOpened := 0
			for i, e := range entries {
				if i >= 16 {
					break
				}
				_, _ = fsys.Lstat(e.Name)
				if e.Mode&fs.ModeSymlink != 0 {
					_, _ = fsys.Readlink(e.Name)
				} else if e.Mode.IsDir() {
					sub, serr := fsys.ReadDir(e.Name)
					if serr == nil && len(sub) > lim.MaxDirEntries {
						t.Fatalf("ReadDir(%q) returned %d entries, MaxDirEntries=%d", e.Name, len(sub), lim.MaxDirEntries)
					}
					for j, se := range sub {
						if j >= 8 {
							break
						}
						p := e.Name + "/" + se.Name
						_, _ = fsys.Lstat(p)
						if se.Mode&fs.ModeSymlink != 0 {
							_, _ = fsys.Readlink(p)
						} else if se.Mode.IsRegular() && filesOpened < 8 {
							filesOpened++
							fuzzReadFile(t, fsys, p, lim.MaxFileSize)
						}
					}
				} else if e.Mode.IsRegular() && filesOpened < 8 {
					filesOpened++
					fuzzReadFile(t, fsys, e.Name, lim.MaxFileSize)
				}
				checkLimits()
			}
		}

		for _, p := range []string{
			"system/build.prop",
			"build.prop",
			"lib/libbar.so",
			"system/bin/linker_abs",
			"../../../build.prop",
		} {
			_, _ = fsys.Lstat(p)
			_, _ = fsys.Readlink(p)
			fuzzReadFile(t, fsys, p, lim.MaxFileSize)
			checkLimits()
		}
	})
}

func TestExt4ReadDirNameLenAndBudget(t *testing.T) {
	t.Run("name-len-over-255-without-filetype", func(t *testing.T) {
		incompat := uint32(ext4IncompatExtents | ext4Incompat64Bit) // no ext4IncompatFiletype
		s := newSynthExt4(2, incompat, 256, 16)
		s.setInode(2, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 4))

		var emptyIB [60]byte
		writeExtentHeader(emptyIB[:], 0, 4, 0)
		s.setInode(3, ext4ModeIFREG|0644, 0, 0, ext4InodeFlagExtents, emptyIB[:])

		// Hand-craft a directory entry with 16-bit name_len = 300 (> 255).
		longName := strings.Repeat("a", 300)
		b := s.blockSlice(4)
		binary.LittleEndian.PutUint32(b[0:4], 3)
		binary.LittleEndian.PutUint16(b[4:6], 4096)
		binary.LittleEndian.PutUint16(b[6:8], uint16(len(longName)))
		copy(b[8:8+len(longName)], longName)

		fsys, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), DefaultLimits())
		if err != nil {
			t.Fatalf("OpenExt4: %v", err)
		}
		if _, err := fsys.ReadDir(""); !errors.Is(err, ErrFormat) {
			t.Fatalf("ReadDir(name_len=300) = %v, want ErrFormat", err)
		}
		if _, err := fsys.Lstat(longName); !errors.Is(err, ErrFormat) {
			t.Fatalf("Lstat(name_len=300) = %v, want ErrFormat", err)
		}
	})

	t.Run("dir-scan-capped-by-max-metadata", func(t *testing.T) {
		incompat := uint32(ext4IncompatFiletype | ext4IncompatExtents | ext4Incompat64Bit)
		s := newSynthExt4(2, incompat, 256, 16)
		s.setInode(2, ext4ModeIFDIR|0755, 8*4096, 64, ext4InodeFlagExtents, singleExtentIBlock(0, 8, 4))
		s.writeDirBlock(4, []synthDirEnt{
			{ino: 2, name: ".", fileType: 2},
			{ino: 2, name: "..", fileType: 2},
		})
		for blk := uint64(5); blk < 12; blk++ {
			s.writeDirBlock(blk, []synthDirEnt{{ino: 0, name: "", fileType: 0}})
		}

		lim := DefaultLimits()
		lim.MaxMetadata = 16384 // smaller than 32 KiB directory
		fsys, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), lim)
		if err != nil {
			t.Fatalf("OpenExt4: %v", err)
		}
		if _, err := fsys.ReadDir(""); !errors.Is(err, ErrLimit) {
			t.Fatalf("ReadDir(32K dir with MaxMetadata=16K) = %v, want ErrLimit", err)
		}
	})

	t.Run("readdir-entries-budget", func(t *testing.T) {
		incompat := uint32(ext4IncompatFiletype | ext4IncompatExtents | ext4Incompat64Bit)
		s := newSynthExt4(2, incompat, 256, 16)
		s.setInode(2, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 4))

		var emptyIB [60]byte
		writeExtentHeader(emptyIB[:], 0, 4, 0)
		s.setInode(3, ext4ModeIFREG|0644, 0, 0, ext4InodeFlagExtents, emptyIB[:])

		const count = 120
		ents := make([]synthDirEnt, 0, count+2)
		ents = append(ents, synthDirEnt{ino: 2, name: ".", fileType: 2})
		ents = append(ents, synthDirEnt{ino: 2, name: "..", fileType: 2})
		for i := 0; i < count; i++ {
			ents = append(ents, synthDirEnt{ino: 3, name: fmt.Sprintf("e%03d", i), fileType: 1})
		}
		s.writeDirBlock(4, ents)

		limTight := DefaultLimits()
		limTight.MaxMetadata = 12000 // fixed overhead 5128 leaves 6872 < 120*(4+96)
		fsysTight, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), limTight)
		if err != nil {
			t.Fatalf("OpenExt4(tight): %v", err)
		}
		if _, err := fsysTight.ReadDir(""); !errors.Is(err, ErrLimit) {
			t.Fatalf("ReadDir(tight) = %v, want ErrLimit", err)
		}
		if used := fsysTight.(*ext4FS).metaBytesUsed(); used > limTight.MaxMetadata {
			t.Fatalf("metaBytesUsed = %d > MaxMetadata %d", used, limTight.MaxMetadata)
		}

		limOK := DefaultLimits()
		limOK.MaxMetadata = 24000
		fsysOK, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), limOK)
		if err != nil {
			t.Fatalf("OpenExt4(ok): %v", err)
		}
		got, err := fsysOK.ReadDir("")
		if err != nil {
			t.Fatalf("ReadDir(ok): %v", err)
		}
		if len(got) != count {
			t.Fatalf("ReadDir(ok) returned %d entries, want %d", len(got), count)
		}
		if used := fsysOK.(*ext4FS).metaBytesUsed(); used > limOK.MaxMetadata {
			t.Fatalf("metaBytesUsed = %d > MaxMetadata %d", used, limOK.MaxMetadata)
		}
	})
}

func TestExt4DirectoryCycle(t *testing.T) {
	incompat := uint32(ext4IncompatFiletype | ext4IncompatExtents | ext4Incompat64Bit)
	s := newSynthExt4(2, incompat, 256, 16)

	s.setInode(2, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 4))
	s.writeDirBlock(4, []synthDirEnt{
		{ino: 2, name: ".", fileType: 2},
		{ino: 2, name: "..", fileType: 2},
		{ino: 2, name: "selfdir", fileType: 2},
		{ino: 3, name: "sub", fileType: 2},
		{ino: 4, name: "file", fileType: 1},
	})

	s.setInode(3, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 5))
	s.writeDirBlock(5, []synthDirEnt{
		{ino: 3, name: ".", fileType: 2},
		{ino: 2, name: "..", fileType: 2},
		{ino: 3, name: "back", fileType: 2},
		{ino: 2, name: "toroot", fileType: 2},
		{ino: 4, name: "ok", fileType: 1},
	})

	copy(s.blockSlice(6), []byte("hello"))
	s.setInode(4, ext4ModeIFREG|0644, 5, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 6))

	fsys, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenExt4: %v", err)
	}

	if _, err := fsys.ReadDir(""); !errors.Is(err, ErrFormat) {
		t.Fatalf("ReadDir(root with selfdir) = %v, want ErrFormat", err)
	}
	if _, err := fsys.Lstat("selfdir"); !errors.Is(err, ErrFormat) {
		t.Fatalf("Lstat(selfdir) = %v, want ErrFormat", err)
	}
	if _, err := fsys.Open("selfdir/file"); !errors.Is(err, ErrFormat) {
		t.Fatalf("Open(selfdir/file) = %v, want ErrFormat", err)
	}
	if ent, err := fsys.Lstat("sub"); err != nil || !ent.Mode.IsDir() {
		t.Fatalf("Lstat(sub) = (%+v, %v), want dir", ent, err)
	}
	if _, err := fsys.ReadDir("sub"); !errors.Is(err, ErrFormat) {
		t.Fatalf("ReadDir(sub with cycle) = %v, want ErrFormat", err)
	}
	if _, err := fsys.Lstat("sub/back"); !errors.Is(err, ErrFormat) {
		t.Fatalf("Lstat(sub/back) = %v, want ErrFormat", err)
	}
	if _, err := fsys.Lstat("sub/toroot"); !errors.Is(err, ErrFormat) {
		t.Fatalf("Lstat(sub/toroot) = %v, want ErrFormat", err)
	}
	if _, err := fsys.Open("sub/back/ok"); !errors.Is(err, ErrFormat) {
		t.Fatalf("Open(sub/back/ok) = %v, want ErrFormat", err)
	}
	r, err := fsys.Open("sub/ok")
	if err != nil {
		t.Fatalf("Open(sub/ok): %v", err)
	}
	got, err := io.ReadAll(r)
	if err != nil || string(got) != "hello" {
		t.Fatalf("ReadAll(sub/ok) = (%q, %v), want %q", string(got), err, "hello")
	}
}

func TestExt4ExtentBinarySearch(t *testing.T) {
	incompat := uint32(ext4IncompatFiletype | ext4IncompatExtents | ext4Incompat64Bit)
	s := newSynthExt4(2, incompat, 256, 16) // 4 KiB blocks

	s.setInode(2, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 3))
	s.writeDirBlock(3, []synthDirEnt{
		{ino: 2, name: ".", fileType: 2},
		{ino: 2, name: "..", fileType: 2},
		{ino: 3, name: "many_extents", fileType: 1},
		{ino: 4, name: "bad_tail_extent", fileType: 1},
	})

	// Shared data block 8 filled with 'Z'.
	copy(s.blockSlice(8), bytes.Repeat([]byte("Z"), 4096))

	// Depth-2 extent tree: root (depth 2) -> index block 4 (depth 1) -> leaves 5, 6, 7 (300 extents each).
	const perLeaf = 300
	idxBlk := s.blockSlice(4)
	writeExtentHeader(idxBlk, 3, 340, 1)
	for c := 0; c < 3; c++ {
		baseLogical := uint32(c * perLeaf * 2)
		leafBlkNum := uint64(5 + c)
		writeExtentIndex(idxBlk, c, baseLogical, leafBlkNum)

		leaf := s.blockSlice(leafBlkNum)
		writeExtentHeader(leaf, perLeaf, 340, 0)
		for i := 0; i < perLeaf; i++ {
			writeExtentLeaf(leaf, i, baseLogical+uint32(i*2), 1, 8)
		}
	}
	var ib3 [60]byte
	writeExtentHeader(ib3[:], 1, 4, 2)
	writeExtentIndex(ib3[:], 0, 0, 4)
	const totalBlocks = 3*perLeaf*2 - 1 // 1799 blocks (even=data, odd=hole)
	const totalSize = int64(totalBlocks) * 4096
	s.setInode(3, ext4ModeIFREG|0644, uint64(totalSize), 8, ext4InodeFlagExtents, ib3[:])

	// Corrupt leaf block 9: valid entries 0..298, overlapping entry 299 at the tail.
	badLeaf := s.blockSlice(9)
	writeExtentHeader(badLeaf, perLeaf, 340, 0)
	for i := 0; i < perLeaf-1; i++ {
		writeExtentLeaf(badLeaf, i, uint32(i*2), 1, 8)
	}
	writeExtentLeaf(badLeaf, perLeaf-1, uint32((perLeaf-2)*2), 1, 8)
	var ib4 [60]byte
	writeExtentHeader(ib4[:], 1, 4, 1)
	writeExtentIndex(ib4[:], 0, 0, 9)
	s.setInode(4, ext4ModeIFREG|0644, 4096, 8, ext4InodeFlagExtents, ib4[:])

	fsys, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenExt4: %v", err)
	}

	r, err := fsys.Open("many_extents")
	if err != nil {
		t.Fatalf("Open(many_extents): %v", err)
	}
	var buf [1024]byte
	var pos int64
	for {
		n, err := r.Read(buf[:])
		if n > 0 {
			for i := 0; i < n; i++ {
				blk := (pos + int64(i)) / 4096
				want := byte(0)
				if blk%2 == 0 {
					want = 'Z'
				}
				if buf[i] != want {
					t.Fatalf("offset %d (block %d): got 0x%02x, want 0x%02x", pos+int64(i), blk, buf[i], want)
				}
			}
			pos += int64(n)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Read(many_extents) at %d: %v", pos, err)
		}
	}
	if pos != totalSize {
		t.Fatalf("read %d bytes, want %d", pos, totalSize)
	}

	// Reading even 1 byte from bad_tail_extent must reject the overlapping tail entry.
	rBad, err := fsys.Open("bad_tail_extent")
	if err != nil {
		t.Fatalf("Open(bad_tail_extent): %v", err)
	}
	var one [1]byte
	if _, err := rBad.Read(one[:]); !errors.Is(err, ErrFormat) {
		t.Fatalf("Read(bad_tail_extent) = %v, want ErrFormat", err)
	}
}

func TestExt4EmptySymlinkAndTrailingSlash(t *testing.T) {
	incompat := uint32(ext4IncompatFiletype | ext4IncompatExtents | ext4Incompat64Bit)
	s := newSynthExt4(2, incompat, 256, 16)

	s.setInode(2, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 4))
	s.writeDirBlock(4, []synthDirEnt{
		{ino: 2, name: ".", fileType: 2},
		{ino: 2, name: "..", fileType: 2},
		{ino: 3, name: "empty_link", fileType: 7},
		{ino: 4, name: "dir_link", fileType: 7},
		{ino: 5, name: "subdir", fileType: 2},
		{ino: 6, name: "f", fileType: 1},
	})

	s.setInode(3, ext4ModeIFLNK|0777, 0, 0, 0, nil)
	s.setInode(4, ext4ModeIFLNK|0777, 6, 0, 0, []byte("subdir"))
	s.setInode(5, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 5))
	s.writeDirBlock(5, []synthDirEnt{
		{ino: 5, name: ".", fileType: 2},
		{ino: 2, name: "..", fileType: 2},
		{ino: 6, name: "f", fileType: 1},
	})
	copy(s.blockSlice(6), []byte("hi"))
	s.setInode(6, ext4ModeIFREG|0644, 2, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 6))

	fsys, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenExt4: %v", err)
	}

	if _, err := fsys.Readlink("empty_link"); !errors.Is(err, ErrFormat) {
		t.Fatalf("Readlink(empty_link) = %v, want ErrFormat", err)
	}
	if _, err := fsys.Open("empty_link"); !errors.Is(err, ErrFormat) {
		t.Fatalf("Open(empty_link) = %v, want ErrFormat", err)
	}

	// Lstat and Readlink must not follow the final symlink even with a trailing slash.
	ent, err := fsys.Lstat("dir_link/")
	if err != nil {
		t.Fatalf("Lstat(dir_link/): %v", err)
	}
	if ent.Mode&fs.ModeSymlink == 0 {
		t.Fatalf("Lstat(dir_link/) mode = %v, want symlink", ent.Mode)
	}
	target, err := fsys.Readlink("dir_link/")
	if err != nil || target != "subdir" {
		t.Fatalf("Readlink(dir_link/) = (%q, %v), want (%q, nil)", target, err, "subdir")
	}

	// ReadDir follows the symlink; Open on a regular file with trailing slash fails.
	entries, err := fsys.ReadDir("dir_link/")
	if err != nil || len(entries) != 1 || entries[0].Name != "f" {
		t.Fatalf("ReadDir(dir_link/) = (%+v, %v), want [f]", entries, err)
	}
	if _, err := fsys.Open("f/"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open(f/) = %v, want ErrNotFound", err)
	}
}

func TestExt4DeepSymlinkSplit(t *testing.T) {
	incompat := uint32(ext4IncompatFiletype | ext4IncompatExtents | ext4Incompat64Bit)
	s := newSynthExt4(2, incompat, 256, 16)

	s.setInode(2, ext4ModeIFDIR|0755, 4096, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 4))
	s.writeDirBlock(4, []synthDirEnt{
		{ino: 2, name: ".", fileType: 2},
		{ino: 2, name: "..", fileType: 2},
		{ino: 3, name: "deep_link", fileType: 7},
	})

	target := strings.Repeat("a/", 2000) // 4000 bytes, 2000 components
	copy(s.blockSlice(5), []byte(target))
	s.setInode(3, ext4ModeIFLNK|0777, uint64(len(target)), 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, 5))

	fsys, err := OpenExt4(bytes.NewReader(s.buf), int64(len(s.buf)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenExt4: %v", err)
	}
	if _, err := fsys.Open("deep_link"); !errors.Is(err, ErrLimit) {
		t.Fatalf("Open(deep_link) = %v, want ErrLimit", err)
	}
	if _, err := fsys.Lstat(strings.Repeat("a/", 1000)); !errors.Is(err, ErrLimit) {
		t.Fatalf("Lstat(1000-component path) = %v, want ErrLimit", err)
	}
}

// An empty Limits means the defaults, as for the other readers.
func TestExt4EmptyLimitsAreTheDefaults(t *testing.T) {
	img := loadGzipTestImage(t, "ext4-4k.img.gz")
	if _, err := OpenExt4(bytes.NewReader(img), int64(len(img)), Limits{}); err != nil {
		t.Fatalf("OpenExt4 with Limits{}: %v", err)
	}
}
