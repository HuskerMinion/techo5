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
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

type squashTestManifestEntry struct {
	relPath string
	shaHex  string
}

type squashTestSymlinkEntry struct {
	relPath string
	target  string
}

func squashTestGunzipFile(t testing.TB, rel string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", rel))
	if err != nil {
		t.Fatalf("read testdata/%s: %v", rel, err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("gzip reader for %s: %v", rel, err)
	}
	defer gz.Close()
	out, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("gunzip %s: %v", rel, err)
	}
	return out
}

func squashTestLoadManifest(t *testing.T, stripPrefix string) []squashTestManifestEntry {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "MANIFEST.sha256"))
	if err != nil {
		t.Fatalf("open MANIFEST.sha256: %v", err)
	}
	defer f.Close()

	var out []squashTestManifestEntry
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
		p := strings.TrimPrefix(fields[1], stripPrefix)
		out = append(out, squashTestManifestEntry{
			relPath: p,
			shaHex:  fields[0],
		})
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan MANIFEST.sha256: %v", err)
	}
	if len(out) == 0 {
		t.Fatalf("empty MANIFEST.sha256")
	}
	return out
}

func squashTestLoadSymlinks(t *testing.T, stripPrefix string) []squashTestSymlinkEntry {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "SYMLINKS.txt"))
	if err != nil {
		t.Fatalf("open SYMLINKS.txt: %v", err)
	}
	defer f.Close()

	var out []squashTestSymlinkEntry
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
		out = append(out, squashTestSymlinkEntry{
			relPath: strings.TrimPrefix(strings.TrimSpace(left), stripPrefix),
			target:  strings.TrimSpace(right),
		})
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan SYMLINKS.txt: %v", err)
	}
	if len(out) == 0 {
		t.Fatalf("empty SYMLINKS.txt")
	}
	return out
}

