package extract

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// stageTestBuildARM32ELF constructs a minimal valid 32-bit little-endian ARM ELF shared object
// with real .dynstr and .dynamic (DT_NEEDED) sections so debug/elf parses its dependencies.
func stageTestBuildARM32ELF(needed []string, padBytes int) []byte {
	const (
		ehdrSize = 52
		shdrSize = 40
	)

	shstrtab := []byte("\x00.dynstr\x00.dynamic\x00.shstrtab\x00")
	// Offsets within shstrtab:
	// 1 = ".dynstr", 9 = ".dynamic", 18 = ".shstrtab"

	var dynstr bytes.Buffer
	dynstr.WriteByte(0)
	offsets := make([]uint32, len(needed))
	for i, name := range needed {
		offsets[i] = uint32(dynstr.Len())
		dynstr.WriteString(name)
		dynstr.WriteByte(0)
	}

	var dynamic bytes.Buffer
	var dynEntry [8]byte
	for _, off := range offsets {
		binary.LittleEndian.PutUint32(dynEntry[0:4], uint32(elf.DT_NEEDED))
		binary.LittleEndian.PutUint32(dynEntry[4:8], off)
		dynamic.Write(dynEntry[:])
	}
	// DT_NULL terminator.
	clear(dynEntry[:])
	dynamic.Write(dynEntry[:])

	dynstrOff := ehdrSize
	dynamicOff := (dynstrOff + dynstr.Len() + 3) &^ 3
	shstrOff := dynamicOff + dynamic.Len()
	shoff := (shstrOff + len(shstrtab) + 3) &^ 3
	totalSize := shoff + 4*shdrSize + padBytes

	buf := make([]byte, totalSize)

	// ELF32 header.
	copy(buf[0:4], "\x7fELF")
	buf[elf.EI_CLASS] = byte(elf.ELFCLASS32)
	buf[elf.EI_DATA] = byte(elf.ELFDATA2LSB)
	buf[elf.EI_VERSION] = byte(elf.EV_CURRENT)
	binary.LittleEndian.PutUint16(buf[16:18], uint16(elf.ET_DYN))
	binary.LittleEndian.PutUint16(buf[18:20], uint16(elf.EM_ARM))
	binary.LittleEndian.PutUint32(buf[20:24], uint32(elf.EV_CURRENT))
	binary.LittleEndian.PutUint32(buf[32:36], uint32(shoff))
	binary.LittleEndian.PutUint16(buf[40:42], ehdrSize)
	binary.LittleEndian.PutUint16(buf[46:48], shdrSize)
	binary.LittleEndian.PutUint16(buf[48:50], 4)
	binary.LittleEndian.PutUint16(buf[50:52], 3)

	// Section payloads.
	copy(buf[dynstrOff:], dynstr.Bytes())
	copy(buf[dynamicOff:], dynamic.Bytes())
	copy(buf[shstrOff:], shstrtab)

	writeShdr := func(idx int, nameOff, shType, shOff, shSize, shLink, shAlign, shEntSize uint32) {
		p := buf[shoff+idx*shdrSize:]
		binary.LittleEndian.PutUint32(p[0:4], nameOff)
		binary.LittleEndian.PutUint32(p[4:8], shType)
		binary.LittleEndian.PutUint32(p[16:20], shOff)
		binary.LittleEndian.PutUint32(p[20:24], shSize)
		binary.LittleEndian.PutUint32(p[24:28], shLink)
		binary.LittleEndian.PutUint32(p[32:36], shAlign)
		binary.LittleEndian.PutUint32(p[36:40], shEntSize)
	}

	// [0] SHT_NULL (already zeroed).
	// [1] .dynstr
	writeShdr(1, 1, uint32(elf.SHT_STRTAB), uint32(dynstrOff), uint32(dynstr.Len()), 0, 1, 0)
	// [2] .dynamic (sh_link = 1 -> .dynstr)
	writeShdr(2, 9, uint32(elf.SHT_DYNAMIC), uint32(dynamicOff), uint32(dynamic.Len()), 1, 4, 8)
	// [3] .shstrtab
	writeShdr(3, 18, uint32(elf.SHT_STRTAB), uint32(shstrOff), uint32(len(shstrtab)), 0, 1, 0)

	return buf
}

// stageMemFS is an in-memory FS for focused Stage unit tests (caps, symlinks, non-regular nodes,
// and hostile ReadDir entries).
type stageMemNode struct {
	mode     fs.FileMode
	data     []byte
	target   string
	children map[string]*stageMemNode
}

type stageMemFS struct {
	root         *stageMemNode
	injectBadDir map[string][]Entry
}

func newStageMemFS() *stageMemFS {
	return &stageMemFS{
		root: &stageMemNode{
			mode:     fs.ModeDir | 0o755,
			children: make(map[string]*stageMemNode),
		},
	}
}

func (m *stageMemFS) ensureDir(rel string) *stageMemNode {
	cur := m.root
	if rel == "" || rel == "." {
		return cur
	}
	for _, comp := range strings.Split(rel, "/") {
		if comp == "" || comp == "." {
			continue
		}
		next, ok := cur.children[comp]
		if !ok {
			next = &stageMemNode{
				mode:     fs.ModeDir | 0o755,
				children: make(map[string]*stageMemNode),
			}
			cur.children[comp] = next
		}
		cur = next
	}
	return cur
}

func (m *stageMemFS) addFile(rel string, data []byte) {
	dir, base := path.Split(rel)
	parent := m.ensureDir(strings.TrimSuffix(dir, "/"))
	parent.children[base] = &stageMemNode{
		mode: 0o644,
		data: append([]byte(nil), data...),
	}
}

func (m *stageMemFS) addSymlink(rel, target string) {
	dir, base := path.Split(rel)
	parent := m.ensureDir(strings.TrimSuffix(dir, "/"))
	parent.children[base] = &stageMemNode{
		mode:   fs.ModeSymlink | 0o777,
		target: target,
	}
}

func (m *stageMemFS) addSpecial(rel string, mode fs.FileMode) {
	dir, base := path.Split(rel)
	parent := m.ensureDir(strings.TrimSuffix(dir, "/"))
	parent.children[base] = &stageMemNode{
		mode: mode,
	}
}

func (m *stageMemFS) lookupRaw(p string) (*stageMemNode, string, error) {
	p = strings.TrimPrefix(p, "/")
	if p == "" || p == "." {
		return m.root, ".", nil
	}
	cur := m.root
	parts := strings.Split(p, "/")
	for i, comp := range parts {
		if !cur.mode.IsDir() {
			return nil, "", ErrNotFound
		}
		next, ok := cur.children[comp]
		if !ok {
			return nil, "", ErrNotFound
		}
		cur = next
		if i == len(parts)-1 {
			return cur, comp, nil
		}
	}
	return cur, ".", nil
}

func (m *stageMemFS) Lstat(p string) (Entry, error) {
	n, name, err := m.lookupRaw(p)
	if err != nil {
		return Entry{}, err
	}
	sz := int64(len(n.data))
	if n.mode&fs.ModeSymlink != 0 {
		sz = int64(len(n.target))
	}
	return Entry{Name: name, Mode: n.mode, Size: sz}, nil
}

func (m *stageMemFS) Readlink(p string) (string, error) {
	n, _, err := m.lookupRaw(p)
	if err != nil {
		return "", err
	}
	if n.mode&fs.ModeSymlink == 0 {
		return "", ErrFormat
	}
	return n.target, nil
}

