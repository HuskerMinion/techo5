package extract

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

type twrpTestManifestEntry struct {
	relPath string
	shaHex  string
}

type twrpTestSymlinkEntry struct {
	relPath string
	target  string
}

func twrpTestReadFile(t testing.TB, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", rel))
	if err != nil {
		t.Fatalf("read testdata/%s: %v", rel, err)
	}
	return b
}

func twrpTestGunzip(t testing.TB, gzBytes []byte) []byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gz.Close()
	out, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return out
}

func twrpTestLoadManifest(t *testing.T) []twrpTestManifestEntry {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "MANIFEST.sha256"))
	if err != nil {
		t.Fatalf("open MANIFEST.sha256: %v", err)
	}
	defer f.Close()

	var out []twrpTestManifestEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("bad manifest line %q", line)
		}
		out = append(out, twrpTestManifestEntry{
			relPath: strings.TrimPrefix(fields[1], "./"),
			shaHex:  fields[0],
		})
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan MANIFEST.sha256: %v", err)
	}
	return out
}

func twrpTestLoadSymlinks(t *testing.T) []twrpTestSymlinkEntry {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "SYMLINKS.txt"))
	if err != nil {
		t.Fatalf("open SYMLINKS.txt: %v", err)
	}
	defer f.Close()

	var out []twrpTestSymlinkEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		left, right, ok := strings.Cut(line, " -> ")
		if !ok {
			t.Fatalf("bad SYMLINKS.txt line %q", line)
		}
		out = append(out, twrpTestSymlinkEntry{
			relPath: strings.TrimPrefix(strings.TrimSpace(left), "./"),
			target:  strings.TrimSpace(right),
		})
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan SYMLINKS.txt: %v", err)
	}
	return out
}

func twrpTestSplitParts(data []byte, cuts ...int) []func() (io.Reader, error) {
	var parts []func() (io.Reader, error)
	prev := 0
	for _, c := range cuts {
		if c < prev {
			c = prev
		}
		if c > len(data) {
			c = len(data)
		}
		chunk := data[prev:c]
		parts = append(parts, func() (io.Reader, error) {
			return bytes.NewReader(chunk), nil
		})
		prev = c
	}
	tail := data[prev:]
	parts = append(parts, func() (io.Reader, error) {
		return bytes.NewReader(tail), nil
	})
	return parts
}

func twrpTestReadSHA256(t *testing.T, fsys FS, p string) (string, int64) {
	t.Helper()
	r, err := fsys.Open(p)
	if err != nil {
		t.Fatalf("Open(%q): %v", p, err)
	}
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		t.Fatalf("Read(%q): %v", p, err)
	}
	return hex.EncodeToString(h.Sum(nil)), n
}