func squashTestReadSHA256(t *testing.T, fsys FS, p string) (string, int64) {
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

func TestSquashFSImages(t *testing.T) {
	manifest := squashTestLoadManifest(t, "./system/")
	symlinks := squashTestLoadSymlinks(t, "./system/")

	manifestMap := make(map[string]string, len(manifest))
	for _, m := range manifest {
		manifestMap[m.relPath] = m.shaHex
	}

	images := []struct {
		name string
		file string
	}{
		{name: "gzip", file: "squashfs-gzip.img.gz"},
		{name: "xz", file: "squashfs-xz.img.gz"},
	}

	for _, tc := range images {
		t.Run(tc.name, func(t *testing.T) {
			raw := squashTestGunzipFile(t, tc.file)
			fsys, err := OpenSquashFS(bytes.NewReader(raw), int64(len(raw)), DefaultLimits())
			if err != nil {
				t.Fatalf("OpenSquashFS(%s): %v", tc.file, err)
			}

			// Verify every regular file in MANIFEST.sha256.
			for _, m := range manifest {
				ent, err := fsys.Lstat(m.relPath)
				if err != nil {
					t.Fatalf("Lstat(%q): %v", m.relPath, err)
				}
				if !ent.Mode.IsRegular() {
					t.Fatalf("Lstat(%q): expected regular file, got mode %v", m.relPath, ent.Mode)
				}
				if ent.Name != path.Base(m.relPath) {
					t.Fatalf("Lstat(%q): Name=%q want %q", m.relPath, ent.Name, path.Base(m.relPath))
				}
				gotHex, n := squashTestReadSHA256(t, fsys, m.relPath)
				if n != ent.Size {
					t.Fatalf("Open(%q): read %d bytes, Lstat.Size=%d", m.relPath, n, ent.Size)
				}
				if gotHex != m.shaHex {
					t.Fatalf("Open(%q): sha256=%s want %s", m.relPath, gotHex, m.shaHex)
				}
			}

			// Verify every symlink target.
			for _, sl := range symlinks {
				ent, err := fsys.Lstat(sl.relPath)
				if err != nil {
					t.Fatalf("Lstat(%q): %v", sl.relPath, err)
				}
				if ent.Mode&fs.ModeSymlink == 0 {
					t.Fatalf("Lstat(%q): expected symlink, got mode %v", sl.relPath, ent.Mode)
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

			// Relative symlinks inside the root-mounted tree resolve and open properly.
			if gotHex, _ := squashTestReadSHA256(t, fsys, "lib64/libpryon.AMAZON.so"); gotHex != manifestMap["lib/libpryon.so"] {
				t.Fatalf("Open(lib64/libpryon.AMAZON.so) sha256=%s want %s", gotHex, manifestMap["lib/libpryon.so"])
			}
			if gotHex, _ := squashTestReadSHA256(t, fsys, "lib/libbar.so"); gotHex != manifestMap["lib/libfoo.so"] {
				t.Fatalf("Open(lib/libbar.so) sha256=%s want %s", gotHex, manifestMap["lib/libfoo.so"])
			}
			// bin/linker_abs points to /system/bin/linker, which does not exist when the tree is at root.
			if _, err := fsys.Open("bin/linker_abs"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Open(bin/linker_abs): got %v, want ErrNotFound", err)
			}

			// Directory listings.
			for _, rootPath := range []string{"", "."} {
				entries, err := fsys.ReadDir(rootPath)
				if err != nil {
					t.Fatalf("ReadDir(%q): %v", rootPath, err)
				}
				names := make(map[string]Entry, len(entries))
				for _, e := range entries {
					names[e.Name] = e
				}
				for _, wantName := range []string{"bin", "build.prop", "empty", "lib", "lib64", "local", "manydir"} {
					if _, ok := names[wantName]; !ok {
						t.Fatalf("ReadDir(%q): missing %q", rootPath, wantName)
					}
				}
			}

			manyEntries, err := fsys.ReadDir("manydir")
			if err != nil {
				t.Fatalf("ReadDir(manydir): %v", err)
			}
			if len(manyEntries) != 400 {
				t.Fatalf("ReadDir(manydir): got %d entries, want 400", len(manyEntries))
			}

			// Not-found paths and wrong-type calls.
			for _, bad := range []string{"nonexistent", "lib/nonexistent", "build.prop/child", "a/b/c/d"} {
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
			if _, err := fsys.Open("lib"); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("Open(lib): got %v, want ErrUnsupported", err)
			}
			if _, err := fsys.ReadDir("build.prop"); !errors.Is(err, ErrFormat) {
				t.Fatalf("ReadDir(build.prop): got %v, want ErrFormat", err)
			}
			if _, err := fsys.Readlink("build.prop"); !errors.Is(err, ErrFormat) {
				t.Fatalf("Readlink(build.prop): got %v, want ErrFormat", err)
			}
		})
	}
}

func TestSquashFSUnsupportedFeatures(t *testing.T) {
	base := squashTestGunzipFile(t, "squashfs-gzip.img.gz")

	cases := []struct {
		name    string
		mutate  func(b []byte)
		wantErr error
	}{
		{
			name:    "lzma",
			mutate:  func(b []byte) { binary.LittleEndian.PutUint16(b[20:22], squashCompLZMA) },
			wantErr: ErrUnsupported,
		},
		{
			name:    "lzo",
			mutate:  func(b []byte) { binary.LittleEndian.PutUint16(b[20:22], squashCompLZO) },
			wantErr: ErrUnsupported,
		},
		{
			name:    "lz4",
			mutate:  func(b []byte) { binary.LittleEndian.PutUint16(b[20:22], squashCompLZ4) },
			wantErr: ErrUnsupported,
		},
		{
			name:    "unknown-comp",
			mutate:  func(b []byte) { binary.LittleEndian.PutUint16(b[20:22], 99) },
			wantErr: ErrFormat,
		},
		{
			name:    "major-3",
			mutate:  func(b []byte) { binary.LittleEndian.PutUint16(b[28:30], 3) },
			wantErr: ErrUnsupported,
		},
		{
			name:    "bad-magic",
			mutate:  func(b []byte) { b[0] ^= 0xff },
			wantErr: ErrFormat,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cp := append([]byte(nil), base...)
			tc.mutate(cp)
			_, err := OpenSquashFS(bytes.NewReader(cp), int64(len(cp)), DefaultLimits())
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("OpenSquashFS(%s): got %v, want %v", tc.name, err, tc.wantErr)
			}
		})
	}
}

func squashTestBuildSyntheticImage(withCycle bool) ([]byte, []byte) {
	const blockSize = 4096
	tailData := []byte("synthetic-squashfs-uncompressed-tail-payload")
	expectedLReg := make([]byte, blockSize+len(tailData))
	copy(expectedLReg[blockSize:], tailData)

	var inodeBuf bytes.Buffer
	appendBase := func(typ, perm uint16, inoNum uint32) uint16 {
		off := uint16(inodeBuf.Len())
		var base [16]byte
		binary.LittleEndian.PutUint16(base[0:2], typ)
		binary.LittleEndian.PutUint16(base[2:4], perm)
		binary.LittleEndian.PutUint32(base[12:16], inoNum)
		inodeBuf.Write(base[:])
		return off
	}

	// 1. Extended regular file (type 9) with 1 sparse block + 1 uncompressed tail block.
	lregOff := appendBase(squashTypeLReg, 0o644, 1)
	{
		var b [40]byte
		binary.LittleEndian.PutUint64(b[0:8], squashSuperSize) // blocks_start
		binary.LittleEndian.PutUint64(b[8:16], uint64(len(expectedLReg)))
		binary.LittleEndian.PutUint64(b[16:24], blockSize) // sparse
		binary.LittleEndian.PutUint32(b[24:28], 1)         // nlink
		binary.LittleEndian.PutUint32(b[28:32], squashInvalidFrag)
		binary.LittleEndian.PutUint32(b[32:36], 0)
		binary.LittleEndian.PutUint32(b[36:40], 0xffffffff)
		inodeBuf.Write(b[:])
		var words [8]byte
		binary.LittleEndian.PutUint32(words[0:4], 0) // sparse block
		binary.LittleEndian.PutUint32(words[4:8], squashDataUncompBit|uint32(len(tailData)))
		inodeBuf.Write(words[:])
	}

	// 2. Extended symlink (type 10) pointing to "lreg".
	lsymOff := appendBase(squashTypeLSymlink, 0o777, 2)
	{
		target := "lreg"
		var b [8]byte
		binary.LittleEndian.PutUint32(b[0:4], 1)
		binary.LittleEndian.PutUint32(b[4:8], uint32(len(target)))
		inodeBuf.Write(b[:])
		inodeBuf.WriteString(target)
		var xattr [4]byte
		binary.LittleEndian.PutUint32(xattr[:], 0xffffffff)
		inodeBuf.Write(xattr[:])
	}

	// 3..10. Basic and extended device/fifo/socket inodes.
	blkOff := appendBase(squashTypeBlkDev, 0o660, 3)
	inodeBuf.Write(make([]byte, 8))

	chrOff := appendBase(squashTypeChrDev, 0o660, 4)
	inodeBuf.Write(make([]byte, 8))

	fifoOff := appendBase(squashTypeFIFO, 0o644, 5)
	inodeBuf.Write(make([]byte, 4))

	sockOff := appendBase(squashTypeSocket, 0o755, 6)
	inodeBuf.Write(make([]byte, 4))

	lblkOff := appendBase(squashTypeLBlkDev, 0o660, 7)
	inodeBuf.Write(make([]byte, 12))

	lchrOff := appendBase(squashTypeLChrDev, 0o660, 8)
	inodeBuf.Write(make([]byte, 12))

	lfifoOff := appendBase(squashTypeLFIFO, 0o644, 9)
	inodeBuf.Write(make([]byte, 8))

	lsockOff := appendBase(squashTypeLSocket, 0o755, 10)
	inodeBuf.Write(make([]byte, 8))

	// 11. Self-referencing symlink loop (type 3).
	loopOff := appendBase(squashTypeSymlink, 0o777, 11)
	{
		target := "loop"
		var b [8]byte
		binary.LittleEndian.PutUint32(b[0:4], 1)
		binary.LittleEndian.PutUint32(b[4:8], uint32(len(target)))
		inodeBuf.Write(b[:])
		inodeBuf.WriteString(target)
	}

	// Build directory table entries (root will be inode 12).
	type synthEnt struct {
		name   string
		off    uint16
		inoNum int16
		typ    uint16
	}
	rootOff := uint16(inodeBuf.Len())
	entries := []synthEnt{
		{"blk", blkOff, 2, squashTypeBlkDev},
		{"chr", chrOff, 3, squashTypeChrDev},
		{"fifo", fifoOff, 4, squashTypeFIFO},
		{"lblk", lblkOff, 6, squashTypeBlkDev},
		{"lchr", lchrOff, 7, squashTypeChrDev},
		{"lfifo", lfifoOff, 8, squashTypeFIFO},
		{"loop", loopOff, 10, squashTypeSymlink},
		{"lreg", lregOff, 0, squashTypeReg},
		{"lsock", lsockOff, 9, squashTypeSocket},
		{"lsym", lsymOff, 1, squashTypeSymlink},
		{"sock", sockOff, 5, squashTypeSocket},
	}
	if withCycle {
		entries = append(entries, synthEnt{"selfdir", rootOff, 11, squashTypeDir})
	}

	var dirBuf bytes.Buffer
	var dh [12]byte
	binary.LittleEndian.PutUint32(dh[0:4], uint32(len(entries)-1))
	binary.LittleEndian.PutUint32(dh[4:8], 0)
	binary.LittleEndian.PutUint32(dh[8:12], 1)
	dirBuf.Write(dh[:])
	for _, e := range entries {
		var de [8]byte
		binary.LittleEndian.PutUint16(de[0:2], e.off)
		binary.LittleEndian.PutUint16(de[2:4], uint16(e.inoNum))
		binary.LittleEndian.PutUint16(de[4:6], e.typ)
		binary.LittleEndian.PutUint16(de[6:8], uint16(len(e.name)-1))
		dirBuf.Write(de[:])
		dirBuf.WriteString(e.name)
	}

	// 12. Root extended directory (type 8).
	_ = appendBase(squashTypeLDir, 0o755, 12)
	{
		var b [24]byte
		binary.LittleEndian.PutUint32(b[0:4], 2)                      // nlink
		binary.LittleEndian.PutUint32(b[4:8], uint32(dirBuf.Len()+3)) // file_size
		binary.LittleEndian.PutUint32(b[8:12], 0)                     // start_block
		binary.LittleEndian.PutUint32(b[12:16], 12)                   // parent_inode
		binary.LittleEndian.PutUint16(b[16:18], 0)                    // i_count
		binary.LittleEndian.PutUint16(b[18:20], 0)                    // offset
		binary.LittleEndian.PutUint32(b[20:24], 0xffffffff)           // xattr
		inodeBuf.Write(b[:])
	}

	inodeTableStart := uint64(squashSuperSize + len(tailData))
	dirTableStart := inodeTableStart + 2 + uint64(inodeBuf.Len())
	bytesUsed := dirTableStart + 2 + uint64(dirBuf.Len())

	var img bytes.Buffer
	var sb [squashSuperSize]byte
	binary.LittleEndian.PutUint32(sb[0:4], squashMagic)
	binary.LittleEndian.PutUint32(sb[4:8], 12)
	binary.LittleEndian.PutUint32(sb[12:16], blockSize)
	binary.LittleEndian.PutUint32(sb[16:20], 0)
	binary.LittleEndian.PutUint16(sb[20:22], squashCompGzip)
	binary.LittleEndian.PutUint16(sb[22:24], 12)
	binary.LittleEndian.PutUint16(sb[28:30], 4)
	binary.LittleEndian.PutUint16(sb[30:32], 0)
	binary.LittleEndian.PutUint64(sb[32:40], uint64(rootOff))
	binary.LittleEndian.PutUint64(sb[40:48], bytesUsed)
	binary.LittleEndian.PutUint64(sb[48:56], bytesUsed)
	binary.LittleEndian.PutUint64(sb[56:64], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[64:72], inodeTableStart)
	binary.LittleEndian.PutUint64(sb[72:80], dirTableStart)
	binary.LittleEndian.PutUint64(sb[80:88], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[88:96], squashInvalidTable)
	img.Write(sb[:])

	img.Write(tailData)

	var mh [2]byte
	binary.LittleEndian.PutUint16(mh[:], squashMetaUncompBit|uint16(inodeBuf.Len()))
	img.Write(mh[:])
	img.Write(inodeBuf.Bytes())

	binary.LittleEndian.PutUint16(mh[:], squashMetaUncompBit|uint16(dirBuf.Len()))
	img.Write(mh[:])
	img.Write(dirBuf.Bytes())

	return img.Bytes(), expectedLReg
}

func TestSquashFSSyntheticInodesAndCycles(t *testing.T) {
	img, wantLReg := squashTestBuildSyntheticImage(false)
	fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenSquashFS(synthetic): %v", err)
	}

	// Extended regular file with sparse + uncompressed block.
	r, err := fsys.Open("lreg")
	if err != nil {
		t.Fatalf("Open(lreg): %v", err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll(lreg): %v", err)
	}
	if !bytes.Equal(got, wantLReg) {
		t.Fatalf("lreg content mismatch: len=%d want %d", len(got), len(wantLReg))
	}

	// Extended symlink resolves to lreg.
	target, err := fsys.Readlink("lsym")
	if err != nil || target != "lreg" {
		t.Fatalf("Readlink(lsym): got (%q, %v), want (%q, nil)", target, err, "lreg")
	}
	r2, err := fsys.Open("lsym")
	if err != nil {
		t.Fatalf("Open(lsym): %v", err)
	}
	got2, err := io.ReadAll(r2)
	if err != nil || !bytes.Equal(got2, wantLReg) {
		t.Fatalf("Open(lsym) mismatch: err=%v len=%d", err, len(got2))
	}

	// Symlink loop returns ErrLimit.
	if _, err := fsys.Open("loop"); !errors.Is(err, ErrLimit) {
		t.Fatalf("Open(loop): got %v, want ErrLimit", err)
	}

	// Special files (device, fifo, socket - basic and extended) are listed by ReadDir and Lstat,
	// and refused on Open with ErrUnsupported.
	entries, err := fsys.ReadDir("")
	if err != nil {
		t.Fatalf("ReadDir(root): %v", err)
	}
	byName := make(map[string]Entry, len(entries))
	for _, e := range entries {
		byName[e.Name] = e
	}
	specials := []struct {
		name     string
		wantType fs.FileMode
	}{
		{"blk", fs.ModeDevice},
		{"chr", fs.ModeDevice | fs.ModeCharDevice},
		{"fifo", fs.ModeNamedPipe},
		{"sock", fs.ModeSocket},
		{"lblk", fs.ModeDevice},
		{"lchr", fs.ModeDevice | fs.ModeCharDevice},
		{"lfifo", fs.ModeNamedPipe},
		{"lsock", fs.ModeSocket},
	}
	for _, sp := range specials {
		e, ok := byName[sp.name]
		if !ok {
			t.Fatalf("ReadDir missing special entry %q", sp.name)
		}
		if e.Mode.Type() != sp.wantType {
			t.Fatalf("entry %q mode type=%v want %v", sp.name, e.Mode.Type(), sp.wantType)
		}
		if _, err := fsys.Open(sp.name); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("Open(%q): got %v, want ErrUnsupported", sp.name, err)
		}
	}

	// Directory cycle (root -> selfdir -> root) is rejected with ErrFormat.
	cycImg, _ := squashTestBuildSyntheticImage(true)
	cycFS, err := OpenSquashFS(bytes.NewReader(cycImg), int64(len(cycImg)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenSquashFS(cycle): %v", err)
	}
	if _, err := cycFS.ReadDir(""); !errors.Is(err, ErrFormat) {
		t.Fatalf("ReadDir(root with selfdir cycle): got %v, want ErrFormat", err)
	}
	if _, err := cycFS.Lstat("selfdir"); !errors.Is(err, ErrFormat) {
		t.Fatalf("Lstat(selfdir cycle): got %v, want ErrFormat", err)
	}
	if _, err := cycFS.Open("selfdir/lreg"); !errors.Is(err, ErrFormat) {
		t.Fatalf("Open(selfdir/lreg cycle): got %v, want ErrFormat", err)
	}
}

func TestSquashFSLimits(t *testing.T) {
	raw := squashTestGunzipFile(t, "squashfs-gzip.img.gz")

	t.Run("MaxDirEntries", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxDirEntries = 50
		fsys, err := OpenSquashFS(bytes.NewReader(raw), int64(len(raw)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		if _, err := fsys.ReadDir("manydir"); !errors.Is(err, ErrLimit) {
			t.Fatalf("ReadDir(manydir): got %v, want ErrLimit", err)
		}
	})

	t.Run("MaxFileSize", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxFileSize = 10
		fsys, err := OpenSquashFS(bytes.NewReader(raw), int64(len(raw)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		if _, err := fsys.Open("lib/libpryon.so"); !errors.Is(err, ErrLimit) {
			t.Fatalf("Open(lib/libpryon.so): got %v, want ErrLimit", err)
		}
	})

	t.Run("MaxMetadata", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxMetadata = 8
		if _, err := OpenSquashFS(bytes.NewReader(raw), int64(len(raw)), lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenSquashFS(tiny MaxMetadata): got %v, want ErrLimit", err)
		}
	})

	t.Run("MaxReadBytes", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxReadBytes = 96
		if _, err := OpenSquashFS(bytes.NewReader(raw), int64(len(raw)), lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenSquashFS(tiny MaxReadBytes): got %v, want ErrLimit", err)
		}
	})

	t.Run("MaxDepth", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxDepth = 2
		fsys, err := OpenSquashFS(bytes.NewReader(raw), int64(len(raw)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		if _, err := fsys.Open("local/models/keyword/en-US/ALEXA.bin"); !errors.Is(err, ErrLimit) {
			t.Fatalf("Open(deep path): got %v, want ErrLimit", err)
		}
	})
}

func TestSquashFSDamagedInputs(t *testing.T) {
	for _, imgFile := range []string{"squashfs-gzip.img.gz", "squashfs-xz.img.gz"} {
		raw := squashTestGunzipFile(t, imgFile)

		// Truncations below bytes_used (mksquashfs pads images to 4 KiB boundaries).
		bytesUsed := int(binary.LittleEndian.Uint64(raw[40:48]))
		truncPoints := []int{0, 1, 16, 95, 96, 128, bytesUsed / 4, bytesUsed / 2, bytesUsed - 1}
		for _, n := range truncPoints {
			if n < 0 || n >= len(raw) {
				continue
			}
			slice := raw[:n]
			fsys, err := OpenSquashFS(bytes.NewReader(slice), int64(len(slice)), DefaultLimits())
			if err == nil {
				_, _ = fsys.ReadDir("")
				if r, oerr := fsys.Open("build.prop"); oerr == nil {
					_, _ = io.ReadAll(r)
				}
				t.Fatalf("%s truncated to %d (bytes_used=%d): expected error from OpenSquashFS", imgFile, n, bytesUsed)
			}
		}

		// Flipped bytes in superblock and header fields must never panic.
		flipOffsets := []int{0, 3, 4, 12, 16, 20, 22, 28, 30, 32, 36, 40, 44, 64, 72, 80, 96, 97}
		for _, off := range flipOffsets {
			if off >= len(raw) {
				continue
			}
			cp := append([]byte(nil), raw...)
			cp[off] ^= 0xff
			fsys, err := OpenSquashFS(bytes.NewReader(cp), int64(len(cp)), DefaultLimits())
			if err != nil {
				continue
			}
			entries, _ := fsys.ReadDir("")
			for _, e := range entries {
				if e.Mode.IsRegular() {
					if r, oerr := fsys.Open(e.Name); oerr == nil {
						_, _ = io.ReadAll(r)
					}
				}
			}
		}
	}
}

func FuzzSquashFS(f *testing.F) {
	f.Add(squashTestGunzipFile(f, "squashfs-gzip.img.gz"))
	f.Add(squashTestGunzipFile(f, "squashfs-xz.img.gz"))
	synth, _ := squashTestBuildSyntheticImage(false)
	f.Add(synth)
	zstdOpts := make([]byte, 4)
	binary.LittleEndian.PutUint32(zstdOpts, 15)
	zstdImg, _ := squashTestBuildZSTDImage(f, zstdOpts, false)
	f.Add(zstdImg)
	zstdNoOpts, _ := squashTestBuildZSTDImage(f, nil, false)
	f.Add(zstdNoOpts)

	f.Fuzz(func(t *testing.T, data []byte) {
		lim := Limits{
			MaxFileSize:   512 << 10,
			MaxDirEntries: 512,
			MaxDepth:      16,
			MaxSymlinks:   8,
			MaxMetadata:   1 << 20,
			MaxReadBytes:  2 << 20,
		}
		cr := &CountingReaderAt{R: bytes.NewReader(data), Max: lim.MaxReadBytes}
		fsys, err := OpenSquashFS(cr, int64(len(data)), lim)
		if err != nil {
			if cr.Read > lim.MaxReadBytes {
				t.Fatalf("exceeded MaxReadBytes: %d > %d", cr.Read, lim.MaxReadBytes)
			}
			return
		}

		_, _ = fsys.Lstat("")
		entries, err := fsys.ReadDir("")
		if err != nil {
			if cr.Read > lim.MaxReadBytes {
				t.Fatalf("exceeded MaxReadBytes: %d > %d", cr.Read, lim.MaxReadBytes)
			}
			return
		}
		if len(entries) > lim.MaxDirEntries {
			t.Fatalf("ReadDir returned %d > MaxDirEntries %d", len(entries), lim.MaxDirEntries)
		}

		checked := 0
		for _, e := range entries {
			if checked >= 24 {
				break
			}
			checked++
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
			default:
				if _, err := fsys.Open(e.Name); err == nil {
					t.Fatalf("Open(%q) on special file %v unexpectedly succeeded", e.Name, e.Mode)
				}
			}
		}
		if cr.Read > lim.MaxReadBytes {
			t.Fatalf("exceeded MaxReadBytes: %d > %d", cr.Read, lim.MaxReadBytes)
		}
	})
}

type squashTestXZBlock struct {
	dictProp byte
	data     []byte
}

func squashTestAppendXZVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

// squashTestBuildXZStream builds a spec-valid XZ stream (CRC32 check, LZMA2
// uncompressed chunks) with caller-selected LZMA2 dictionary properties per block.
func squashTestBuildXZStream(blocks []squashTestXZBlock) []byte {
	var out bytes.Buffer

	// Stream header (12 bytes): magic + flags (CRC32 = 0x01) + CRC32.
	var hdr [12]byte
	copy(hdr[0:6], []byte{0xfd, '7', 'z', 'X', 'Z', 0x00})
	hdr[6] = 0x00
	hdr[7] = 0x01
	binary.LittleEndian.PutUint32(hdr[8:12], crc32.ChecksumIEEE(hdr[6:8]))
	out.Write(hdr[:])

	type indexRec struct {
		unpadded     uint64
		uncompressed uint64
	}
	recs := make([]indexRec, 0, len(blocks))

	for _, blk := range blocks {
		// 12-byte block header: encoded size 2, 1 filter (LZMA2), 1-byte dict prop.
		var bh [12]byte
		bh[0] = 0x02 // (12/4) - 1
		bh[1] = 0x00 // 1 filter, no size fields
		bh[2] = 0x21 // LZMA2 filter ID
		bh[3] = 0x01 // properties size
		bh[4] = blk.dictProp
		binary.LittleEndian.PutUint32(bh[8:12], crc32.ChecksumIEEE(bh[0:8]))
		out.Write(bh[:])

		// LZMA2 uncompressed chunk (reset dict) + end marker.
		var comp bytes.Buffer
		comp.WriteByte(0x01)
		nMinus1 := uint16(len(blk.data) - 1)
		comp.WriteByte(byte(nMinus1 >> 8))
		comp.WriteByte(byte(nMinus1))
		comp.Write(blk.data)
		comp.WriteByte(0x00)
		out.Write(comp.Bytes())

		if pad := (4 - (comp.Len() % 4)) % 4; pad > 0 {
			out.Write(make([]byte, pad))
		}

		var chk [4]byte
		binary.LittleEndian.PutUint32(chk[:], crc32.ChecksumIEEE(blk.data))
		out.Write(chk[:])

		recs = append(recs, indexRec{
			unpadded:     uint64(12 + comp.Len() + 4),
			uncompressed: uint64(len(blk.data)),
		})
	}

	// Index: indicator 0x00 + record count + records + 4-byte alignment + CRC32.
	var idx []byte
	idx = append(idx, 0x00)
	idx = squashTestAppendXZVarint(idx, uint64(len(recs)))
	for _, r := range recs {
		idx = squashTestAppendXZVarint(idx, r.unpadded)
		idx = squashTestAppendXZVarint(idx, r.uncompressed)
	}
	for len(idx)%4 != 0 {
		idx = append(idx, 0x00)
	}
	idxCRC := crc32.ChecksumIEEE(idx)
	out.Write(idx)
	var crcBuf [4]byte
	binary.LittleEndian.PutUint32(crcBuf[:], idxCRC)
	out.Write(crcBuf[:])

	// Stream footer (12 bytes): CRC32 + backward size + stream flags + "YZ".
	indexTotal := uint32(len(idx) + 4)
	var ftr [12]byte
	binary.LittleEndian.PutUint32(ftr[4:8], indexTotal/4-1)
	ftr[8] = 0x00
	ftr[9] = 0x01
	binary.LittleEndian.PutUint32(ftr[0:4], crc32.ChecksumIEEE(ftr[4:10]))
	ftr[10] = 'Y'
	ftr[11] = 'Z'
	out.Write(ftr[:])

	return out.Bytes()
}

func squashTestWriteMetaBlocks(dst *bytes.Buffer, raw []byte, chunkSize int) {
	if chunkSize <= 0 || chunkSize > squashMetaBlockMax {
		chunkSize = squashMetaBlockMax
	}
	var mh [2]byte
	for len(raw) > 0 {
		n := len(raw)
		if n > chunkSize {
			n = chunkSize
		}
		binary.LittleEndian.PutUint16(mh[:], squashMetaUncompBit|uint16(n))
		dst.Write(mh[:])
		dst.Write(raw[:n])
		raw = raw[n:]
	}
}

func squashTestBuildSingleFileImage(comp uint16, fileSize uint64, blockWords []uint32, dataPayload []byte) []byte {
	const blockSize = 4096
	var inodeBuf bytes.Buffer
	appendBase := func(typ, perm uint16, inoNum uint32) uint16 {
		off := uint16(inodeBuf.Len())
		var base [16]byte
		binary.LittleEndian.PutUint16(base[0:2], typ)
		binary.LittleEndian.PutUint16(base[2:4], perm)
		binary.LittleEndian.PutUint32(base[12:16], inoNum)
		inodeBuf.Write(base[:])
		return off
	}

	// Build directory table first so root inode can be placed at offset 0.
	const rootInodeSize = 16 + 24
	const fileOff = uint16(rootInodeSize)
	var dirBuf bytes.Buffer
	var dh [12]byte
	binary.LittleEndian.PutUint32(dh[0:4], 0) // 1 entry
	binary.LittleEndian.PutUint32(dh[4:8], 0)
	binary.LittleEndian.PutUint32(dh[8:12], 1)
	dirBuf.Write(dh[:])
	var de [8]byte
	binary.LittleEndian.PutUint16(de[0:2], fileOff)
	binary.LittleEndian.PutUint16(de[2:4], 1)
	binary.LittleEndian.PutUint16(de[4:6], squashTypeReg)
	binary.LittleEndian.PutUint16(de[6:8], 0) // len("f") - 1
	dirBuf.Write(de[:])
	dirBuf.WriteString("f")

	// Root extended directory at offset 0.
	_ = appendBase(squashTypeLDir, 0o755, 1)
	{
		var b [24]byte
		binary.LittleEndian.PutUint32(b[0:4], 2)
		binary.LittleEndian.PutUint32(b[4:8], uint32(dirBuf.Len()+3))
		binary.LittleEndian.PutUint32(b[8:12], 0)
		binary.LittleEndian.PutUint32(b[12:16], 1)
		binary.LittleEndian.PutUint32(b[20:24], 0xffffffff)
		inodeBuf.Write(b[:])
	}

	// Extended regular file at fileOff.
	_ = appendBase(squashTypeLReg, 0o644, 2)
	{
		var b [40]byte
		binary.LittleEndian.PutUint64(b[0:8], squashSuperSize)
		binary.LittleEndian.PutUint64(b[8:16], fileSize)
		binary.LittleEndian.PutUint32(b[24:28], 1)
		binary.LittleEndian.PutUint32(b[28:32], squashInvalidFrag)
		binary.LittleEndian.PutUint32(b[36:40], 0xffffffff)
		inodeBuf.Write(b[:])
		var wbuf [4]byte
		for _, w := range blockWords {
			binary.LittleEndian.PutUint32(wbuf[:], w)
			inodeBuf.Write(wbuf[:])
		}
	}

	var inodeMeta, dirMeta bytes.Buffer
	squashTestWriteMetaBlocks(&inodeMeta, inodeBuf.Bytes(), 1024)
	squashTestWriteMetaBlocks(&dirMeta, dirBuf.Bytes(), squashMetaBlockMax)

	inodeTableStart := uint64(squashSuperSize + len(dataPayload))
	dirTableStart := inodeTableStart + uint64(inodeMeta.Len())
	bytesUsed := dirTableStart + uint64(dirMeta.Len())

	var img bytes.Buffer
	var sb [squashSuperSize]byte
	binary.LittleEndian.PutUint32(sb[0:4], squashMagic)
	binary.LittleEndian.PutUint32(sb[4:8], 2)
	binary.LittleEndian.PutUint32(sb[12:16], blockSize)
	binary.LittleEndian.PutUint16(sb[20:22], comp)
	binary.LittleEndian.PutUint16(sb[22:24], 12)
	binary.LittleEndian.PutUint16(sb[28:30], 4)
	binary.LittleEndian.PutUint16(sb[30:32], 0)
	binary.LittleEndian.PutUint64(sb[32:40], 0)
	binary.LittleEndian.PutUint64(sb[40:48], bytesUsed)
	binary.LittleEndian.PutUint64(sb[48:56], bytesUsed)
	binary.LittleEndian.PutUint64(sb[56:64], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[64:72], inodeTableStart)
	binary.LittleEndian.PutUint64(sb[72:80], dirTableStart)
	binary.LittleEndian.PutUint64(sb[80:88], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[88:96], squashInvalidTable)
	img.Write(sb[:])
	img.Write(dataPayload)
	img.Write(inodeMeta.Bytes())
	img.Write(dirMeta.Bytes())
	return img.Bytes()
}

func TestSquashFSXZDictCap(t *testing.T) {
	payload := []byte("hello-xz-ok")

	t.Run("valid-4k-dict", func(t *testing.T) {
		xzData := squashTestBuildXZStream([]squashTestXZBlock{
			{dictProp: 0, data: payload}, // 4 KiB dict
		})
		img := squashTestBuildSingleFileImage(squashCompXZ, uint64(len(payload)), []uint32{uint32(len(xzData))}, xzData)
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), DefaultLimits())
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		r, err := fsys.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("ReadAll(f) = (%q, %v), want (%q, nil)", string(got), err, string(payload))
		}
	})

	t.Run("single-block-1g-dict", func(t *testing.T) {
		xzData := squashTestBuildXZStream([]squashTestXZBlock{
			{dictProp: 36, data: payload}, // 1 GiB dict
		})
		img := squashTestBuildSingleFileImage(squashCompXZ, uint64(len(payload)), []uint32{uint32(len(xzData))}, xzData)
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), DefaultLimits())
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		r, err := fsys.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrFormat) {
			t.Fatalf("ReadAll(1g dict) = %v, want ErrFormat", err)
		}
	})

	t.Run("second-block-1g-dict", func(t *testing.T) {
		xzData := squashTestBuildXZStream([]squashTestXZBlock{
			{dictProp: 0, data: payload[:5]},  // Block 1: 4 KiB dict
			{dictProp: 36, data: payload[5:]}, // Block 2: 1 GiB dict
		})
		img := squashTestBuildSingleFileImage(squashCompXZ, uint64(len(payload)), []uint32{uint32(len(xzData))}, xzData)
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), DefaultLimits())
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		r, err := fsys.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrFormat) {
			t.Fatalf("ReadAll(2nd block 1g dict) = %v, want ErrFormat", err)
		}
	})

	t.Run("second-stream-1g-dict", func(t *testing.T) {
		emptyStream := squashTestBuildXZStream(nil)
		bigStream := squashTestBuildXZStream([]squashTestXZBlock{
			{dictProp: 36, data: payload},
		})
		xzData := append(emptyStream, bigStream...)
		img := squashTestBuildSingleFileImage(squashCompXZ, uint64(len(payload)), []uint32{uint32(len(xzData))}, xzData)
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), DefaultLimits())
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		r, err := fsys.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrFormat) {
			t.Fatalf("ReadAll(2nd stream 1g dict) = %v, want ErrFormat", err)
		}
	})

	t.Run("dict-clamped-by-max-metadata", func(t *testing.T) {
		xzData := squashTestBuildXZStream([]squashTestXZBlock{
			{dictProp: 10, data: payload}, // 128 KiB dict
		})
		img := squashTestBuildSingleFileImage(squashCompXZ, uint64(len(payload)), []uint32{uint32(len(xzData))}, xzData)

		limOK := DefaultLimits()
		limOK.MaxMetadata = 256 << 10
		fsysOK, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), limOK)
		if err != nil {
			t.Fatalf("OpenSquashFS(256K): %v", err)
		}
		r, err := fsysOK.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("ReadAll(256K) = (%q, %v), want %q", string(got), err, string(payload))
		}

		limTight := DefaultLimits()
		limTight.MaxMetadata = 16 << 10
		fsysTight, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), limTight)
		if err != nil {
			t.Fatalf("OpenSquashFS(16K): %v", err)
		}
		r2, err := fsysTight.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		if _, err := io.ReadAll(r2); !errors.Is(err, ErrFormat) {
			t.Fatalf("ReadAll(16K < 128K dict) = %v, want ErrFormat", err)
		}
	})

	t.Run("max-metadata-below-min-dict", func(t *testing.T) {
		xzData := squashTestBuildXZStream([]squashTestXZBlock{
			{dictProp: 0, data: payload},
		})
		img := squashTestBuildSingleFileImage(squashCompXZ, uint64(len(payload)), []uint32{uint32(len(xzData))}, xzData)
		lim := DefaultLimits()
		lim.MaxMetadata = 1024
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS(1024): %v", err)
		}
		r, err := fsys.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrLimit) {
			t.Fatalf("ReadAll(MaxMetadata=1024) = %v, want ErrLimit", err)
		}
	})
}