func (m *stageMemFS) ReadDir(p string) ([]Entry, error) {
	if extra, ok := m.injectBadDir[p]; ok {
		return extra, nil
	}
	n, _, err := m.lookupRaw(p)
	if err != nil {
		return nil, err
	}
	if !n.mode.IsDir() {
		return nil, ErrFormat
	}
	out := make([]Entry, 0, len(n.children))
	for name, c := range n.children {
		sz := int64(len(c.data))
		if c.mode&fs.ModeSymlink != 0 {
			sz = int64(len(c.target))
		}
		out = append(out, Entry{Name: name, Mode: c.mode, Size: sz})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (m *stageMemFS) Open(p string) (io.Reader, error) {
	n, _, err := m.lookupRaw(p)
	if err != nil {
		return nil, err
	}
	if !n.mode.IsRegular() {
		return nil, ErrFormat
	}
	return bytes.NewReader(n.data), nil
}

func makeValidStageMemFS() *stageMemFS {
	fsys := newStageMemFS()
	fsys.addFile("build.prop", []byte("ro.product.device=athena\nro.build.display.id=PS7654/100\n"))
	fsys.addFile("bin/linker", stageTestBuildARM32ELF(nil, 0))
	fsys.addFile("lib/libpryon.so", stageTestBuildARM32ELF([]string{"libc.so", "libm.so"}, 0))
	fsys.addFile("lib/libc.so", stageTestBuildARM32ELF([]string{"libdl.so"}, 0))
	fsys.addFile("lib/libm.so", stageTestBuildARM32ELF([]string{"libc.so"}, 0)) // diamond + cycle back to libc
	fsys.addFile("lib/libdl.so", stageTestBuildARM32ELF(nil, 0))
	fsys.addFile("lib/libunused.so", stageTestBuildARM32ELF(nil, 0))
	fsys.addFile("local/models/keyword/en-US/ALEXA/pryon.manifest", []byte("en-US manifest"))
	fsys.addFile("local/models/keyword/en-US/ALEXA/sub/model.bin", []byte("en-US model bytes"))
	fsys.addFile("local/models/keyword/en-US/ECHO/other.bin", []byte("not-alexa"))
	return fsys
}

func assertStageTreeCleanModes(t *testing.T, dst string) []string {
	t.Helper()
	var relFiles []string
	err := filepath.WalkDir(dst, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			t.Errorf("unexpected symlink in staging dir: %s", p)
			return nil
		}
		if st.IsDir() {
			if p != dst && st.Mode().Perm() != 0o755 {
				t.Errorf("dir %s mode = %#o, want 0755", p, st.Mode().Perm())
			}
			return nil
		}
		if !st.Mode().IsRegular() {
			t.Errorf("non-regular file in staging dir: %s (%v)", p, st.Mode())
			return nil
		}
		if st.Mode().Perm() != 0o644 {
			t.Errorf("file %s mode = %#o, want 0644", p, st.Mode().Perm())
		}
		rel, err := filepath.Rel(dst, p)
		if err != nil {
			return err
		}
		relFiles = append(relFiles, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s): %v", dst, err)
	}
	sort.Strings(relFiles)
	return relFiles
}

func assertDirEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected %s to be empty after failed Stage, found %d entries", dir, len(entries))
	}
}

func TestStageBasicSymlinksAndLocales(t *testing.T) {
	fsys := makeValidStageMemFS()
	// Add a second seed library (libPryonDetector.so) and a symlinked libpryon variant.
	realExtra := stageTestBuildARM32ELF([]string{"libhelper.so"}, 0)
	realHelper := stageTestBuildARM32ELF(nil, 0)
	fsys.addFile("lib/libpryon_real.so", realExtra)
	fsys.addSymlink("lib/libpryon_amazon.so", "libpryon_real.so")
	fsys.addFile("lib/libPryonDetector.so", stageTestBuildARM32ELF([]string{"libc.so"}, 0))
	fsys.addFile("lib/libhelper_target.so", realHelper)
	fsys.addSymlink("lib/libhelper.so", "../lib/libhelper_target.so")

	// Add an extra requested locale (de-DE), a symlinked locale (mul-021 -> en-US),
	// a non-dir locale (bad-LOC), and an unrequested locale (fr-FR).
	fsys.addFile("local/models/keyword/de-DE/ALEXA/pryon.manifest", []byte("de-DE manifest"))
	fsys.addSymlink("local/models/keyword/mul-021", "en-US")
	fsys.addFile("local/models/keyword/bad-LOC/ALEXA", []byte("not-a-dir"))
	fsys.addFile("local/models/keyword/fr-FR/ALEXA/pryon.manifest", []byte("fr-FR manifest"))

	// Symlink directory cycle inside ALEXA/ must be skipped cleanly without failing.
	fsys.addSymlink("local/models/keyword/en-US/ALEXA/sub/loop", "..")

	dst := t.TempDir()
	staged, err := Stage(fsys, dst, []string{"de-DE", "mul-021", "ja-JP", "bad-LOC"}, DefaultStageLimits())
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}

	gotFiles := assertStageTreeCleanModes(t, dst)
	wantFiles := []string{
		"bin/linker",
		"build.prop",
		"lib/libPryonDetector.so",
		"lib/libc.so",
		"lib/libdl.so",
		"lib/libhelper.so",
		"lib/libm.so",
		"lib/libpryon.so",
		"lib/libpryon_amazon.so",
		"lib/libpryon_real.so",
		"local/models/keyword/de-DE/ALEXA/pryon.manifest",
		"local/models/keyword/en-US/ALEXA/pryon.manifest",
		"local/models/keyword/en-US/ALEXA/sub/model.bin",
		"local/models/keyword/mul-021/ALEXA/pryon.manifest",
		"local/models/keyword/mul-021/ALEXA/sub/model.bin",
	}
	if !slices.Equal(gotFiles, wantFiles) {
		t.Fatalf("staged files =\n%v\nwant\n%v", gotFiles, wantFiles)
	}

	if staged.Files != len(wantFiles) {
		t.Errorf("staged.Files = %d, want %d", staged.Files, len(wantFiles))
	}
	if staged.Libs != 8 {
		t.Errorf("staged.Libs = %d, want 8", staged.Libs)
	}
	if staged.ModelFiles != 5 {
		t.Errorf("staged.ModelFiles = %d, want 5", staged.ModelFiles)
	}
	if !slices.Equal(staged.Locales, []string{"de-DE", "en-US", "mul-021"}) {
		t.Errorf("staged.Locales = %v, want [de-DE en-US mul-021]", staged.Locales)
	}

	// Verify symlinked library was copied as target bytes under the link's name.
	gotHelper, err := os.ReadFile(filepath.Join(dst, "lib", "libhelper.so"))
	if err != nil {
		t.Fatalf("read staged libhelper.so: %v", err)
	}
	if !bytes.Equal(gotHelper, realHelper) {
		t.Fatalf("staged libhelper.so bytes do not match symlink target")
	}
}