func twrpTestBuildTar(t testing.TB, entries []struct {
	hdr  tar.Header
	body []byte
}, compress bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	var tw *tar.Writer
	var gw *gzip.Writer
	if compress {
		gw = gzip.NewWriter(&buf)
		tw = tar.NewWriter(gw)
	} else {
		tw = tar.NewWriter(&buf)
	}
	for _, e := range entries {
		h := e.hdr
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatalf("tar WriteHeader(%q): %v", h.Name, err)
		}
		if len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatalf("tar Write(%q): %v", h.Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	if gw != nil {
		if err := gw.Close(); err != nil {
			t.Fatalf("gzip Close: %v", err)
		}
	}
	return buf.Bytes()
}

func TestTarStreamTWRP(t *testing.T) {
	gzData := twrpTestReadFile(t, "twrp-system.tar.gz")
	plainData := twrpTestGunzip(t, gzData)
	manifest := twrpTestLoadManifest(t)
	symlinks := twrpTestLoadSymlinks(t)

	manifestMap := make(map[string]string, len(manifest))
	for _, m := range manifest {
		manifestMap[m.relPath] = m.shaHex
	}

	modes := []struct {
		name  string
		parts []func() (io.Reader, error)
	}{
		{
			name:  "plain-1part",
			parts: twrpTestSplitParts(plainData),
		},
		{
			name:  "plain-3parts",
			parts: twrpTestSplitParts(plainData, len(plainData)/3+17, 2*len(plainData)/3+31),
		},
		{
			name:  "gzip-1part",
			parts: twrpTestSplitParts(gzData),
		},
		{
			name:  "gzip-3parts",
			parts: twrpTestSplitParts(gzData, len(gzData)/3+13, 2*len(gzData)/3+29),
		},
		{
			name:  "gzip-3parts-split-magic",
			parts: twrpTestSplitParts(gzData, 1, len(gzData)/2),
		},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			fsys, err := OpenTarStream(tc.parts, func(string) bool { return true }, DefaultLimits())
			if err != nil {
				t.Fatalf("OpenTarStream(%s): %v", tc.name, err)
			}

			// Verify every regular file in MANIFEST.sha256.
			for _, m := range manifest {
				ent, err := fsys.Lstat(m.relPath)
				if err != nil {
					t.Fatalf("Lstat(%q): %v", m.relPath, err)
				}
				if !ent.Mode.IsRegular() {
					t.Fatalf("Lstat(%q): expected regular, got %v", m.relPath, ent.Mode)
				}
				if ent.Name != path.Base(m.relPath) {
					t.Fatalf("Lstat(%q): Name=%q want %q", m.relPath, ent.Name, path.Base(m.relPath))
				}
				gotHex, n := twrpTestReadSHA256(t, fsys, m.relPath)
				if n != ent.Size {
					t.Fatalf("Open(%q): read %d bytes, Lstat.Size=%d", m.relPath, n, ent.Size)
				}
				if gotHex != m.shaHex {
					t.Fatalf("Open(%q): sha256=%s want %s", m.relPath, gotHex, m.shaHex)
				}
			}

			// Verify every symlink target and resolution.
			for _, sl := range symlinks {
				ent, err := fsys.Lstat(sl.relPath)
				if err != nil {
					t.Fatalf("Lstat(%q): %v", sl.relPath, err)
				}
				if ent.Mode&fs.ModeSymlink == 0 {
					t.Fatalf("Lstat(%q): expected symlink, got %v", sl.relPath, ent.Mode)
				}
				if ent.Size != int64(len(sl.target)) {
					t.Fatalf("Lstat(%q): Size=%d want %d", sl.relPath, ent.Size, len(sl.target))
				}
				gotTarget, err := fsys.Readlink(sl.relPath)
				if err != nil {
					t.Fatalf("Readlink(%q): %v", sl.relPath, err)
				}
				if gotTarget != sl.target {
					t.Fatalf("Readlink(%q): got %q want %q", sl.relPath, gotTarget, sl.target)
				}
			}

			// All three symlinks resolve inside the system/ tree.
			linkChecks := []struct {
				linkPath   string
				targetPath string
			}{
				{"system/bin/linker_abs", "system/bin/linker"},
				{"system/lib64/libpryon.AMAZON.so", "system/lib/libpryon.so"},
				{"system/lib/libbar.so", "system/lib/libfoo.so"},
			}
			for _, lc := range linkChecks {
				gotHex, _ := twrpTestReadSHA256(t, fsys, lc.linkPath)
				if gotHex != manifestMap[lc.targetPath] {
					t.Fatalf("Open(%q) sha256=%s want %s", lc.linkPath, gotHex, manifestMap[lc.targetPath])
				}
			}

			// Directory listings.
			rootEntries, err := fsys.ReadDir("")
			if err != nil {
				t.Fatalf("ReadDir(root): %v", err)
			}
			if len(rootEntries) != 1 || rootEntries[0].Name != "system" || !rootEntries[0].Mode.IsDir() {
				t.Fatalf("ReadDir(root): got %+v, want [system dir]", rootEntries)
			}

			manyEntries, err := fsys.ReadDir("system/manydir")
			if err != nil {
				t.Fatalf("ReadDir(system/manydir): %v", err)
			}
			if len(manyEntries) != 400 {
				t.Fatalf("ReadDir(system/manydir): got %d entries, want 400", len(manyEntries))
			}

			// Not-found and wrong-type calls.
			for _, bad := range []string{"nonexistent", "system/nonexistent", "system/build.prop/child"} {
				if _, err := fsys.Lstat(bad); !errors.Is(err, ErrNotFound) {
					t.Fatalf("Lstat(%q): got %v, want ErrNotFound", bad, err)
				}
				if _, err := fsys.Open(bad); !errors.Is(err, ErrNotFound) {
					t.Fatalf("Open(%q): got %v, want ErrNotFound", bad, err)
				}
				if _, err := fsys.ReadDir(bad); !errors.Is(err, ErrNotFound) {
					t.Fatalf("ReadDir(%q): got %v, want ErrNotFound", bad, err)
				}
				if _, err := fsys.Readlink(bad); !errors.Is(err, ErrNotFound) {
					t.Fatalf("Readlink(%q): got %v, want ErrNotFound", bad, err)
				}
			}
			if _, err := fsys.Open("system/lib"); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("Open(system/lib): got %v, want ErrUnsupported", err)
			}
			if _, err := fsys.ReadDir("system/build.prop"); !errors.Is(err, ErrFormat) {
				t.Fatalf("ReadDir(system/build.prop): got %v, want ErrFormat", err)
			}
			if _, err := fsys.Readlink("system/build.prop"); !errors.Is(err, ErrFormat) {
				t.Fatalf("Readlink(system/build.prop): got %v, want ErrFormat", err)
			}
		})
	}
}