func TestSquashFSMetaCacheOverhead(t *testing.T) {
	const numEntries = 100
	var inodeBuf bytes.Buffer
	appendBase := func(typ, perm uint16, inoNum uint32) uint16 {
		off := uint16(inodeBuf.Len())
		var base [16]byte
		binary.LittleEndian.PutUint16(base[0:2], typ)
		binary.LittleEndian.PutUint16(base[2:4], perm)
		binary.LittleEndian.PutUint32(base[12:16], inoNum)
		inodeBuf.Write(base[:])
		return off
	}

	// Empty regular file inode 1.
	fileOff := appendBase(squashTypeReg, 0o644, 1)
	{
		var b [16]byte
		binary.LittleEndian.PutUint32(b[4:8], squashInvalidFrag)
		inodeBuf.Write(b[:])
	}

	// Directory table with 100 entries pointing to inode 1, split into 2-byte metadata blocks.
	var dirBuf bytes.Buffer
	var dh [12]byte
	binary.LittleEndian.PutUint32(dh[0:4], numEntries-1)
	binary.LittleEndian.PutUint32(dh[4:8], 0)
	binary.LittleEndian.PutUint32(dh[8:12], 1)
	dirBuf.Write(dh[:])
	for i := 0; i < numEntries; i++ {
		name := fmt.Sprintf("f%03d", i)
		var de [8]byte
		binary.LittleEndian.PutUint16(de[0:2], fileOff)
		binary.LittleEndian.PutUint16(de[2:4], 0)
		binary.LittleEndian.PutUint16(de[4:6], squashTypeReg)
		binary.LittleEndian.PutUint16(de[6:8], uint16(len(name)-1))
		dirBuf.Write(de[:])
		dirBuf.WriteString(name)
	}

	rootOff := appendBase(squashTypeLDir, 0o755, 2)
	{
		var b [24]byte
		binary.LittleEndian.PutUint32(b[0:4], 2)
		binary.LittleEndian.PutUint32(b[4:8], uint32(dirBuf.Len()+3))
		binary.LittleEndian.PutUint32(b[8:12], 0)
		binary.LittleEndian.PutUint32(b[12:16], 2)
		binary.LittleEndian.PutUint32(b[20:24], 0xffffffff)
		inodeBuf.Write(b[:])
	}

	var inodeMeta, dirMeta bytes.Buffer
	squashTestWriteMetaBlocks(&inodeMeta, inodeBuf.Bytes(), squashMetaBlockMax)
	squashTestWriteMetaBlocks(&dirMeta, dirBuf.Bytes(), 2) // ~606 tiny metadata blocks

	inodeTableStart := uint64(squashSuperSize)
	dirTableStart := inodeTableStart + uint64(inodeMeta.Len())
	bytesUsed := dirTableStart + uint64(dirMeta.Len())

	var img bytes.Buffer
	var sb [squashSuperSize]byte
	binary.LittleEndian.PutUint32(sb[0:4], squashMagic)
	binary.LittleEndian.PutUint32(sb[4:8], 2)
	binary.LittleEndian.PutUint32(sb[12:16], 4096)
	binary.LittleEndian.PutUint16(sb[20:22], squashCompGzip)
	binary.LittleEndian.PutUint16(sb[22:24], 12)
	binary.LittleEndian.PutUint16(sb[28:30], 4)
	binary.LittleEndian.PutUint16(sb[30:32], 0)
	binary.LittleEndian.PutUint64(sb[32:40], uint64(rootOff))
	binary.LittleEndian.PutUint64(sb[40:48], bytesUsed)
	binary.LittleEndian.PutUint64(sb[48:56], bytesUsed)
	binary.LittleEndian.PutUint64(sb[56:64], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[64:72], inodeTableStart)
	binary.LittleEndian.PutUint64(sb[72:80], dirTableStart)
	binary.LittleEndian.PutUint64(sb[80:88], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[88:96], squashInvalidTable)
	img.Write(sb[:])
	img.Write(inodeMeta.Bytes())
	img.Write(dirMeta.Bytes())

	lim := DefaultLimits()
	lim.MaxMetadata = 16384
	fsys, err := OpenSquashFS(bytes.NewReader(img.Bytes()), int64(img.Len()), lim)
	if err != nil {
		t.Fatalf("OpenSquashFS: %v", err)
	}
	entries, err := fsys.ReadDir("")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != numEntries {
		t.Fatalf("ReadDir returned %d entries, want %d", len(entries), numEntries)
	}
	sf := fsys.(*squashFS)
	if used := sf.metaBytesUsed(); used > lim.MaxMetadata {
		t.Fatalf("metaBytesUsed = %d > MaxMetadata %d", used, lim.MaxMetadata)
	}
	maxExpectedCached := int(lim.MaxMetadata / squashMetaBlockOverhead)
	sf.mu.Lock()
	cached := len(sf.metaCache)
	sf.mu.Unlock()
	if cached > maxExpectedCached {
		t.Fatalf("metaCache holds %d entries, exceeds overhead-bounded cap %d", cached, maxExpectedCached)
	}
}