func TestStageEndToEndFromContainers(t *testing.T) {
	bp := []byte("ro.product.device=athena\nro.build.version.incremental=8349\nro.build.display.id=PS7654/8349\n")
	linker := stageTestBuildARM32ELF(nil, 0)
	libPryon := stageTestBuildARM32ELF([]string{"libc.so"}, 0)
	libC := stageTestBuildARM32ELF(nil, 0)
	manifest := []byte("pryon-manifest")

	t.Run("twrp-tar-gz -> OpenSystem -> CheckBoard -> Stage", func(t *testing.T) {
		tarBytes := twrpTestBuildTar(t, []struct {
			hdr  tar.Header
			body []byte
		}{
			{hdr: tar.Header{Name: "system/build.prop", Mode: 0o644}, body: bp},
			{hdr: tar.Header{Name: "system/bin/linker_real", Mode: 0o755}, body: linker},
			{hdr: tar.Header{Name: "system/bin/linker", Typeflag: tar.TypeSymlink, Linkname: "/system/bin/linker_real", Mode: 0o777}},
			{hdr: tar.Header{Name: "system/lib/libpryon.so", Mode: 0o644}, body: libPryon},
			{hdr: tar.Header{Name: "system/lib/libc.so", Mode: 0o644}, body: libC},
			{hdr: tar.Header{Name: "system/lib/libignored.so", Mode: 0o644}, body: []byte("not-elf-ignored")},
			{hdr: tar.Header{Name: "system/local/models/keyword/en-US/ALEXA/pryon.manifest", Mode: 0o644}, body: manifest},
		}, true)

		fsys, info, err := OpenSystem(bytes.NewReader(tarBytes), int64(len(tarBytes)), DefaultLimits(), nil)
		if err != nil {
			t.Fatalf("OpenSystem: %v", err)
		}
		if err := CheckBoard(info, "athena"); err != nil {
			t.Fatalf("CheckBoard: %v", err)
		}
		dst := filepath.Join(t.TempDir(), "fresh-stage")
		staged, err := Stage(fsys, dst, nil, DefaultStageLimits())
		if err != nil {
			t.Fatalf("Stage: %v", err)
		}
		got := assertStageTreeCleanModes(t, dst)
		want := []string{
			"bin/linker",
			"build.prop",
			"lib/libc.so",
			"lib/libpryon.so",
			"local/models/keyword/en-US/ALEXA/pryon.manifest",
		}
		if !slices.Equal(got, want) || staged.Files != len(want) {
			t.Fatalf("got files=%v (count=%d), want %v", got, staged.Files, want)
		}
	})

	t.Run("file-based-zip -> OpenSystem -> CheckBoard -> Stage", func(t *testing.T) {
		zdata := buildZipWithModes(t, []struct {
			name   string
			mode   fs.FileMode
			method uint16
			data   []byte
		}{
			{name: "META-INF/com/android/metadata", method: zip.Deflate, data: []byte("ota-type=FILE\npre-device=athena\n")},
			{name: "system/build.prop", method: zip.Deflate, data: bp},
			{name: "system/bin/linker", method: zip.Deflate, data: linker},
			{name: "system/lib/libpryon.so", method: zip.Deflate, data: libPryon},
			{name: "system/lib/libc.so", method: zip.Deflate, data: libC},
			{name: "system/local/models/keyword/en-US/ALEXA/pryon.manifest", method: zip.Deflate, data: manifest},
		})

		fsys, info, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
		if err != nil {
			t.Fatalf("OpenSystem: %v", err)
		}
		if err := CheckBoard(info, "athena"); err != nil {
			t.Fatalf("CheckBoard: %v", err)
		}
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); err != nil {
			t.Fatalf("Stage: %v", err)
		}
		got := assertStageTreeCleanModes(t, dst)
		if len(got) != 5 {
			t.Fatalf("expected 5 staged files, got %v", got)
		}
	})
}