func TestTarStreamSelectiveWant(t *testing.T) {
	gzData := twrpTestReadFile(t, "twrp-system.tar.gz")
	manifest := twrpTestLoadManifest(t)
	symlinks := twrpTestLoadSymlinks(t)
	manifestMap := make(map[string]string, len(manifest))
	for _, m := range manifest {
		manifestMap[m.relPath] = m.shaHex
	}

	wantSet := map[string]bool{
		"system/build.prop":      true,
		"system/lib/libpryon.so": true,
	}

	fsys, err := OpenTarStream(
		twrpTestSplitParts(gzData, len(gzData)/3, 2*len(gzData)/3),
		func(name string) bool { return wantSet[name] },
		DefaultLimits(),
	)
	if err != nil {
		t.Fatalf("OpenTarStream(selective): %v", err)
	}

	for name := range wantSet {
		gotHex, _ := twrpTestReadSHA256(t, fsys, name)
		if gotHex != manifestMap[name] {
			t.Fatalf("Open(%q): sha256=%s want %s", name, gotHex, manifestMap[name])
		}
	}

	// Unwanted regular files are omitted.
	for _, omit := range []string{"system/lib/libfoo.so", "system/bin/linker", "system/manydir/f000.txt"} {
		if _, err := fsys.Lstat(omit); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Lstat(%q): got %v, want ErrNotFound", omit, err)
		}
	}

	// All symlinks and directories are retained.
	for _, sl := range symlinks {
		gotTarget, err := fsys.Readlink(sl.relPath)
		if err != nil || gotTarget != sl.target {
			t.Fatalf("Readlink(%q): got (%q, %v), want (%q, nil)", sl.relPath, gotTarget, err, sl.target)
		}
	}
	if gotHex, _ := twrpTestReadSHA256(t, fsys, "system/lib64/libpryon.AMAZON.so"); gotHex != manifestMap["system/lib/libpryon.so"] {
		t.Fatalf("Open(system/lib64/libpryon.AMAZON.so): sha256=%s want %s", gotHex, manifestMap["system/lib/libpryon.so"])
	}
	if _, err := fsys.Open("system/lib/libbar.so"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open(system/lib/libbar.so) to omitted target: got %v, want ErrNotFound", err)
	}
	if entries, err := fsys.ReadDir("system/manydir"); err != nil || len(entries) != 0 {
		t.Fatalf("ReadDir(system/manydir) with unwanted files: got (%d, %v), want (0, nil)", len(entries), err)
	}
}

func TestTarStreamEncryptedAndInvalid(t *testing.T) {
	var gzJunk bytes.Buffer
	gw := gzip.NewWriter(&gzJunk)
	_, _ = gw.Write(bytes.Repeat([]byte("not-a-tar-archive-"), 64))
	_ = gw.Close()

	cases := []struct {
		name  string
		parts []func() (io.Reader, error)
	}{
		{
			name:  "no-parts",
			parts: nil,
		},
		{
			name:  "nil-part-func",
			parts: []func() (io.Reader, error){nil},
		},
		{
			name:  "empty",
			parts: twrpTestSplitParts(nil),
		},
		{
			name:  "short",
			parts: twrpTestSplitParts([]byte("hi")),
		},
		{
			name:  "openssl-encrypted-twrp",
			parts: twrpTestSplitParts(append([]byte("Salted__"), bytes.Repeat([]byte{0xab}, 1024)...)),
		},
		{
			name:  "twrp-oaf-encrypted",
			parts: twrpTestSplitParts(append([]byte("OAF\x00"), bytes.Repeat([]byte{0xcd}, 1024)...)),
		},
		{
			name:  "all-zeros-1024",
			parts: twrpTestSplitParts(make([]byte, 1024)),
		},
		{
			name:  "gzipped-non-tar",
			parts: twrpTestSplitParts(gzJunk.Bytes()),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := OpenTarStream(tc.parts, nil, DefaultLimits())
			if !errors.Is(err, ErrFormat) {
				t.Fatalf("OpenTarStream(%s): got %v, want ErrFormat", tc.name, err)
			}
		})
	}
}