func TestSquashFSLimitsValidation(t *testing.T) {
	img, _ := squashTestBuildSyntheticImage(false)

	negCases := []struct {
		name string
		edit func(*Limits)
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
			tc.edit(&lim)
			if _, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim); !errors.Is(err, ErrLimit) {
				t.Fatalf("OpenSquashFS(negative %s) = %v, want ErrLimit", tc.name, err)
			}
		})
	}

	t.Run("zero-MaxSymlinks", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxSymlinks = 0
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		if _, err := fsys.Open("lsym"); !errors.Is(err, ErrLimit) {
			t.Fatalf("Open(lsym) with MaxSymlinks=0 = %v, want ErrLimit", err)
		}
		if _, err := fsys.Lstat("lsym"); err != nil {
			t.Fatalf("Lstat(lsym) with MaxSymlinks=0: %v", err)
		}
		if _, err := fsys.Readlink("lsym"); err != nil {
			t.Fatalf("Readlink(lsym) with MaxSymlinks=0: %v", err)
		}
	})

	t.Run("zero-MaxFileSize", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxFileSize = 0
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		if _, err := fsys.Open("lreg"); !errors.Is(err, ErrLimit) {
			t.Fatalf("Open(lreg) with MaxFileSize=0 = %v, want ErrLimit", err)
		}
	})

	t.Run("zero-MaxDirEntries", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxDirEntries = 0
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		if _, err := fsys.ReadDir(""); !errors.Is(err, ErrLimit) {
			t.Fatalf("ReadDir with MaxDirEntries=0 = %v, want ErrLimit", err)
		}
	})

	t.Run("zero-MaxDepth", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxDepth = 0
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		if _, err := fsys.Lstat(""); err != nil {
			t.Fatalf("Lstat(root) with MaxDepth=0: %v", err)
		}
		if _, err := fsys.Lstat("lreg"); !errors.Is(err, ErrLimit) {
			t.Fatalf("Lstat(lreg) with MaxDepth=0 = %v, want ErrLimit", err)
		}
	})

	t.Run("zero-MaxMetadata-and-MaxReadBytes", func(t *testing.T) {
		lim := DefaultLimits()
		lim.MaxMetadata = 0
		if _, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenSquashFS(MaxMetadata=0) = %v, want ErrLimit", err)
		}
		lim = DefaultLimits()
		lim.MaxReadBytes = 0
		if _, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenSquashFS(MaxReadBytes=0) = %v, want ErrLimit", err)
		}
	})

	t.Run("all-zero-uses-defaults", func(t *testing.T) {
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), Limits{})
		if err != nil {
			t.Fatalf("OpenSquashFS(Limits{}): %v", err)
		}
		if _, err := fsys.Open("lsym"); err != nil {
			t.Fatalf("Open(lsym) with default limits: %v", err)
		}
	})
}