func TestStageTakesLibraryFromVendorLib(t *testing.T) {
	fsys := makeValidStageMemFS()
	fsys.addFile("lib/libm.so", stageTestBuildARM32ELF([]string{"libvendor.so"}, 0))
	fsys.addFile("vendor/lib/libvendor.so", stageTestBuildARM32ELF([]string{"libc.so"}, 64))
	fsys.addFile("vendor/lib/libc.so", []byte("lib/ has this one, so it is not read"))
	dst := t.TempDir()

	if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); err != nil {
		t.Fatalf("Stage failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "lib", "libvendor.so"))
	if err != nil {
		t.Fatalf("library from vendor/lib was not staged in lib/: %v", err)
	}
	if !bytes.Equal(got, stageTestBuildARM32ELF([]string{"libc.so"}, 64)) {
		t.Error("staged libvendor.so differs from the one in vendor/lib")
	}
	if _, err := os.Stat(filepath.Join(dst, "vendor")); !os.IsNotExist(err) {
		t.Errorf("vendor/ was created in the staging directory (err %v)", err)
	}
}

func TestStageReportsAnUnreadableVendorLib(t *testing.T) {
	fsys := makeValidStageMemFS()
	fsys.addFile("lib/libm.so", stageTestBuildARM32ELF([]string{"libvendor.so"}, 0))
	fsys.addSymlink("vendor/lib/libvendor.so", "libvendor_a.so")
	fsys.addSymlink("vendor/lib/libvendor_a.so", "libvendor.so")

	if _, err := Stage(fsys, t.TempDir(), nil, DefaultStageLimits()); !errors.Is(err, ErrLimit) || errors.Is(err, ErrNotFound) {
		t.Fatalf("symlink loop in vendor/lib: err = %v, want ErrLimit", err)
	}
}

func TestStageBlockOTATakesLibraryFromVendorLib(t *testing.T) {
	vendorLib := stageTestBuildARM32ELF([]string{"libdeep.so"}, 128)
	raw := stageTestBuildExt4Image(t, []stageTestExt4File{
		{path: "build.prop", data: []byte("ro.product.device=laser\nro.build.version.incremental=7654\nro.build.display.id=PS7654/100\n")},
		{path: "bin/linker", data: stageTestBuildARM32ELF(nil, 256)},
		{path: "lib/libpryon.so", data: stageTestBuildARM32ELF([]string{"libvendor.so"}, 128)},
		{path: "lib/libdeep.so", data: stageTestBuildARM32ELF(nil, 128)},
		{path: "vendor/lib/libvendor.so", data: vendorLib},
		{path: "local/models/keyword/en-US/ALEXA/pryon.manifest", data: []byte("en-US manifest")},
	})
	zdata := stageTestBuildAscendingBlockOTAZip(t, raw)
	fsys, info, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
	if err != nil {
		t.Fatalf("OpenSystem: %v", err)
	}
	if info.Kind != SourceBlockOTA {
		t.Fatalf("info.Kind = %q, want %q", info.Kind, SourceBlockOTA)
	}
	dst := t.TempDir()
	staged, err := Stage(fsys, dst, nil, DefaultStageLimits())
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if staged.Libs != 3 {
		t.Errorf("staged.Libs = %d, want 3", staged.Libs)
	}
	got, err := os.ReadFile(filepath.Join(dst, "lib", "libvendor.so"))
	if err != nil || !bytes.Equal(got, vendorLib) {
		t.Errorf("lib/libvendor.so is not the one from vendor/lib (err %v)", err)
	}
}

func TestStageMissingDependencyAndRequiredFiles(t *testing.T) {
	t.Run("closure missing lib", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		fsys.addFile("lib/libc.so", stageTestBuildARM32ELF([]string{"libmissing.so"}, 0))
		dst := t.TempDir()

		_, err := Stage(fsys, dst, nil, DefaultStageLimits())
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if !strings.Contains(err.Error(), "libmissing.so") || !strings.Contains(err.Error(), "libc.so") {
			t.Fatalf("missing dependency error should name dep and parent: %v", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("missing build.prop", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		delete(fsys.root.children, "build.prop")
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("missing bin/linker", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		delete(fsys.root.children["bin"].children, "linker")
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("no pryon libs", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		delete(fsys.root.children["lib"].children, "libpryon.so")
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("missing en-US ALEXA models", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		delete(fsys.root.children["local"].children["models"].children["keyword"].children, "en-US")
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("malformed ELF rejected without panic", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		fsys.addFile("lib/libpryon.so", []byte("\x7fELFtruncated-garbage"))
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("err = %v, want ErrFormat", err)
		}
		assertDirEmpty(t, dst)
	})
}

func TestStageCaps(t *testing.T) {
	t.Run("MaxLibs cap", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		lim := DefaultStageLimits()
		lim.MaxLibs = 2 // closure needs 4 libs (libpryon, libc, libm, libdl)
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("err = %v, want ErrLimit", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("MaxBytes cap", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		fsys.addFile("lib/libdl.so", stageTestBuildARM32ELF(nil, 4096))
		lim := DefaultStageLimits()
		lim.MaxBytes = 2048
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("err = %v, want ErrLimit", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("MaxModelFiles cap", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		for i := 0; i < 6; i++ {
			fsys.addFile(fmt.Sprintf("local/models/keyword/en-US/ALEXA/f%02d.bin", i), []byte("m"))
		}
		lim := DefaultStageLimits()
		lim.MaxModelFiles = 5
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("err = %v, want ErrLimit", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("MaxModelDepth cap", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		fsys.addFile("local/models/keyword/en-US/ALEXA/d1/d2/d3/d4/leaf.bin", []byte("deep"))
		lim := DefaultStageLimits()
		lim.MaxModelDepth = 3
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("err = %v, want ErrLimit", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("MaxSymlinks cap and symlink loop", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		fsys.addSymlink("lib/libdl.so", "libdl_a.so")
		fsys.addSymlink("lib/libdl_a.so", "libdl.so")
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); !errors.Is(err, ErrLimit) {
			t.Fatalf("symlink loop err = %v, want ErrLimit", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("negative stage limit refused", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		lim := DefaultStageLimits()
		lim.MaxLibs = -1
		if _, err := Stage(fsys, t.TempDir(), nil, lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("negative limit err = %v, want ErrLimit", err)
		}
	})

	t.Run("non-empty dst refused", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		dst := t.TempDir()
		if err := os.WriteFile(filepath.Join(dst, "existing.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("non-empty dst err = %v, want ErrFormat", err)
		}
	})

	t.Run("symlink dst refused", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		realDst := t.TempDir()
		linkDst := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(realDst, linkDst); err != nil {
			t.Fatal(err)
		}
		if _, err := Stage(fsys, linkDst, nil, DefaultStageLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("symlink dst err = %v, want ErrFormat", err)
		}
	})
}

func TestStagePathTraversalAndSymlinkEscapes(t *testing.T) {
	t.Run("invalid locale traversal", func(t *testing.T) {
		for _, badLoc := range []string{"..", "../etc", "a/b", `a\b`, "en-US\x00"} {
			fsys := makeValidStageMemFS()
			if _, err := Stage(fsys, t.TempDir(), []string{badLoc}, DefaultStageLimits()); !errors.Is(err, ErrFormat) {
				t.Errorf("locale %q err = %v, want ErrFormat", badLoc, err)
			}
		}
	})

	t.Run("invalid DT_NEEDED traversal", func(t *testing.T) {
		for _, badDep := range []string{"../evil.so", "/etc/passwd", "sub/lib.so", "..", `a\b.so`} {
			fsys := makeValidStageMemFS()
			fsys.addFile("lib/libpryon.so", stageTestBuildARM32ELF([]string{badDep}, 0))
			dst := t.TempDir()
			if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); !errors.Is(err, ErrFormat) {
				t.Errorf("DT_NEEDED %q err = %v, want ErrFormat", badDep, err)
			}
			assertDirEmpty(t, dst)
		}
	})

	t.Run("symlink escapes refused", func(t *testing.T) {
		cases := []struct {
			name  string
			setup func(*stageMemFS)
		}{
			{
				name: "lib relative escape",
				setup: func(f *stageMemFS) {
					f.addSymlink("lib/libdl.so", "../../etc/passwd")
				},
			},
			{
				name: "lib absolute escape",
				setup: func(f *stageMemFS) {
					f.addSymlink("lib/libdl.so", "/etc/passwd")
				},
			},
			{
				name: "lib absolute /system/.. escape",
				setup: func(f *stageMemFS) {
					f.addSymlink("lib/libdl.so", "/system/../../etc/passwd")
				},
			},
			{
				name: "linker absolute escape",
				setup: func(f *stageMemFS) {
					f.addSymlink("bin/linker", "/usr/bin/sh")
				},
			},
			{
				name: "build.prop relative escape",
				setup: func(f *stageMemFS) {
					f.addSymlink("build.prop", "../outside.prop")
				},
			},
			{
				name: "model file relative escape",
				setup: func(f *stageMemFS) {
					f.addSymlink("local/models/keyword/en-US/ALEXA/evil.bin", "../../../../../../etc/shadow")
				},
			},
			{
				name: "model locale dir absolute escape",
				setup: func(f *stageMemFS) {
					f.addSymlink("local/models/keyword/de-DE", "/etc")
				},
			},
			{
				name: "symlink target with NUL",
				setup: func(f *stageMemFS) {
					f.addSymlink("lib/libdl.so", "libc.so\x00evil")
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fsys := makeValidStageMemFS()
				tc.setup(fsys)
				dst := t.TempDir()
				if _, err := Stage(fsys, dst, []string{"de-DE"}, DefaultStageLimits()); !errors.Is(err, ErrFormat) {
					t.Fatalf("%s err = %v, want ErrFormat", tc.name, err)
				}
				assertDirEmpty(t, dst)
			})
		}
	})

	t.Run("non-regular file in models refused", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		fsys.addSpecial("local/models/keyword/en-US/ALEXA/pipe", fs.ModeNamedPipe|0o644)
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("fifo err = %v, want ErrFormat", err)
		}
		assertDirEmpty(t, dst)
	})

	t.Run("hostile ReadDir entry name refused", func(t *testing.T) {
		fsys := makeValidStageMemFS()
		fsys.injectBadDir = map[string][]Entry{
			"local/models/keyword/en-US/ALEXA": {
				{Name: "../escape", Mode: 0o644, Size: 1},
			},
		}
		dst := t.TempDir()
		if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("bad ReadDir entry err = %v, want ErrFormat", err)
		}
		assertDirEmpty(t, dst)
	})
}

type stageTestExt4File struct {
	path    string
	data    []byte
	symlink string // non-empty => symlink targeting this string
}

// stageTestBuildExt4Image builds a 4 KiB-block ext4 image with two block groups
// (to exercise multi-group inode table prefetching) and a depth-1 extent tree on
// the "lib" directory (to exercise directory extent index prefetching).
func stageTestBuildExt4Image(t *testing.T, files []stageTestExt4File) []byte {
	t.Helper()
	const (
		blockSize      = 4096
		inodeSize      = 256
		inodesPerGroup = 64
		itableBlocks   = (inodesPerGroup * inodeSize) / blockSize // 4 blocks per group
		blocksPerGroup = 128
		numGroups      = 2
		numBlocks      = blocksPerGroup * numGroups
	)

	buf := make([]byte, numBlocks*blockSize)
	incompat := uint32(ext4IncompatFiletype | ext4IncompatExtents | ext4Incompat64Bit)

	// Superblock at byte 1024 (inside block 0).
	sb := buf[1024:2048]
	binary.LittleEndian.PutUint32(sb[0x00:0x04], inodesPerGroup*numGroups) // s_inodes_count
	binary.LittleEndian.PutUint32(sb[0x04:0x08], numBlocks)                // s_blocks_count_lo
	binary.LittleEndian.PutUint32(sb[0x14:0x18], 0)                        // s_first_data_block
	binary.LittleEndian.PutUint32(sb[0x18:0x1C], 2)                        // s_log_block_size (4 KiB)
	binary.LittleEndian.PutUint32(sb[0x20:0x24], blocksPerGroup)           // s_blocks_per_group
	binary.LittleEndian.PutUint32(sb[0x28:0x2C], inodesPerGroup)           // s_inodes_per_group
	binary.LittleEndian.PutUint16(sb[0x38:0x3A], ext4SuperMagic)           // s_magic
	binary.LittleEndian.PutUint32(sb[0x4C:0x50], ext4RevDynamic)           // s_rev_level
	binary.LittleEndian.PutUint16(sb[0x58:0x5A], inodeSize)                // s_inode_size
	binary.LittleEndian.PutUint32(sb[0x60:0x64], incompat)                 // s_feature_incompat
	binary.LittleEndian.PutUint16(sb[0xFE:0x100], 64)                      // s_desc_size

	// Group descriptors in block 1 (64 bytes each).
	itableStart := [numGroups]uint64{2, blocksPerGroup}
	gdtOff := blockSize
	for g := 0; g < numGroups; g++ {
		off := gdtOff + g*64
		binary.LittleEndian.PutUint32(buf[off+0x08:off+0x0C], uint32(itableStart[g]))
		binary.LittleEndian.PutUint32(buf[off+0x28:off+0x2C], uint32(itableStart[g]>>32))
	}

	writeInode := func(ino uint32, mode uint16, size uint64, blocks uint32, flags uint32, iBlock []byte) {
		g := (ino - 1) / inodesPerGroup
		idx := (ino - 1) % inodesPerGroup
		off := itableStart[g]*blockSize + uint64(idx)*inodeSize
		raw := buf[off : off+128]
		binary.LittleEndian.PutUint16(raw[0x00:0x02], mode)
		binary.LittleEndian.PutUint32(raw[0x04:0x08], uint32(size))
		binary.LittleEndian.PutUint16(raw[0x1A:0x1C], 1)
		binary.LittleEndian.PutUint32(raw[0x1C:0x20], blocks)
		binary.LittleEndian.PutUint32(raw[0x20:0x24], flags)
		copy(raw[0x28:0x64], iBlock)
		binary.LittleEndian.PutUint32(raw[0x6C:0x70], uint32(size>>32))
	}

	// Build a directory tree in memory first, assigning inodes across both groups.
	type node struct {
		ino      uint32
		name     string
		isDir    bool
		symlink  string
		data     []byte
		children map[string]*node
		parent   *node
	}

	// Start regular allocations after reserved inodes (1..10) in group 0 and at group 1's start.
	nextInoG0 := uint32(11)
	nextInoG1 := uint32(inodesPerGroup + 1)
	toggleGroup := false
	allocIno := func() uint32 {
		toggleGroup = !toggleGroup
		if toggleGroup && nextInoG0 <= inodesPerGroup {
			ino := nextInoG0
			nextInoG0++
			return ino
		}
		if nextInoG1 <= inodesPerGroup*numGroups {
			ino := nextInoG1
			nextInoG1++
			return ino
		}
		if nextInoG0 <= inodesPerGroup {
			ino := nextInoG0
			nextInoG0++
			return ino
		}
		t.Fatalf("synthetic ext4 ran out of inodes")
		return 0
	}

	root := &node{ino: 2, name: "", isDir: true, children: make(map[string]*node)}
	root.parent = root

	ensureDir := func(rel string) *node {
		cur := root
		if rel == "" || rel == "." {
			return cur
		}
		for _, comp := range strings.Split(rel, "/") {
			if comp == "" || comp == "." {
				continue
			}
			child, ok := cur.children[comp]
			if !ok {
				child = &node{
					ino:      allocIno(),
					name:     comp,
					isDir:    true,
					children: make(map[string]*node),
					parent:   cur,
				}
				cur.children[comp] = child
			}
			cur = child
		}
		return cur
	}

	for _, f := range files {
		dir, base := path.Split(strings.TrimPrefix(f.path, "/"))
		parent := ensureDir(strings.TrimSuffix(dir, "/"))
		parent.children[base] = &node{
			ino:     allocIno(),
			name:    base,
			isDir:   false,
			symlink: f.symlink,
			data:    f.data,
			parent:  parent,
		}
	}

	// Block allocator: group 0 data blocks [2+itableBlocks .. blocksPerGroup),
	// then group 1 data blocks [blocksPerGroup+itableBlocks .. numBlocks).
	nextBlk := uint64(2 + itableBlocks)
	allocBlocks := func(n uint64) uint64 {
		if n == 0 {
			return 0
		}
		if nextBlk < blocksPerGroup && nextBlk+n > blocksPerGroup {
			nextBlk = blocksPerGroup + itableBlocks
		}
		if nextBlk+n > numBlocks {
			t.Fatalf("synthetic ext4 ran out of blocks (need %d at %d)", n, nextBlk)
		}
		start := nextBlk
		nextBlk += n
		return start
	}

	// Collect all nodes in deterministic BFS order: directories first, then files.
	var dirs []*node
	var regulars []*node
	var walk func(n *node)
	walk = func(n *node) {
		if n.isDir {
			dirs = append(dirs, n)
			names := make([]string, 0, len(n.children))
			for k := range n.children {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, k := range names {
				walk(n.children[k])
			}
		} else {
			regulars = append(regulars, n)
		}
	}
	walk(root)

	writeDirEntries := func(blk uint64, entries []synthDirEnt) {
		b := buf[blk*blockSize : (blk+1)*blockSize]
		var off uint32
		for i, e := range entries {
			recLen := uint32((8 + len(e.name) + 3) &^ 3)
			if i == len(entries)-1 {
				recLen = blockSize - off
			}
			binary.LittleEndian.PutUint32(b[off:off+4], e.ino)
			binary.LittleEndian.PutUint16(b[off+4:off+6], uint16(recLen))
			b[off+6] = byte(len(e.name))
			b[off+7] = e.fileType
			copy(b[off+8:off+8+uint32(len(e.name))], e.name)
			off += recLen
		}
	}

	for _, d := range dirs {
		names := make([]string, 0, len(d.children))
		for k := range d.children {
			names = append(names, k)
		}
		sort.Strings(names)
		entries := make([]synthDirEnt, 0, len(names)+2)
		entries = append(entries,
			synthDirEnt{ino: d.ino, name: ".", fileType: 2},
			synthDirEnt{ino: d.parent.ino, name: "..", fileType: 2},
		)
		for _, k := range names {
			c := d.children[k]
			ft := byte(1)
			if c.isDir {
				ft = 2
			} else if c.symlink != "" {
				ft = 7
			}
			entries = append(entries, synthDirEnt{ino: c.ino, name: k, fileType: ft})
		}

		if d.name == "lib" {
			// Exercise a depth-1 extent tree on a directory inode (extent leaf block
			// allocated before the directory data block, matching ascending order).
			leafBlk := allocBlocks(1)
			dirBlk := allocBlocks(1)
			writeDirEntries(dirBlk, entries)
			leaf := buf[leafBlk*blockSize : (leafBlk+1)*blockSize]
			writeExtentHeader(leaf, 1, 340, 0)
			writeExtentLeaf(leaf, 0, 0, 1, dirBlk)
			var ib [60]byte
			writeExtentHeader(ib[:], 1, 4, 1)
			writeExtentIndex(ib[:], 0, 0, leafBlk)
			writeInode(d.ino, ext4ModeIFDIR|0o755, blockSize, 16, ext4InodeFlagExtents, ib[:])
		} else {
			dirBlk := allocBlocks(1)
			writeDirEntries(dirBlk, entries)
			writeInode(d.ino, ext4ModeIFDIR|0o755, blockSize, 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, dirBlk))
		}
	}

	for _, f := range regulars {
		if f.symlink != "" {
			if len(f.symlink) <= 60 {
				writeInode(f.ino, ext4ModeIFLNK|0o777, uint64(len(f.symlink)), 0, 0, []byte(f.symlink))
			} else {
				blk := allocBlocks(1)
				copy(buf[blk*blockSize:], []byte(f.symlink))
				writeInode(f.ino, ext4ModeIFLNK|0o777, uint64(len(f.symlink)), 8, ext4InodeFlagExtents, singleExtentIBlock(0, 1, blk))
			}
			continue
		}
		nBlks := uint64((len(f.data) + blockSize - 1) / blockSize)
		if nBlks == 0 {
			var ib [60]byte
			writeExtentHeader(ib[:], 0, 4, 0)
			writeInode(f.ino, ext4ModeIFREG|0o644, 0, 0, ext4InodeFlagExtents, ib[:])
			continue
		}
		startBlk := allocBlocks(nBlks)
		copy(buf[startBlk*blockSize:], f.data)
		writeInode(f.ino, ext4ModeIFREG|0o644, uint64(len(f.data)), uint32(nBlks*8), ext4InodeFlagExtents, singleExtentIBlock(0, uint16(nBlks), startBlk))
	}

	return buf
}

// stageTestBuildAscendingBlockOTAZip wraps a raw ext4 image into a block-based OTA zip
// (system.transfer.list + system.new.dat.br) with ascending "new" block ranges, matching
// real Android/Fire OS OTA layout.
func stageTestBuildAscendingBlockOTAZip(t *testing.T, raw []byte) []byte {
	t.Helper()
	if len(raw)%int(BlockOTABlockSize) != 0 {
		t.Fatalf("raw size %d not block-aligned", len(raw))
	}
	totalBlocks := int64(len(raw)) / BlockOTABlockSize
	var newRanges, zeroRanges []BlockRange
	var dat bytes.Buffer
	var newBlocks int64

	for b := int64(0); b < totalBlocks; {
		off := b * BlockOTABlockSize
		if sparseTestIsAllZero(raw[off : off+BlockOTABlockSize]) {
			start := b
			b++
			for b < totalBlocks && sparseTestIsAllZero(raw[b*BlockOTABlockSize:(b+1)*BlockOTABlockSize]) {
				b++
			}
			zeroRanges = append(zeroRanges, BlockRange{Start: start, End: b})
			continue
		}
		start := b
		b++
		for b < totalBlocks && !sparseTestIsAllZero(raw[b*BlockOTABlockSize:(b+1)*BlockOTABlockSize]) {
			b++
		}
		newRanges = append(newRanges, BlockRange{Start: start, End: b})
		newBlocks += b - start
		dat.Write(raw[start*BlockOTABlockSize : b*BlockOTABlockSize])
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "4\n%d\n0\n0\n", newBlocks)
	if len(newRanges) > 0 {
		fmt.Fprintf(&sb, "new %s\n", blockOTATestFormatRangeSet(newRanges))
	}
	if len(zeroRanges) > 0 {
		fmt.Fprintf(&sb, "zero %s\n", blockOTATestFormatRangeSet(zeroRanges))
	}
	newDatBr := blockOTATestCompressBrotli(t, dat.Bytes())

	return buildZipWithModes(t, []struct {
		name   string
		mode   fs.FileMode
		method uint16
		data   []byte
	}{
		{name: "META-INF/com/android/metadata", method: zip.Deflate, data: []byte("ota-type=BLOCK\npre-device=checkers\n")},
		{name: "system.transfer.list", method: zip.Deflate, data: []byte(sb.String())},
		{name: "system.new.dat.br", method: zip.Store, data: newDatBr},
		{name: "system.patch.dat", method: zip.Store, data: nil},
	})
}

func TestStageBlockOTAPassBudget(t *testing.T) {
	bp := []byte("ro.product.device=checkers\nro.build.version.incremental=7654\nro.build.display.id=PS7654/100\n")
	linker := stageTestBuildARM32ELF(nil, 256)

	// 3-level DT_NEEDED chain:
	//   seeds:  libpryon_v2.so -> [libw1a.so, libw1b.so]
	//           libPryonDetector.so -> [libw1b.so, libw1c.so]
	//   wave 1: libw1a.so -> [libw2a.so], libw1b.so -> [libw2a.so, libw2b.so], libw1c.so -> [libw2b.so]
	//   wave 2: libw2a.so -> [libw3a.so], libw2b.so -> [libw3b.so]
	//   wave 3: libw3a.so, libw3b.so (leaf)
	libPryon := stageTestBuildARM32ELF([]string{"libw1a.so", "libw1b.so"}, 128)
	libDet := stageTestBuildARM32ELF([]string{"libw1b.so", "libw1c.so"}, 128)
	libW1A := stageTestBuildARM32ELF([]string{"libw2a.so"}, 128)
	libW1B := stageTestBuildARM32ELF([]string{"libw2a.so", "libw2b.so"}, 128)
	libW1C := stageTestBuildARM32ELF([]string{"libw2b.so"}, 128)
	libW2A := stageTestBuildARM32ELF([]string{"libw3a.so"}, 128)
	libW2B := stageTestBuildARM32ELF([]string{"libw3b.so"}, 128)
	libW3A := stageTestBuildARM32ELF(nil, 128)
	libW3B := stageTestBuildARM32ELF(nil, 128)
	libUnused := stageTestBuildARM32ELF([]string{"libmissing_unused.so"}, 128)

	modelEn1 := []byte("en-US pryon manifest bytes")
	modelEn2 := bytes.Repeat([]byte("W"), 5000) // multi-block model file in nested subdir
	modelDe1 := []byte("de-DE deep weights")

	raw := stageTestBuildExt4Image(t, []stageTestExt4File{
		{path: "build.prop", data: bp},
		{path: "bin/linker_real", data: linker},
		{path: "bin/linker", symlink: "linker_real"},
		{path: "lib/libpryon_v2.so", data: libPryon},
		{path: "lib/libPryonDetector.so", data: libDet},
		{path: "lib/libw1a.so", data: libW1A},
		{path: "lib/libw1b.so", data: libW1B},
		{path: "lib/libw1c.so", data: libW1C},
		{path: "lib/libw2a.so", data: libW2A},
		{path: "lib/libw2b.so", data: libW2B},
		{path: "lib/libw3a.so", data: libW3A},
		{path: "lib/libw3b.so", data: libW3B},
		{path: "lib/libunused.so", data: libUnused},
		{path: "local/models/keyword/en-US/ALEXA/pryon.manifest", data: modelEn1},
		{path: "local/models/keyword/en-US/ALEXA/sub/deep/weights.dat", data: modelEn2},
		{path: "local/models/keyword/de-DE/ALEXA/nested/de.bin", data: modelDe1},
		{path: "local/models/keyword/fr-FR/ALEXA/ignored.bin", data: []byte("unrequested locale")},
		{path: "local/models/keyword/en-US/ECHO/other.bin", data: []byte("non-alexa wakeword")},
		{path: "etc/decoy.txt", data: []byte("unused file")},
	})
	zdata := stageTestBuildAscendingBlockOTAZip(t, raw)

	fsys, info, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
	if err != nil {
		t.Fatalf("OpenSystem: %v", err)
	}
	if info.Kind != SourceBlockOTA {
		t.Fatalf("info.Kind = %q, want %q", info.Kind, SourceBlockOTA)
	}
	if err := CheckBoard(info, "checkers"); err != nil {
		t.Fatalf("CheckBoard: %v", err)
	}

	mpFS, _ := unwrapMultiPass(fsys)
	if mpFS == nil {
		t.Fatalf("expected multiPassFS for block OTA, got %T", fsys)
	}
	openPasses := mpFS.mp.Passes()
	if openPasses > 3 {
		t.Fatalf("OpenSystem took %d passes, want <= 3", openPasses)
	}

	dst := t.TempDir()
	staged, err := Stage(fsys, dst, []string{"de-DE"}, DefaultStageLimits())
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}

	totalPasses := mpFS.mp.Passes()
	if totalPasses > 8 {
		t.Fatalf("total passes = %d (open=%d), want <= 8 for 3-level DT_NEEDED chain", totalPasses, openPasses)
	}
	if totalPasses > BlockOTAMaxPasses {
		t.Fatalf("total passes = %d exceeds BlockOTAMaxPasses (%d)", totalPasses, BlockOTAMaxPasses)
	}

	gotFiles := assertStageTreeCleanModes(t, dst)
	wantFiles := []string{
		"bin/linker",
		"build.prop",
		"lib/libPryonDetector.so",
		"lib/libpryon_v2.so",
		"lib/libw1a.so",
		"lib/libw1b.so",
		"lib/libw1c.so",
		"lib/libw2a.so",
		"lib/libw2b.so",
		"lib/libw3a.so",
		"lib/libw3b.so",
		"local/models/keyword/de-DE/ALEXA/nested/de.bin",
		"local/models/keyword/en-US/ALEXA/pryon.manifest",
		"local/models/keyword/en-US/ALEXA/sub/deep/weights.dat",
	}
	if !slices.Equal(gotFiles, wantFiles) {
		t.Fatalf("staged files =\n%v\nwant\n%v", gotFiles, wantFiles)
	}
	if staged.Libs != 9 {
		t.Errorf("staged.Libs = %d, want 9", staged.Libs)
	}
	if staged.ModelFiles != 3 {
		t.Errorf("staged.ModelFiles = %d, want 3", staged.ModelFiles)
	}
	if !slices.Equal(staged.Locales, []string{"de-DE", "en-US"}) {
		t.Errorf("staged.Locales = %v, want [de-DE en-US]", staged.Locales)
	}

	gotModel, err := os.ReadFile(filepath.Join(dst, "local/models/keyword/en-US/ALEXA/sub/deep/weights.dat"))
	if err != nil {
		t.Fatalf("read staged nested model: %v", err)
	}
	if !bytes.Equal(gotModel, modelEn2) {
		t.Fatalf("staged nested model bytes mismatch")
	}
	gotLeaf, err := os.ReadFile(filepath.Join(dst, "lib/libw3b.so"))
	if err != nil {
		t.Fatalf("read staged wave-3 lib: %v", err)
	}
	if !bytes.Equal(gotLeaf, libW3B) {
		t.Fatalf("staged wave-3 lib bytes mismatch")
	}
}

func TestStageBlockOTAPassCapExceeded(t *testing.T) {
	// A 9-level DT_NEEDED chain needs 2 metadata passes + 1 initial data pass + 9 wave passes
	// = 12 passes, which exceeds BlockOTAMaxPasses (10) and must fail with ErrLimit.
	files := []stageTestExt4File{
		{path: "build.prop", data: []byte("ro.product.device=checkers\nro.build.display.id=PS7654/100\n")},
		{path: "bin/linker", data: stageTestBuildARM32ELF(nil, 0)},
		{path: "local/models/keyword/en-US/ALEXA/pryon.manifest", data: []byte("manifest")},
		{path: "lib/libpryon.so", data: stageTestBuildARM32ELF([]string{"libw1.so"}, 0)},
	}
	for i := 1; i <= 9; i++ {
		var deps []string
		if i < 9 {
			deps = []string{fmt.Sprintf("libw%d.so", i+1)}
		}
		files = append(files, stageTestExt4File{
			path: fmt.Sprintf("lib/libw%d.so", i),
			data: stageTestBuildARM32ELF(deps, 0),
		})
	}

	raw := stageTestBuildExt4Image(t, files)
	zdata := stageTestBuildAscendingBlockOTAZip(t, raw)

	fsys, _, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
	if err != nil {
		t.Fatalf("OpenSystem: %v", err)
	}
	dst := t.TempDir()
	_, err = Stage(fsys, dst, nil, DefaultStageLimits())
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("Stage err = %v, want ErrLimit (pass cap %d)", err, BlockOTAMaxPasses)
	}
	assertDirEmpty(t, dst)
}

// Amazon's own update files keep some languages' models in one shared folder: on a Show 5
// 2nd gen, local/models/keyword/{fr-FR,fr-CA,it-IT}/ALEXA are links to ../world/ALEXA (#866).
// Those languages get the shared model as real files under their own names, and a link
// that climbs out of /system is refused rather than followed.
func TestStageLocaleLinkedToSharedWorldModel(t *testing.T) {
	newFS := func() *stageMemFS {
		fsys := makeValidStageMemFS()
		fsys.addFile("local/models/keyword/world/ALEXA/pryon.manifest", []byte("world manifest"))
		fsys.addFile("local/models/keyword/world/ALEXA/sub/model.bin", []byte("world model bytes"))
		for _, loc := range []string{"fr-FR", "fr-CA", "it-IT"} {
			fsys.addSymlink("local/models/keyword/"+loc+"/ALEXA", "../world/ALEXA")
		}
		return fsys
	}

	t.Run("linked locales adopt the shared model", func(t *testing.T) {
		dst := t.TempDir()
		staged, err := Stage(newFS(), dst, []string{"fr-FR", "fr-CA", "it-IT"}, DefaultStageLimits())
		if err != nil {
			t.Fatalf("Stage: %v", err)
		}
		if !slices.Equal(staged.Locales, []string{"en-US", "fr-CA", "fr-FR", "it-IT"}) &&
			!slices.Equal(staged.Locales, []string{"en-US", "fr-FR", "fr-CA", "it-IT"}) {
			t.Fatalf("staged.Locales = %v, want en-US, fr-FR, fr-CA and it-IT", staged.Locales)
		}
		got := assertStageTreeCleanModes(t, dst) // also fails on any symlink in the staging dir
		for _, loc := range []string{"fr-FR", "fr-CA", "it-IT"} {
			for _, f := range []string{"pryon.manifest", "sub/model.bin"} {
				rel := "local/models/keyword/" + loc + "/ALEXA/" + f
				if !slices.Contains(got, rel) {
					t.Fatalf("staged files %v missing %s", got, rel)
				}
			}
			b, err := os.ReadFile(filepath.Join(dst, "local/models/keyword", loc, "ALEXA/sub/model.bin"))
			if err != nil || string(b) != "world model bytes" {
				t.Fatalf("%s model = %q, %v; want the shared world model", loc, b, err)
			}
		}
		for _, f := range got {
			if strings.Contains(f, "/world/") {
				t.Fatalf("unrequested shared folder staged under its own name: %s", f)
			}
		}
	})

	for _, target := range []string{
		"../../../../../world/ALEXA",        // one folder above /system
		"../../../../../../etc/ALEXA",       // further out
		"/world/ALEXA",                      // absolute outside /system
		"/system/../../world/ALEXA",         // absolute that climbs out
		"../world/../../../../../etc/ALEXA", // climbs out after a real folder
	} {
		t.Run("escape "+target, func(t *testing.T) {
			fsys := newFS()
			fsys.addSymlink("local/models/keyword/fr-FR/ALEXA", target)
			dst := t.TempDir()
			if _, err := Stage(fsys, dst, []string{"fr-FR"}, DefaultStageLimits()); !errors.Is(err, ErrFormat) {
				t.Fatalf("err = %v, want ErrFormat", err)
			}
			assertDirEmpty(t, dst)
		})
	}
}

// The libraries a model set has the engine open are copied, though no DT_NEEDED names them, and are no
// engine by themselves (techo5-dot#127).
func TestStageTakesModelLibraries(t *testing.T) {
	const lib = "lib/libtvm_modelops_ww_v5_cnet.so"
	tvm := stageTestBuildARM32ELF([]string{"libm.so"}, 64)
	fsys := makeValidStageMemFS()
	fsys.addFile(lib, tvm)
	dst := t.TempDir()
	if _, err := Stage(fsys, dst, nil, DefaultStageLimits()); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, lib)); err != nil || !bytes.Equal(got, tvm) {
		t.Errorf("%s was not copied (err %v)", lib, err)
	}

	raw := stageTestBuildExt4Image(t, []stageTestExt4File{
		{path: "build.prop", data: []byte("ro.product.device=laser\nro.build.version.incremental=7654\nro.build.display.id=PS7654/100\n")},
		{path: "bin/linker", data: stageTestBuildARM32ELF(nil, 256)},
		{path: "lib/libm.so", data: stageTestBuildARM32ELF(nil, 128)},
		{path: "lib/libpryon.so", data: stageTestBuildARM32ELF([]string{"libm.so"}, 128)},
		{path: lib, data: tvm},
		{path: "local/models/keyword/en-US/ALEXA/pryon.manifest", data: []byte("en-US manifest")},
	})
	zdata := stageTestBuildAscendingBlockOTAZip(t, raw)
	ota, _, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	dst = t.TempDir()
	if _, err := Stage(ota, dst, nil, DefaultStageLimits()); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, lib)); err != nil || !bytes.Equal(got, tvm) {
		t.Errorf("%s was not copied from an update file (err %v)", lib, err)
	}

	none := newStageMemFS()
	none.addFile("build.prop", []byte("ro.product.device=athena\n"))
	none.addFile("bin/linker", stageTestBuildARM32ELF(nil, 0))
	none.addFile(lib, tvm)
	if _, err := Stage(none, t.TempDir(), nil, DefaultStageLimits()); !errors.Is(err, ErrNotFound) {
		t.Errorf("no engine: %v, want ErrNotFound", err)
	}
}

// stageTestBuild64 is a library for another machine.
func stageTestBuild64() []byte {
	b := stageTestBuildARM32ELF(nil, 0)
	binary.LittleEndian.PutUint16(b[18:], uint16(elf.EM_386))
	return b
}

// A library a model set may open that is damaged, or needs what isn't there, is left out, and so is what only
// it needs; the copy goes on.
func TestStageLeavesOutABadModelLibrary(t *testing.T) {
	files := map[string][]byte{
		"libtvm_modelops_bad.so":   []byte("not a library"),
		"libtvm_modelops_64bit.so": stageTestBuild64(),
		"libtvm_modelops_gone.so":  stageTestBuildARM32ELF([]string{"libonly.so", "libgone.so"}, 0),
		"libtvm_modelops_good.so":  stageTestBuildARM32ELF([]string{"libextra.so"}, 0),
		"libonly.so":               stageTestBuildARM32ELF(nil, 0),
		"libextra.so":              stageTestBuildARM32ELF([]string{"libc.so"}, 0),
	}
	check := func(t *testing.T, fsys FS, lim StageLimits, want ...string) {
		t.Helper()
		dst := t.TempDir()
		staged, err := Stage(fsys, dst, nil, lim)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range assertStageTreeCleanModes(t, dst) {
			if lib, ok := strings.CutPrefix(f, "lib/"); ok {
				got = append(got, lib)
			}
		}
		if !slices.Equal(got, want) || staged.Libs != len(want) {
			t.Errorf("libraries %v (%d counted), want %v", got, staged.Libs, want)
		}
	}
	engine := []string{"libc.so", "libdl.so", "libm.so", "libpryon.so"}

	fsys := makeValidStageMemFS()
	for n, b := range files {
		fsys.addFile("lib/"+n, b)
	}
	fsys.addSymlink("lib/libtvm_modelops_link.so", "nowhere.so")
	fsys.addSymlink("lib/libtvm_modelops_loop.so", "libtvm_modelops_loop.so")
	check(t, fsys, DefaultStageLimits(), "libc.so", "libdl.so", "libextra.so", "libm.so", "libpryon.so", "libtvm_modelops_good.so")

	few := DefaultStageLimits()
	few.MaxLibs = len(engine) + 1 // room for the good one, not for what it needs
	check(t, fsys, few, engine...)

	// More of them than are held at once are not read, whatever their number; the copy goes on.
	many := makeValidStageMemFS()
	big := stageTestBuildARM32ELF(nil, 3<<20)
	for i := range 40 {
		many.addFile(fmt.Sprintf("lib/libtvm_modelops_%02d.so", i), big)
	}
	entries, err := many.ReadDir("lib")
	if err != nil {
		t.Fatal(err)
	}
	m := newModelLibs(many, DefaultStageLimits(), entries)
	if n := len(m.unread()); n != maxModelLibs/len(big) || m.bytes > maxModelLibs {
		t.Errorf("%d of them, %d bytes, would be read", n, m.bytes)
	}
	check(t, many, DefaultStageLimits(), "libc.so", "libdl.so", "libm.so", "libpryon.so",
		"libtvm_modelops_00.so", "libtvm_modelops_01.so", "libtvm_modelops_02.so", "libtvm_modelops_03.so", "libtvm_modelops_04.so")
	small := DefaultStageLimits()
	small.MaxLibs = 6
	if m := newModelLibs(many, small, entries); len(m.found) != small.MaxLibs {
		t.Errorf("%d of them looked at, the limit is %d", len(m.found), small.MaxLibs)
	}

	ext := []stageTestExt4File{
		{path: "build.prop", data: []byte("ro.product.device=laser\nro.build.version.incremental=7654\nro.build.display.id=PS7654/100\n")},
		{path: "bin/linker", data: stageTestBuildARM32ELF(nil, 256)},
		{path: "lib/libc.so", data: stageTestBuildARM32ELF(nil, 128)},
		{path: "lib/libpryon.so", data: stageTestBuildARM32ELF([]string{"libc.so"}, 128)},
		{path: "local/models/keyword/en-US/ALEXA/pryon.manifest", data: []byte("en-US manifest")},
	}
	for _, n := range slices.Sorted(maps.Keys(files)) {
		ext = append(ext, stageTestExt4File{path: "lib/" + n, data: files[n]})
	}
	zdata := stageTestBuildAscendingBlockOTAZip(t, stageTestBuildExt4Image(t, ext))
	ota, _, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	check(t, ota, DefaultStageLimits(), "libc.so", "libextra.so", "libpryon.so", "libtvm_modelops_good.so")
}