func TestTarStreamSyntheticAndLimits(t *testing.T) {
	t.Run("path-normalization-and-skip-large-unwanted", func(t *testing.T) {
		archive := twrpTestBuildTar(t, []struct {
			hdr  tar.Header
			body []byte
		}{
			{hdr: tar.Header{Name: "./system/keep.txt", Mode: 0o644}, body: []byte("kept")},
			{hdr: tar.Header{Name: "system/big-skip.bin", Mode: 0o644}, body: bytes.Repeat([]byte("X"), 4096)},
			{hdr: tar.Header{Name: "./system/loop", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "loop"}},
		}, false)

		lim := DefaultLimits()
		lim.MaxFileSize = 100
		fsys, err := OpenTarStream(
			twrpTestSplitParts(archive),
			func(name string) bool { return name == "system/keep.txt" },
			lim,
		)
		if err != nil {
			t.Fatalf("OpenTarStream: %v", err)
		}
		r, err := fsys.Open("system/keep.txt")
		if err != nil {
			t.Fatalf("Open(system/keep.txt): %v", err)
		}
		got, err := io.ReadAll(r)
		if err != nil || string(got) != "kept" {
			t.Fatalf("keep.txt: got (%q, %v), want (%q, nil)", string(got), err, "kept")
		}
		if _, err := fsys.Open("system/loop"); !errors.Is(err, ErrLimit) {
			t.Fatalf("Open(system/loop): got %v, want ErrLimit", err)
		}
	})

	t.Run("path-traversal-refused", func(t *testing.T) {
		archive := twrpTestBuildTar(t, []struct {
			hdr  tar.Header
			body []byte
		}{
			{hdr: tar.Header{Name: "system/../escape.txt", Mode: 0o644}, body: []byte("bad")},
		}, false)
		if _, err := OpenTarStream(twrpTestSplitParts(archive), nil, DefaultLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("OpenTarStream(traversal): got %v, want ErrFormat", err)
		}
	})

	t.Run("MaxFileSize", func(t *testing.T) {
		archive := twrpTestBuildTar(t, []struct {
			hdr  tar.Header
			body []byte
		}{
			{hdr: tar.Header{Name: "system/big.bin", Mode: 0o644}, body: bytes.Repeat([]byte("A"), 200)},
		}, false)
		lim := DefaultLimits()
		lim.MaxFileSize = 100
		if _, err := OpenTarStream(twrpTestSplitParts(archive), nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenTarStream(MaxFileSize): got %v, want ErrLimit", err)
		}
	})

	t.Run("MaxMetadata", func(t *testing.T) {
		archive := twrpTestBuildTar(t, []struct {
			hdr  tar.Header
			body []byte
		}{
			{hdr: tar.Header{Name: "system/a.bin", Mode: 0o644}, body: bytes.Repeat([]byte("A"), 300)},
			{hdr: tar.Header{Name: "system/b.bin", Mode: 0o644}, body: bytes.Repeat([]byte("B"), 300)},
		}, false)
		lim := DefaultLimits()
		lim.MaxMetadata = 500
		if _, err := OpenTarStream(twrpTestSplitParts(archive), nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenTarStream(MaxMetadata): got %v, want ErrLimit", err)
		}
	})

	t.Run("MaxDirEntries", func(t *testing.T) {
		gzData := twrpTestReadFile(t, "twrp-system.tar.gz")
		lim := DefaultLimits()
		lim.MaxDirEntries = 50
		if _, err := OpenTarStream(twrpTestSplitParts(gzData), nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenTarStream(MaxDirEntries): got %v, want ErrLimit", err)
		}
	})

	t.Run("MaxDepth", func(t *testing.T) {
		gzData := twrpTestReadFile(t, "twrp-system.tar.gz")
		lim := DefaultLimits()
		lim.MaxDepth = 2
		if _, err := OpenTarStream(twrpTestSplitParts(gzData), nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenTarStream(MaxDepth): got %v, want ErrLimit", err)
		}
	})

	t.Run("MaxReadBytes", func(t *testing.T) {
		gzData := twrpTestReadFile(t, "twrp-system.tar.gz")
		lim := DefaultLimits()
		lim.MaxReadBytes = 256
		if _, err := OpenTarStream(twrpTestSplitParts(gzData), nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenTarStream(MaxReadBytes): got %v, want ErrLimit", err)
		}
	})
}

func TestTarStreamDamagedInputs(t *testing.T) {
	gzData := twrpTestReadFile(t, "twrp-system.tar.gz")
	plainData := twrpTestGunzip(t, gzData)

	// Truncating a gzipped tar anywhere must fail (missing/corrupt gzip trailer or truncated tar).
	for _, n := range []int{0, 1, 2, 10, 64, len(gzData) / 4, len(gzData) / 2, len(gzData) - 1} {
		if n < 0 || n >= len(gzData) {
			continue
		}
		if _, err := OpenTarStream(twrpTestSplitParts(gzData[:n]), nil, DefaultLimits()); err == nil {
			t.Fatalf("gzip tar truncated to %d: expected error", n)
		}
	}

	// Truncating a plain tar mid-header must fail.
	for _, n := range []int{0, 1, 100, 511, 513, 600} {
		if n < 0 || n >= len(plainData) {
			continue
		}
		if _, err := OpenTarStream(twrpTestSplitParts(plainData[:n]), nil, DefaultLimits()); err == nil {
			t.Fatalf("plain tar truncated to %d: expected error", n)
		}
	}

	// Flipped bytes in the first tar header (checksum, magic, size, name) must fail and never panic.
	for _, off := range []int{0, 100, 124, 148, 150, 156, 257, 260, 262} {
		cp := append([]byte(nil), plainData...)
		cp[off] ^= 0xff
		if _, err := OpenTarStream(twrpTestSplitParts(cp), nil, DefaultLimits()); err == nil {
			t.Fatalf("plain tar with flipped byte at %d: expected error", off)
		}
	}

	// Flipped bytes in gzip header, payload, and CRC/ISIZE trailer must fail and never panic.
	for _, off := range []int{0, 1, 2, len(gzData) / 2, len(gzData) - 5, len(gzData) - 1} {
		cp := append([]byte(nil), gzData...)
		cp[off] ^= 0xff
		if _, err := OpenTarStream(twrpTestSplitParts(cp), nil, DefaultLimits()); err == nil {
			t.Fatalf("gzip tar with flipped byte at %d: expected error", off)
		}
	}
}