func TestSquashFSMetadataBudgetShared(t *testing.T) {
	t.Run("readdir-budget", func(t *testing.T) {
		img, _ := squashTestBuildSyntheticImage(false)
		lim := DefaultLimits()
		lim.MaxMetadata = 600
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		if _, err := fsys.ReadDir(""); !errors.Is(err, ErrLimit) {
			t.Fatalf("ReadDir with MaxMetadata=600 = %v, want ErrLimit", err)
		}
		sf := fsys.(*squashFS)
		if used := sf.metaBytesUsed(); used > lim.MaxMetadata {
			t.Fatalf("metaBytesUsed = %d > MaxMetadata %d", used, lim.MaxMetadata)
		}

		lim.MaxMetadata = 2048
		fsys2, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS(2048): %v", err)
		}
		if _, err := fsys2.ReadDir(""); err != nil {
			t.Fatalf("ReadDir(2048): %v", err)
		}
		if used := fsys2.(*squashFS).metaBytesUsed(); used > lim.MaxMetadata {
			t.Fatalf("metaBytesUsed = %d > MaxMetadata %d", used, lim.MaxMetadata)
		}
	})

	t.Run("datablock-budget", func(t *testing.T) {
		payload := bytes.Repeat([]byte("A"), 4096)
		img := squashTestBuildSingleFileImage(squashCompGzip, uint64(len(payload)), []uint32{squashDataUncompBit | uint32(len(payload))}, payload)
		lim := DefaultLimits()
		lim.MaxMetadata = 2048
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), lim)
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		r, err := fsys.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrLimit) {
			t.Fatalf("ReadAll(4K block with MaxMetadata=2048) = %v, want ErrLimit", err)
		}
	})

	t.Run("streaming-block-list", func(t *testing.T) {
		const sparseBlocks = 1200 // > squashBlockListChunkWords (1024)
		tail := []byte("tail-12-byte")
		words := make([]uint32, sparseBlocks+1)
		words[sparseBlocks] = squashDataUncompBit | uint32(len(tail))
		fileSize := uint64(sparseBlocks)*4096 + uint64(len(tail))
		img := squashTestBuildSingleFileImage(squashCompGzip, fileSize, words, tail)

		limTight := DefaultLimits()
		limTight.MaxMetadata = 4096 // < 1201*4 = 4804
		fsysTight, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), limTight)
		if err != nil {
			t.Fatalf("OpenSquashFS(tight): %v", err)
		}
		if _, err := fsysTight.Open("f"); !errors.Is(err, ErrLimit) {
			t.Fatalf("Open(1201-block list with MaxMetadata=4096) = %v, want ErrLimit", err)
		}

		limOK := DefaultLimits()
		limOK.MaxMetadata = 16384
		fsysOK, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), limOK)
		if err != nil {
			t.Fatalf("OpenSquashFS(16K): %v", err)
		}
		r, err := fsysOK.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		n, err := io.Copy(io.Discard, r)
		if err != nil || uint64(n) != fileSize {
			t.Fatalf("Copy(f) = (%d, %v), want (%d, nil)", n, err, fileSize)
		}
		if used := fsysOK.(*squashFS).metaBytesUsed(); used > limOK.MaxMetadata {
			t.Fatalf("metaBytesUsed = %d > MaxMetadata %d", used, limOK.MaxMetadata)
		}
	})
}