func FuzzTarStream(f *testing.F) {
	gzData := twrpTestReadFile(f, "twrp-system.tar.gz")
	f.Add(gzData)
	f.Add(twrpTestGunzip(f, gzData))
	f.Add(twrpTestBuildTar(f, []struct {
		hdr  tar.Header
		body []byte
	}{
		{hdr: tar.Header{Name: "./system/a.txt", Mode: 0o644}, body: []byte("hello")},
		{hdr: tar.Header{Name: "./system/l", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "a.txt"}},
	}, false))

	f.Fuzz(func(t *testing.T, data []byte) {
		lim := Limits{
			MaxFileSize:   256 << 10,
			MaxDirEntries: 512,
			MaxDepth:      16,
			MaxSymlinks:   8,
			MaxMetadata:   1 << 20,
			MaxReadBytes:  2 << 20,
		}

		// Test both single-part and 3-part split.
		partSets := [][]func() (io.Reader, error){
			twrpTestSplitParts(data),
			twrpTestSplitParts(data, len(data)/3, 2*len(data)/3),
		}
		for _, parts := range partSets {
			fsys, err := OpenTarStream(parts, nil, lim)
			if err != nil {
				continue
			}
			_, _ = fsys.Lstat("")
			entries, err := fsys.ReadDir("")
			if err != nil {
				continue
			}
			if len(entries) > lim.MaxDirEntries {
				t.Fatalf("ReadDir(root) returned %d > MaxDirEntries %d", len(entries), lim.MaxDirEntries)
			}
			for i, e := range entries {
				if i >= 24 {
					break
				}
				_, _ = fsys.Lstat(e.Name)
				switch {
				case e.Mode&fs.ModeSymlink != 0:
					_, _ = fsys.Readlink(e.Name)
					if r, err := fsys.Open(e.Name); err == nil {
						b, _ := io.ReadAll(r)
						if int64(len(b)) > lim.MaxFileSize {
							t.Fatalf("Open(%q) returned %d > MaxFileSize %d", e.Name, len(b), lim.MaxFileSize)
						}
					}
				case e.Mode.IsDir():
					sub, err := fsys.ReadDir(e.Name)
					if err == nil && len(sub) > lim.MaxDirEntries {
						t.Fatalf("ReadDir(%q) returned %d > MaxDirEntries %d", e.Name, len(sub), lim.MaxDirEntries)
					}
				case e.Mode.IsRegular():
					if r, err := fsys.Open(e.Name); err == nil {
						b, _ := io.ReadAll(r)
						if int64(len(b)) > lim.MaxFileSize {
							t.Fatalf("Open(%q) returned %d > MaxFileSize %d", e.Name, len(b), lim.MaxFileSize)
						}
					}
				}
			}
		}
	})
}

// TWRP finishes each part of a split backup as an archive of its own; a file only in a later part is still
// found, plain or with each part gzipped on its own, and junk after the last archive is refused.
func TestTarStreamSeparateArchiveParts(t *testing.T) {
	type ent = struct {
		hdr  tar.Header
		body []byte
	}
	for _, gz := range []bool{false, true} {
		one := twrpTestBuildTar(t, []ent{
			{hdr: tar.Header{Name: "system/", Mode: 0o755, Typeflag: tar.TypeDir}},
			{hdr: tar.Header{Name: "system/first.txt", Mode: 0o644}, body: []byte("first")},
		}, gz)
		two := twrpTestBuildTar(t, []ent{
			{hdr: tar.Header{Name: "system/lib/libwanted.so", Mode: 0o644}, body: []byte("second")},
		}, gz)
		parts := []func() (io.Reader, error){
			func() (io.Reader, error) { return bytes.NewReader(one), nil },
			func() (io.Reader, error) { return bytes.NewReader(two), nil },
		}
		fsys, err := OpenTarStream(parts, nil, DefaultLimits())
		if err != nil {
			t.Fatalf("gzip=%v: OpenTarStream: %v", gz, err)
		}
		for name, want := range map[string]string{"system/first.txt": "first", "system/lib/libwanted.so": "second"} {
			r, err := fsys.Open(name)
			if err != nil {
				t.Fatalf("gzip=%v: Open(%s): %v", gz, name, err)
			}
			if got, _ := io.ReadAll(r); string(got) != want {
				t.Errorf("gzip=%v: %s = %q, want %q", gz, name, got, want)
			}
		}
	}
	plain := twrpTestBuildTar(t, []ent{{hdr: tar.Header{Name: "system/a", Mode: 0o644}, body: []byte("a")}}, false)
	junk := append(append([]byte{}, plain...), bytes.Repeat([]byte{'J'}, 512)...)
	if _, err := OpenTarStream(twrpTestSplitParts(junk), nil, DefaultLimits()); !errors.Is(err, ErrFormat) {
		t.Errorf("junk after the archive: err = %v, want ErrFormat", err)
	}
}

func TestTarStreamSelfHardlinkAndSharedRefcount(t *testing.T) {
	type ent = struct {
		hdr  tar.Header
		body []byte
	}

	t.Run("self-hardlink-no-refund", func(t *testing.T) {
		var entries []ent
		payload := bytes.Repeat([]byte("A"), 32<<10)
		for i := 0; i < 4; i++ {
			name := fmt.Sprintf("system/f%d.bin", i)
			entries = append(entries,
				ent{hdr: tar.Header{Name: name, Mode: 0o644}, body: payload},
				ent{hdr: tar.Header{Name: name, Mode: 0o644, Typeflag: tar.TypeLink, Linkname: name}},
			)
		}
		archive := twrpTestBuildTar(t, entries, false)
		lim := DefaultLimits()
		lim.MaxMetadata = 80 << 10
		if _, err := OpenTarStream(twrpTestSplitParts(archive), nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("self-hardlink bypass err = %v, want ErrLimit", err)
		}
	})

	t.Run("shared-hardlink-refcount-retained", func(t *testing.T) {
		payloadA := bytes.Repeat([]byte("A"), 40<<10)
		payloadC := bytes.Repeat([]byte("C"), 40<<10)
		archive := twrpTestBuildTar(t, []ent{
			{hdr: tar.Header{Name: "system/a.bin", Mode: 0o644}, body: payloadA},
			{hdr: tar.Header{Name: "system/b.bin", Mode: 0o644, Typeflag: tar.TypeLink, Linkname: "system/a.bin"}},
			// Overwriting a.bin must not refund payloadA while b.bin still references it.
			{hdr: tar.Header{Name: "system/a.bin", Mode: 0o644}, body: []byte("x")},
			{hdr: tar.Header{Name: "system/c.bin", Mode: 0o644}, body: payloadC},
		}, false)
		lim := DefaultLimits()
		lim.MaxMetadata = 60 << 10
		if _, err := OpenTarStream(twrpTestSplitParts(archive), nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("shared-hardlink retained budget err = %v, want ErrLimit", err)
		}
	})

	t.Run("shared-hardlink-refund-when-last-ref-replaced", func(t *testing.T) {
		payloadA := bytes.Repeat([]byte("A"), 40<<10)
		payloadC := bytes.Repeat([]byte("C"), 40<<10)
		archive := twrpTestBuildTar(t, []ent{
			{hdr: tar.Header{Name: "system/a.bin", Mode: 0o644}, body: payloadA},
			{hdr: tar.Header{Name: "system/b.bin", Mode: 0o644, Typeflag: tar.TypeLink, Linkname: "system/a.bin"}},
			{hdr: tar.Header{Name: "system/a.bin", Mode: 0o644}, body: []byte("x")},
			{hdr: tar.Header{Name: "system/b.bin", Mode: 0o644}, body: []byte("y")},
			{hdr: tar.Header{Name: "system/c.bin", Mode: 0o644}, body: payloadC},
		}, false)
		lim := DefaultLimits()
		lim.MaxMetadata = 60 << 10
		fsys, err := OpenTarStream(twrpTestSplitParts(archive), nil, lim)
		if err != nil {
			t.Fatalf("OpenTarStream after replacing all refs: %v", err)
		}
		for name, want := range map[string][]byte{
			"system/a.bin": []byte("x"),
			"system/b.bin": []byte("y"),
			"system/c.bin": payloadC,
		} {
			r, err := fsys.Open(name)
			if err != nil {
				t.Fatalf("Open(%q): %v", name, err)
			}
			got, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("Read(%q): len=%d err=%v, want len=%d", name, len(got), err, len(want))
			}
		}
	})

	t.Run("shared-hardlink-data-intact-after-source-overwrite", func(t *testing.T) {
		orig := bytes.Repeat([]byte("H"), 1024)
		archive := twrpTestBuildTar(t, []ent{
			{hdr: tar.Header{Name: "system/a.bin", Mode: 0o644}, body: orig},
			{hdr: tar.Header{Name: "system/b.bin", Mode: 0o644, Typeflag: tar.TypeLink, Linkname: "system/a.bin"}},
			{hdr: tar.Header{Name: "system/a.bin", Mode: 0o644}, body: []byte("updated")},
		}, false)
		fsys, err := OpenTarStream(twrpTestSplitParts(archive), nil, DefaultLimits())
		if err != nil {
			t.Fatalf("OpenTarStream: %v", err)
		}
		ra, err := fsys.Open("system/a.bin")
		if err != nil {
			t.Fatalf("Open(a.bin): %v", err)
		}
		if got, _ := io.ReadAll(ra); string(got) != "updated" {
			t.Fatalf("a.bin = %q, want %q", string(got), "updated")
		}
		rb, err := fsys.Open("system/b.bin")
		if err != nil {
			t.Fatalf("Open(b.bin): %v", err)
		}
		if got, _ := io.ReadAll(rb); !bytes.Equal(got, orig) {
			t.Fatalf("b.bin len=%d differs from original hardlink target", len(got))
		}
	})
}