func TestSquashFSDotDotName(t *testing.T) {
	var inodeBuf bytes.Buffer
	appendBase := func(typ, perm uint16, inoNum uint32) uint16 {
		off := uint16(inodeBuf.Len())
		var base [16]byte
		binary.LittleEndian.PutUint16(base[0:2], typ)
		binary.LittleEndian.PutUint16(base[2:4], perm)
		binary.LittleEndian.PutUint32(base[12:16], inoNum)
		inodeBuf.Write(base[:])
		return off
	}
	appendLDir := func(inoNum, parentIno, dirSize, dirStart uint32, dirOff uint16) uint16 {
		off := appendBase(squashTypeLDir, 0o755, inoNum)
		var b [24]byte
		binary.LittleEndian.PutUint32(b[0:4], 2)
		binary.LittleEndian.PutUint32(b[4:8], dirSize)
		binary.LittleEndian.PutUint32(b[8:12], dirStart)
		binary.LittleEndian.PutUint32(b[12:16], parentIno)
		binary.LittleEndian.PutUint16(b[18:20], dirOff)
		binary.LittleEndian.PutUint32(b[20:24], 0xffffffff)
		inodeBuf.Write(b[:])
		return off
	}

	// Dir b (inode 1): empty.
	bOff := appendLDir(1, 2, 3, 0, 0)

	// Dir table: first entry list for dir a (contains "b"), then root (contains "a").
	var dirBuf bytes.Buffer
	writeSingleDir := func(name string, childOff uint16, baseIno uint32) (uint16, uint32) {
		off := uint16(dirBuf.Len())
		var dh [12]byte
		binary.LittleEndian.PutUint32(dh[0:4], 0)
		binary.LittleEndian.PutUint32(dh[4:8], 0)
		binary.LittleEndian.PutUint32(dh[8:12], baseIno)
		dirBuf.Write(dh[:])
		var de [8]byte
		binary.LittleEndian.PutUint16(de[0:2], childOff)
		binary.LittleEndian.PutUint16(de[2:4], 0)
		binary.LittleEndian.PutUint16(de[4:6], squashTypeDir)
		binary.LittleEndian.PutUint16(de[6:8], uint16(len(name)-1))
		dirBuf.Write(de[:])
		dirBuf.WriteString(name)
		return off, uint32(dirBuf.Len() - int(off) + 3)
	}

	aDirOff, aDirSize := writeSingleDir("b", bOff, 1)
	aOff := appendLDir(2, 3, aDirSize, 0, aDirOff)

	rootDirOff, rootDirSize := writeSingleDir("a", aOff, 2)
	rootOff := appendLDir(3, 3, rootDirSize, 0, rootDirOff)

	var inodeMeta, dirMeta bytes.Buffer
	squashTestWriteMetaBlocks(&inodeMeta, inodeBuf.Bytes(), 1024)
	squashTestWriteMetaBlocks(&dirMeta, dirBuf.Bytes(), squashMetaBlockMax)

	inodeTableStart := uint64(squashSuperSize)
	dirTableStart := inodeTableStart + uint64(inodeMeta.Len())
	bytesUsed := dirTableStart + uint64(dirMeta.Len())

	var img bytes.Buffer
	var sb [squashSuperSize]byte
	binary.LittleEndian.PutUint32(sb[0:4], squashMagic)
	binary.LittleEndian.PutUint32(sb[4:8], 3)
	binary.LittleEndian.PutUint32(sb[12:16], 4096)
	binary.LittleEndian.PutUint16(sb[20:22], squashCompGzip)
	binary.LittleEndian.PutUint16(sb[22:24], 12)
	binary.LittleEndian.PutUint16(sb[28:30], 4)
	binary.LittleEndian.PutUint16(sb[30:32], 0)
	binary.LittleEndian.PutUint64(sb[32:40], uint64(rootOff))
	binary.LittleEndian.PutUint64(sb[40:48], bytesUsed)
	binary.LittleEndian.PutUint64(sb[48:56], bytesUsed)
	binary.LittleEndian.PutUint64(sb[56:64], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[64:72], inodeTableStart)
	binary.LittleEndian.PutUint64(sb[72:80], dirTableStart)
	binary.LittleEndian.PutUint64(sb[80:88], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[88:96], squashInvalidTable)
	img.Write(sb[:])
	img.Write(inodeMeta.Bytes())
	img.Write(dirMeta.Bytes())

	fsys, err := OpenSquashFS(bytes.NewReader(img.Bytes()), int64(img.Len()), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenSquashFS: %v", err)
	}
	for _, tc := range []struct {
		path string
		want string
	}{
		{"a/b/..", "a"},
		{"a/..", "."},
		{"a/.", "a"},
	} {
		ent, err := fsys.Lstat(tc.path)
		if err != nil {
			t.Fatalf("Lstat(%q): %v", tc.path, err)
		}
		if !ent.Mode.IsDir() || ent.Name != tc.want {
			t.Fatalf("Lstat(%q) = (Name=%q, Mode=%v), want (Name=%q, dir)", tc.path, ent.Name, ent.Mode, tc.want)
		}
	}
}