func TestTarStreamOverwriteExactAllocAndDirOverhead(t *testing.T) {
	type ent = struct {
		hdr  tar.Header
		body []byte
	}

	t.Run("repeated-overwrite-within-budget", func(t *testing.T) {
		var entries []ent
		for i := 0; i < 5; i++ {
			entries = append(entries, ent{
				hdr:  tar.Header{Name: "system/same.bin", Mode: 0o644},
				body: bytes.Repeat([]byte{byte('a' + i)}, 40<<10),
			})
		}
		archive := twrpTestBuildTar(t, entries, false)
		lim := DefaultLimits()
		lim.MaxMetadata = 60 << 10
		fsys, err := OpenTarStream(twrpTestSplitParts(archive), nil, lim)
		if err != nil {
			t.Fatalf("OpenTarStream repeated overwrite: %v", err)
		}
		r, err := fsys.Open("system/same.bin")
		if err != nil {
			t.Fatalf("Open(same.bin): %v", err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, bytes.Repeat([]byte{'e'}, 40<<10)) {
			t.Fatalf("same.bin content mismatch (len=%d err=%v)", len(got), err)
		}
	})

	t.Run("twrpReadExact-exact-capacity-and-maxint64", func(t *testing.T) {
		payload := bytes.Repeat([]byte("Z"), 65<<10)
		got, err := twrpReadExact(bytes.NewReader(payload), int64(len(payload)))
		if err != nil {
			t.Fatalf("twrpReadExact: %v", err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatal("twrpReadExact data mismatch")
		}
		if cap(got) != len(payload) {
			t.Fatalf("twrpReadExact cap = %d, want exact len %d", cap(got), len(payload))
		}
		if _, err := twrpReadExact(bytes.NewReader(nil), math.MaxInt64); !errors.Is(err, ErrFormat) && !errors.Is(err, ErrLimit) {
			t.Fatalf("twrpReadExact(MaxInt64) err = %v, want ErrFormat or ErrLimit", err)
		}
	})

	t.Run("empty-directory-flood-overhead", func(t *testing.T) {
		entries := make([]ent, 0, 1000)
		for i := 0; i < 1000; i++ {
			entries = append(entries, ent{
				hdr: tar.Header{
					Name:     fmt.Sprintf("system/d%04d/", i),
					Mode:     0o755,
					Typeflag: tar.TypeDir,
				},
			})
		}
		archive := twrpTestBuildTar(t, entries, false)
		lim := DefaultLimits()
		lim.MaxMetadata = 100 << 10
		if _, err := OpenTarStream(twrpTestSplitParts(archive), nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("empty directory flood err = %v, want ErrLimit", err)
		}
	})
}

func TestTarStreamNegativeAndZeroLimits(t *testing.T) {
	type ent = struct {
		hdr  tar.Header
		body []byte
	}
	archive := twrpTestBuildTar(t, []ent{
		{hdr: tar.Header{Name: "system/real.txt", Mode: 0o644}, body: []byte("ok")},
		{hdr: tar.Header{Name: "system/link.txt", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "real.txt"}},
	}, false)

	negCases := []struct {
		name string
		mod  func(*Limits)
	}{
		{"MaxFileSize", func(l *Limits) { l.MaxFileSize = -1 }},
		{"MaxDirEntries", func(l *Limits) { l.MaxDirEntries = -1 }},
		{"MaxDepth", func(l *Limits) { l.MaxDepth = -1 }},
		{"MaxSymlinks", func(l *Limits) { l.MaxSymlinks = -1 }},
		{"MaxMetadata", func(l *Limits) { l.MaxMetadata = -1 }},
		{"MaxReadBytes", func(l *Limits) { l.MaxReadBytes = -1 }},
	}
	for _, tc := range negCases {
		t.Run("negative-"+tc.name, func(t *testing.T) {
			lim := DefaultLimits()
			tc.mod(&lim)
			if _, err := OpenTarStream(twrpTestSplitParts(archive), nil, lim); !errors.Is(err, ErrLimit) {
				t.Fatalf("OpenTarStream(%s=-1) err = %v, want ErrLimit", tc.name, err)
			}
		})
	}

	// Explicit MaxSymlinks=0 must forbid following symlinks while still allowing Lstat/Readlink.
	noSym := DefaultLimits()
	noSym.MaxSymlinks = 0
	fsys, err := OpenTarStream(twrpTestSplitParts(archive), nil, noSym)
	if err != nil {
		t.Fatalf("OpenTarStream(MaxSymlinks=0): %v", err)
	}
	if _, err := fsys.Lstat("system/link.txt"); err != nil {
		t.Fatalf("Lstat(link.txt): %v", err)
	}
	if tgt, err := fsys.Readlink("system/link.txt"); err != nil || tgt != "real.txt" {
		t.Fatalf("Readlink(link.txt) = (%q, %v), want (%q, nil)", tgt, err, "real.txt")
	}
	if _, err := fsys.Open("system/link.txt"); !errors.Is(err, ErrLimit) {
		t.Fatalf("Open(link.txt) with MaxSymlinks=0 err = %v, want ErrLimit", err)
	}

	zeroDir := DefaultLimits()
	zeroDir.MaxDirEntries = 0
	if _, err := OpenTarStream(twrpTestSplitParts(archive), nil, zeroDir); !errors.Is(err, ErrLimit) {
		t.Fatalf("OpenTarStream(MaxDirEntries=0) err = %v, want ErrLimit", err)
	}
}

func TestTarStreamGzipPaddingAndHeaderBombs(t *testing.T) {
	type ent = struct {
		hdr  tar.Header
		body []byte
	}

	t.Run("gzip-trailing-zero-padding-bomb", func(t *testing.T) {
		plain := twrpTestBuildTar(t, []ent{
			{hdr: tar.Header{Name: "system/a.txt", Mode: 0o644}, body: []byte("a")},
		}, false)
		var gzBuf bytes.Buffer
		gw := gzip.NewWriter(&gzBuf)
		if _, err := gw.Write(plain); err != nil {
			t.Fatalf("gzip write tar: %v", err)
		}
		if _, err := gw.Write(make([]byte, 2<<20)); err != nil {
			t.Fatalf("gzip write padding: %v", err)
		}
		if err := gw.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}
		if _, err := OpenTarStream(twrpTestSplitParts(gzBuf.Bytes()), nil, DefaultLimits()); !errors.Is(err, ErrLimit) {
			t.Fatalf("trailing zero padding bomb err = %v, want ErrLimit", err)
		}
	})

	t.Run("unwanted-entry-size-exceeds-stream-limit", func(t *testing.T) {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		err := tw.WriteHeader(&tar.Header{
			Name:     "system/huge.bin",
			Mode:     0o644,
			Size:     10 << 20,
			Typeflag: tar.TypeReg,
			Format:   tar.FormatUSTAR,
		})
		if err != nil {
			t.Fatalf("WriteHeader: %v", err)
		}
		buf.Write(make([]byte, 1024))

		lim := DefaultLimits()
		lim.MaxReadBytes = 1 << 20
		_, err = OpenTarStream(twrpTestSplitParts(buf.Bytes()), func(string) bool { return false }, lim)
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("oversized unwanted entry err = %v, want ErrLimit", err)
		}
	})

	t.Run("oversized-pax-global-header", func(t *testing.T) {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(&tar.Header{
			Name:     "system/first.txt",
			Mode:     0o644,
			Size:     2,
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatalf("WriteHeader(first): %v", err)
		}
		if _, err := tw.Write([]byte("ok")); err != nil {
			t.Fatalf("Write(first): %v", err)
		}
		// Go's reader hands each global header back on its own and they are skipped, so many small ones
		// cost nothing; one header bigger than the metadata budget is what must be refused.
		comment := strings.Repeat("p", 64<<10)
		for i := 0; i < 2; i++ {
			if err := tw.WriteHeader(&tar.Header{
				Typeflag:   tar.TypeXGlobalHeader,
				Format:     tar.FormatPAX,
				PAXRecords: map[string]string{"comment": comment},
			}); err != nil {
				t.Fatalf("WriteHeader(pax %d): %v", i, err)
			}
		}
		if err := tw.WriteHeader(&tar.Header{
			Name:     "system/after.txt",
			Mode:     0o644,
			Size:     1,
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatalf("WriteHeader(after): %v", err)
		}
		if _, err := tw.Write([]byte("x")); err != nil {
			t.Fatalf("Write(after): %v", err)
		}
		if err := tw.Close(); err != nil {
			t.Fatalf("tar Close: %v", err)
		}

		lim := DefaultLimits()
		lim.MaxMetadata = 8 << 10
		if _, err := OpenTarStream(twrpTestSplitParts(buf.Bytes()), nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("an oversized PAX global header err = %v, want ErrLimit", err)
		}
	})
}

func TestTarStreamLongSymlinkSplitDepth(t *testing.T) {
	deep := strings.Repeat("a/", 32768)
	if _, err := twrpSplitPath(deep, 40); !errors.Is(err, ErrLimit) {
		t.Fatalf("twrpSplitPath(deep) err = %v, want ErrLimit", err)
	}
	if _, _, err := twrpNormalizePath(deep, 40); !errors.Is(err, ErrLimit) {
		t.Fatalf("twrpNormalizePath(deep) err = %v, want ErrLimit", err)
	}

	archive := twrpTestBuildTar(t, []struct {
		hdr  tar.Header
		body []byte
	}{
		{hdr: tar.Header{Name: "system/deep", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: deep}},
	}, false)
	fsys, err := OpenTarStream(twrpTestSplitParts(archive), nil, DefaultLimits())
	if err != nil {
		t.Fatalf("OpenTarStream: %v", err)
	}
	if _, err := fsys.Lstat("system/deep"); err != nil {
		t.Fatalf("Lstat(system/deep): %v", err)
	}
	if _, err := fsys.Open("system/deep"); !errors.Is(err, ErrLimit) {
		t.Fatalf("Open(system/deep) err = %v, want ErrLimit", err)
	}
}