func TestSquashFSDeepSymlinkSplit(t *testing.T) {
	target := strings.Repeat("a/", squashMaxSymlinkLen/2) // 65536 bytes, 32768 components
	const rootInodeSize = 16 + 24
	const symOff = uint16(rootInodeSize)

	var dirBuf bytes.Buffer
	var dh [12]byte
	binary.LittleEndian.PutUint32(dh[0:4], 0)
	binary.LittleEndian.PutUint32(dh[4:8], 0)
	binary.LittleEndian.PutUint32(dh[8:12], 1)
	dirBuf.Write(dh[:])
	var de [8]byte
	binary.LittleEndian.PutUint16(de[0:2], symOff)
	binary.LittleEndian.PutUint16(de[2:4], 1)
	binary.LittleEndian.PutUint16(de[4:6], squashTypeSymlink)
	binary.LittleEndian.PutUint16(de[6:8], 3) // len("deep") - 1
	dirBuf.Write(de[:])
	dirBuf.WriteString("deep")

	var inodeBuf bytes.Buffer
	appendBase := func(typ, perm uint16, inoNum uint32) {
		var base [16]byte
		binary.LittleEndian.PutUint16(base[0:2], typ)
		binary.LittleEndian.PutUint16(base[2:4], perm)
		binary.LittleEndian.PutUint32(base[12:16], inoNum)
		inodeBuf.Write(base[:])
	}

	// Root directory at offset 0 (40 bytes).
	appendBase(squashTypeLDir, 0o755, 1)
	{
		var b [24]byte
		binary.LittleEndian.PutUint32(b[0:4], 2)
		binary.LittleEndian.PutUint32(b[4:8], uint32(dirBuf.Len()+3))
		binary.LittleEndian.PutUint32(b[8:12], 0)
		binary.LittleEndian.PutUint32(b[12:16], 1)
		binary.LittleEndian.PutUint32(b[20:24], 0xffffffff)
		inodeBuf.Write(b[:])
	}

	// Symlink inode at offset 40 spanning multiple metadata blocks.
	appendBase(squashTypeSymlink, 0o777, 2)
	{
		var b [8]byte
		binary.LittleEndian.PutUint32(b[0:4], 1)
		binary.LittleEndian.PutUint32(b[4:8], uint32(len(target)))
		inodeBuf.Write(b[:])
		inodeBuf.WriteString(target)
	}

	var inodeMeta, dirMeta bytes.Buffer
	squashTestWriteMetaBlocks(&inodeMeta, inodeBuf.Bytes(), 1024)
	squashTestWriteMetaBlocks(&dirMeta, dirBuf.Bytes(), squashMetaBlockMax)

	inodeTableStart := uint64(squashSuperSize)
	dirTableStart := inodeTableStart + uint64(inodeMeta.Len())
	bytesUsed := dirTableStart + uint64(dirMeta.Len())

	var img bytes.Buffer
	var sb [squashSuperSize]byte
	binary.LittleEndian.PutUint32(sb[0:4], squashMagic)
	binary.LittleEndian.PutUint32(sb[4:8], 2)
	binary.LittleEndian.PutUint32(sb[12:16], 4096)
	binary.LittleEndian.PutUint16(sb[20:22], squashCompGzip)
	binary.LittleEndian.PutUint16(sb[22:24], 12)
	binary.LittleEndian.PutUint16(sb[28:30], 4)
	binary.LittleEndian.PutUint16(sb[30:32], 0)
	binary.LittleEndian.PutUint64(sb[32:40], 0)
	binary.LittleEndian.PutUint64(sb[40:48], bytesUsed)
	binary.LittleEndian.PutUint64(sb[48:56], bytesUsed)
	binary.LittleEndian.PutUint64(sb[56:64], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[64:72], inodeTableStart)
	binary.LittleEndian.PutUint64(sb[72:80], dirTableStart)
	binary.LittleEndian.PutUint64(sb[80:88], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[88:96], squashInvalidTable)
	img.Write(sb[:])
	img.Write(inodeMeta.Bytes())
	img.Write(dirMeta.Bytes())

	fsys, err := OpenSquashFS(bytes.NewReader(img.Bytes()), int64(img.Len()), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenSquashFS: %v", err)
	}
	if _, err := fsys.Open("deep"); !errors.Is(err, ErrLimit) {
		t.Fatalf("Open(deep symlink) = %v, want ErrLimit", err)
	}
	if _, err := fsys.Lstat(strings.Repeat("a/", 1000)); !errors.Is(err, ErrLimit) {
		t.Fatalf("Lstat(1000-component path) = %v, want ErrLimit", err)
	}
}

func squashTestZSTDCompress(tb testing.TB, src []byte) []byte {
	tb.Helper()
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(128<<10))
	if err != nil {
		tb.Fatalf("zstd.NewWriter: %v", err)
	}
	defer enc.Close()
	return enc.EncodeAll(src, nil)
}

func squashTestWriteZSTDMeta(tb testing.TB, dst *bytes.Buffer, raw []byte, forceUncomp bool) {
	tb.Helper()
	for len(raw) > 0 {
		chunk := raw
		if len(chunk) > squashMetaBlockMax {
			chunk = raw[:squashMetaBlockMax]
		}
		raw = raw[len(chunk):]
		var hdr [2]byte
		if !forceUncomp {
			comp := squashTestZSTDCompress(tb, chunk)
			if len(comp) < squashMetaBlockMax && len(comp) > 0 {
				binary.LittleEndian.PutUint16(hdr[:], uint16(len(comp)))
				dst.Write(hdr[:])
				dst.Write(comp)
				continue
			}
		}
		binary.LittleEndian.PutUint16(hdr[:], squashMetaUncompBit|uint16(len(chunk)))
		dst.Write(hdr[:])
		dst.Write(chunk)
	}
}

// squashTestBuildZSTDImage builds a complete SquashFS 4.0 image compressed with
// zstd (id 6), containing compressed data blocks, a compressed fragment block,
// compressed metadata blocks, a subdirectory, a symlink, and an optional
// compressor options block right after the superblock.
func squashTestBuildZSTDImage(tb testing.TB, compOpts []byte, compressOpts bool) ([]byte, map[string][]byte) {
	tb.Helper()

	const (
		blockSize = 131072
		blockLog  = 17
	)

	buildProp := []byte("ro.product.device=raven\nro.build.display.id=zstd-synth-1\n")
	// Multi-block file: 1 full 128 KiB block + 512-byte fragment tail.
	libData := make([]byte, blockSize+512)
	for i := range libData {
		libData[i] = byte((i*31 + i/257) & 0xff)
	}
	files := map[string][]byte{
		"build.prop":     buildProp,
		"lib/libtest.so": libData,
		"empty":          {},
	}

	var img bytes.Buffer
	img.Write(make([]byte, squashSuperSize)) // placeholder superblock

	var sbFlags uint16
	if compOpts != nil {
		sbFlags |= squashFlagCompOpts
		squashTestWriteZSTDMeta(tb, &img, compOpts, !compressOpts)
	}

	// Full data block for lib/libtest.so.
	libBlockStart := uint64(img.Len())
	compLibBlock := squashTestZSTDCompress(tb, libData[:blockSize])
	img.Write(compLibBlock)

	// Shared fragment block holding build.prop + tail of lib/libtest.so.
	fragRaw := append(append([]byte(nil), buildProp...), libData[blockSize:]...)
	fragBlockStart := uint64(img.Len())
	compFragBlock := squashTestZSTDCompress(tb, fragRaw)
	img.Write(compFragBlock)

	// Build inode table.
	var inodeBuf bytes.Buffer
	appendBase := func(typ, perm uint16, inoNum uint32) uint16 {
		off := uint16(inodeBuf.Len())
		var base [16]byte
		binary.LittleEndian.PutUint16(base[0:2], typ)
		binary.LittleEndian.PutUint16(base[2:4], perm)
		binary.LittleEndian.PutUint32(base[12:16], inoNum)
		inodeBuf.Write(base[:])
		return off
	}
	appendReg := func(inoNum uint32, blocksStart uint32, fragIdx, fragOff, fileSize uint32, blockWords []uint32) uint16 {
		off := appendBase(squashTypeReg, 0o644, inoNum)
		var b [16]byte
		binary.LittleEndian.PutUint32(b[0:4], blocksStart)
		binary.LittleEndian.PutUint32(b[4:8], fragIdx)
		binary.LittleEndian.PutUint32(b[8:12], fragOff)
		binary.LittleEndian.PutUint32(b[12:16], fileSize)
		inodeBuf.Write(b[:])
		for _, w := range blockWords {
			var wb [4]byte
			binary.LittleEndian.PutUint32(wb[:], w)
			inodeBuf.Write(wb[:])
		}
		return off
	}
	appendDir := func(inoNum, parentIno, dirStart uint32, dirSize, dirOff uint16) uint16 {
		off := appendBase(squashTypeDir, 0o755, inoNum)
		var b [16]byte
		binary.LittleEndian.PutUint32(b[0:4], dirStart)
		binary.LittleEndian.PutUint32(b[4:8], 2)
		binary.LittleEndian.PutUint16(b[8:10], dirSize)
		binary.LittleEndian.PutUint16(b[10:12], dirOff)
		binary.LittleEndian.PutUint32(b[12:16], parentIno)
		inodeBuf.Write(b[:])
		return off
	}

	bpOff := appendReg(1, 0, 0, 0, uint32(len(buildProp)), nil)
	libFileOff := appendReg(2, uint32(libBlockStart), 0, uint32(len(buildProp)), uint32(len(libData)), []uint32{uint32(len(compLibBlock))})
	symOff := appendBase(squashTypeSymlink, 0o777, 3)
	{
		target := "libtest.so"
		var b [8]byte
		binary.LittleEndian.PutUint32(b[0:4], 1)
		binary.LittleEndian.PutUint32(b[4:8], uint32(len(target)))
		inodeBuf.Write(b[:])
		inodeBuf.WriteString(target)
	}
	emptyOff := appendReg(4, 0, squashInvalidFrag, 0, 0, nil)

	// Build directory table (sorted names in each directory).
	type dirItem struct {
		name   string
		inoOff uint16
		inoNum uint32
		typ    uint16
	}
	var dirBuf bytes.Buffer
	writeDir := func(items []dirItem) (uint16, uint16) {
		startOff := uint16(dirBuf.Len())
		baseIno := items[0].inoNum
		var dh [12]byte
		binary.LittleEndian.PutUint32(dh[0:4], uint32(len(items)-1))
		binary.LittleEndian.PutUint32(dh[4:8], 0)
		binary.LittleEndian.PutUint32(dh[8:12], baseIno)
		dirBuf.Write(dh[:])
		for _, it := range items {
			var de [8]byte
			binary.LittleEndian.PutUint16(de[0:2], it.inoOff)
			binary.LittleEndian.PutUint16(de[2:4], uint16(int16(int32(it.inoNum)-int32(baseIno))))
			binary.LittleEndian.PutUint16(de[4:6], it.typ)
			binary.LittleEndian.PutUint16(de[6:8], uint16(len(it.name)-1))
			dirBuf.Write(de[:])
			dirBuf.WriteString(it.name)
		}
		return startOff, uint16(dirBuf.Len() - int(startOff) + 3)
	}

	libDirOff, libDirSize := writeDir([]dirItem{
		{name: "libalias.so", inoOff: symOff, inoNum: 3, typ: squashTypeSymlink},
		{name: "libtest.so", inoOff: libFileOff, inoNum: 2, typ: squashTypeReg},
	})
	libDirInoOff := appendDir(5, 6, 0, libDirSize, libDirOff)

	rootDirOff, rootDirSize := writeDir([]dirItem{
		{name: "build.prop", inoOff: bpOff, inoNum: 1, typ: squashTypeReg},
		{name: "empty", inoOff: emptyOff, inoNum: 4, typ: squashTypeReg},
		{name: "lib", inoOff: libDirInoOff, inoNum: 5, typ: squashTypeDir},
	})
	rootInoOff := appendDir(6, 6, 0, rootDirSize, rootDirOff)

	inodeTableStart := uint64(img.Len())
	squashTestWriteZSTDMeta(tb, &img, inodeBuf.Bytes(), false)

	dirTableStart := uint64(img.Len())
	squashTestWriteZSTDMeta(tb, &img, dirBuf.Bytes(), false)

	// Fragment entry metadata block + pointer table.
	var fragEntry [16]byte
	binary.LittleEndian.PutUint64(fragEntry[0:8], fragBlockStart)
	binary.LittleEndian.PutUint32(fragEntry[8:12], uint32(len(compFragBlock)))
	fragMetaStart := uint64(img.Len())
	squashTestWriteZSTDMeta(tb, &img, fragEntry[:], false)

	fragTableStart := uint64(img.Len())
	var fragPtr [8]byte
	binary.LittleEndian.PutUint64(fragPtr[:], fragMetaStart)
	img.Write(fragPtr[:])

	bytesUsed := uint64(img.Len())
	out := img.Bytes()

	var sb [squashSuperSize]byte
	binary.LittleEndian.PutUint32(sb[0:4], squashMagic)
	binary.LittleEndian.PutUint32(sb[4:8], 6)
	binary.LittleEndian.PutUint32(sb[12:16], blockSize)
	binary.LittleEndian.PutUint32(sb[16:20], 1) // 1 fragment
	binary.LittleEndian.PutUint16(sb[20:22], squashCompZSTD)
	binary.LittleEndian.PutUint16(sb[22:24], blockLog)
	binary.LittleEndian.PutUint16(sb[24:26], sbFlags)
	binary.LittleEndian.PutUint16(sb[28:30], 4)
	binary.LittleEndian.PutUint16(sb[30:32], 0)
	binary.LittleEndian.PutUint64(sb[32:40], uint64(rootInoOff))
	binary.LittleEndian.PutUint64(sb[40:48], bytesUsed)
	binary.LittleEndian.PutUint64(sb[48:56], bytesUsed)
	binary.LittleEndian.PutUint64(sb[56:64], squashInvalidTable)
	binary.LittleEndian.PutUint64(sb[64:72], inodeTableStart)
	binary.LittleEndian.PutUint64(sb[72:80], dirTableStart)
	binary.LittleEndian.PutUint64(sb[80:88], fragTableStart)
	binary.LittleEndian.PutUint64(sb[88:96], squashInvalidTable)
	copy(out[:squashSuperSize], sb[:])
	return out, files
}

func TestSquashFSZSTD(t *testing.T) {
	t.Run("valid-no-options", func(t *testing.T) {
		img, files := squashTestBuildZSTDImage(t, nil, false)
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), DefaultLimits())
		if err != nil {
			t.Fatalf("OpenSquashFS(zstd): %v", err)
		}
		for p, want := range files {
			r, err := fsys.Open(p)
			if err != nil {
				t.Fatalf("Open(%q): %v", p, err)
			}
			got, err := io.ReadAll(r)
			if err != nil {
				t.Fatalf("ReadAll(%q): %v", p, err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("content mismatch for %q: got %d bytes, want %d bytes", p, len(got), len(want))
			}
		}
		target, err := fsys.Readlink("lib/libalias.so")
		if err != nil || target != "libtest.so" {
			t.Fatalf("Readlink(lib/libalias.so) = (%q, %v), want (\"libtest.so\", nil)", target, err)
		}
		r, err := fsys.Open("lib/libalias.so")
		if err != nil {
			t.Fatalf("Open(lib/libalias.so): %v", err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, files["lib/libtest.so"]) {
			t.Fatalf("Open(lib/libalias.so) mismatch: len=%d err=%v", len(got), err)
		}
	})

	t.Run("valid-compressor-options", func(t *testing.T) {
		for _, compressed := range []bool{false, true} {
			opts := make([]byte, 4)
			binary.LittleEndian.PutUint32(opts, 15)
			img, files := squashTestBuildZSTDImage(t, opts, compressed)
			fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), DefaultLimits())
			if err != nil {
				t.Fatalf("OpenSquashFS(zstd opts compressed=%v): %v", compressed, err)
			}
			r, err := fsys.Open("build.prop")
			if err != nil {
				t.Fatalf("Open(build.prop): %v", err)
			}
			got, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(got, files["build.prop"]) {
				t.Fatalf("build.prop mismatch: got %q err=%v", got, err)
			}
		}
	})

	t.Run("invalid-compressor-options", func(t *testing.T) {
		badCases := []struct {
			name    string
			opts    []byte
			wantErr error
		}{
			{name: "too-short", opts: []byte{1, 2}, wantErr: ErrFormat},
			{name: "too-long", opts: []byte{15, 0, 0, 0, 1, 0, 0, 0}, wantErr: ErrFormat},
			{name: "level-zero", opts: []byte{0, 0, 0, 0}, wantErr: ErrUnsupported},
			{name: "level-negative", opts: []byte{0xff, 0xff, 0xff, 0xff}, wantErr: ErrUnsupported},
			{name: "level-too-high", opts: []byte{23, 0, 0, 0}, wantErr: ErrUnsupported},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				img, _ := squashTestBuildZSTDImage(t, tc.opts, false)
				if _, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), DefaultLimits()); !errors.Is(err, tc.wantErr) {
					t.Fatalf("OpenSquashFS(%s): got %v, want %v", tc.name, err, tc.wantErr)
				}
			})
		}
	})

	t.Run("window-over-1mib-refused", func(t *testing.T) {
		// Minimal RFC 8878 zstd frame with Window_Descriptor = 0x58 (exponent 11 => 2 MiB window)
		// and a 4-byte raw block ("test"). Must be rejected because window > 1 MiB.
		bigWinFrame := []byte{
			0x28, 0xb5, 0x2f, 0xfd, // zstd magic
			0x00,             // FHD: Single_Segment=0, Window_Descriptor present
			0x58,             // Window_Descriptor: 1 << (10 + 11) = 2 MiB
			0x21, 0x00, 0x00, // Block header: last=1, type=Raw(0), size=4
			't', 'e', 's', 't',
		}
		img := squashTestBuildSingleFileImage(squashCompZSTD, 4, []uint32{uint32(len(bigWinFrame))}, bigWinFrame)
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), DefaultLimits())
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		r, err := fsys.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrLimit) {
			t.Fatalf("ReadAll(2 MiB window zstd block): got %v, want ErrLimit", err)
		}
	})

	t.Run("decompression-bomb-capped", func(t *testing.T) {
		bomb := squashTestZSTDCompress(t, bytes.Repeat([]byte("Z"), 8192))
		img := squashTestBuildSingleFileImage(squashCompZSTD, 100, []uint32{uint32(len(bomb))}, bomb)
		fsys, err := OpenSquashFS(bytes.NewReader(img), int64(len(img)), DefaultLimits())
		if err != nil {
			t.Fatalf("OpenSquashFS: %v", err)
		}
		r, err := fsys.Open("f")
		if err != nil {
			t.Fatalf("Open(f): %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrFormat) {
			t.Fatalf("ReadAll(zstd bomb): got %v, want ErrFormat", err)
		}
	})

	t.Run("open-system-zstd", func(t *testing.T) {
		opts := make([]byte, 4)
		binary.LittleEndian.PutUint32(opts, 15)
		img, _ := squashTestBuildZSTDImage(t, opts, false)
		fsys, info, err := OpenSystem(bytes.NewReader(img), int64(len(img)), DefaultLimits(), nil)
		if err != nil {
			t.Fatalf("OpenSystem(zstd squashfs): %v", err)
		}
		if info.Kind != SourceRawSquashFS || info.Device != "raven" || info.DisplayID != "zstd-synth-1" {
			t.Fatalf("unexpected info: %+v", info)
		}
		if _, err := fsys.Lstat("lib/libtest.so"); err != nil {
			t.Fatalf("Lstat(lib/libtest.so): %v", err)
		}
	})
}
