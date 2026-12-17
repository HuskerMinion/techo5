package upload

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/rangefeed"
)

// fakeTransport serves byte ranges from an in-memory image with an optional
// hook for cancellation or synchronization tests.
type fakeTransport struct {
	data      []byte
	onRequest func(ctx context.Context, off, n int64) error
}

func (f *fakeTransport) Request(ctx context.Context, off, n int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.onRequest != nil {
		if err := f.onRequest(ctx, off, n); err != nil {
			return nil, err
		}
	}
	if off < 0 || n < 0 || off+n > int64(len(f.data)) {
		return nil, rangefeed.ErrFormat
	}
	out := make([]byte, n)
	copy(out, f.data[off:off+n])
	return out, nil
}

// buildARM32ELF constructs a minimal valid 32-bit little-endian ARM ELF shared
// object with real .dynstr and .dynamic (DT_NEEDED) sections so debug/elf reads
// its dependencies in both extract.Stage and vendorwake.Adopt.
func buildARM32ELF(needed []string) []byte {
	const (
		ehdrSize = 52
		shdrSize = 40
	)
	shstrtab := []byte("\x00.dynstr\x00.dynamic\x00.shstrtab\x00")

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
	clear(dynEntry[:])
	dynamic.Write(dynEntry[:])

	dynstrOff := ehdrSize
	dynamicOff := (dynstrOff + dynstr.Len() + 3) &^ 3
	shstrOff := dynamicOff + dynamic.Len()
	shoff := (shstrOff + len(shstrtab) + 3) &^ 3
	totalSize := shoff + 4*shdrSize

	buf := make([]byte, totalSize)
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

	writeShdr(1, 1, uint32(elf.SHT_STRTAB), uint32(dynstrOff), uint32(dynstr.Len()), 0, 1, 0)
	writeShdr(2, 9, uint32(elf.SHT_DYNAMIC), uint32(dynamicOff), uint32(dynamic.Len()), 1, 4, 8)
	writeShdr(3, 18, uint32(elf.SHT_STRTAB), uint32(shstrOff), uint32(len(shstrtab)), 0, 1, 0)

	return buf
}

type tarEntry struct {
	name string
	mode int64
	data []byte
}

func buildTarImage(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     mode,
			Size:     int64(len(e.data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar WriteHeader %q: %v", e.name, err)
		}
		if _, err := tw.Write(e.data); err != nil {
			t.Fatalf("tar Write %q: %v", e.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	return buf.Bytes()
}

func buildValidSystemTar(t *testing.T, device, buildInc, displayID string, extraLocales ...string) []byte {
	t.Helper()
	prop := "ro.product.device=" + device + "\n" +
		"ro.build.version.incremental=" + buildInc + "\n" +
		"ro.build.display.id=" + displayID + "\n"

	entries := []tarEntry{
		{name: "system/build.prop", mode: 0o644, data: []byte(prop)},
		{name: "system/bin/linker", mode: 0o755, data: buildARM32ELF(nil)},
		{name: "system/lib/libpryon.so", mode: 0o644, data: buildARM32ELF([]string{"libc.so"})},
		{name: "system/lib/libc.so", mode: 0o644, data: buildARM32ELF(nil)},
		{name: "system/local/models/keyword/en-US/ALEXA/pryon.manifest", mode: 0o644, data: []byte("model=alexa-en-US\n")},
		{name: "system/local/models/keyword/en-US/ALEXA/pryon.config", mode: 0o644, data: []byte("config=en-US\n")},
	}
	for _, loc := range extraLocales {
		entries = append(entries, tarEntry{
			name: "system/local/models/keyword/" + loc + "/ALEXA/pryon.manifest",
			mode: 0o644,
			data: []byte("model=alexa-" + loc + "\n"),
		})
	}
	return buildTarImage(t, entries)
}

func buildIncrementalZip(t *testing.T, device string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, item := range []struct {
		name string
		data []byte
	}{
		{
			name: "META-INF/com/android/metadata",
			data: []byte("ota-type=INCREMENTAL\npre-device=" + device + "\n"),
		},
		{
			name: "system/build.prop",
			data: []byte("ro.product.device=" + device + "\nro.build.display.id=PS7000/1\n"),
		},
	} {
		w, err := zw.Create(item.name)
		if err != nil {
			t.Fatalf("zip Create %q: %v", item.name, err)
		}
		if _, err := w.Write(item.data); err != nil {
			t.Fatalf("zip Write %q: %v", item.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close: %v", err)
	}
	return buf.Bytes()
}

func newTestJob(t *testing.T, ctx context.Context, tr rangefeed.Transport, size int64) *rangefeed.Job {
	t.Helper()
	src, err := rangefeed.NewSource(ctx, tr, size, rangefeed.Options{
		BlockSize: 4 << 10,
	})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	return &rangefeed.Job{
		Name:   "system.tar",
		Size:   size,
		Source: src,
	}
}

func withTempStagingRoot(t *testing.T) string {
	t.Helper()
	setupTestExtractor(t)
	root := filepath.Join(t.TempDir(), "vw-stage")
	old := StagingRoot
	StagingRoot = root
	t.Cleanup(func() { StagingRoot = old })
	return root
}

func assertStagingEmpty(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatalf("ReadDir staging root %q: %v", root, err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("staging root %q not cleaned up; leftover entries: %v", root, names)
	}
}

func TestBoardFor(t *testing.T) {
	for _, want := range []string{
		"rook", "athena", "cronos", "checkers", "crown",
		"biscuit", "biscuit_puffin", "donut", "donut_puffin",
		"radar", "cupcake", "cannoli", "brownie",
	} {
		got, ok := BoardFor(want)
		if !ok || got != want {
			t.Errorf("BoardFor(%q) = (%q, %v), want (%q, true)", want, got, ok, want)
		}
	}
	for _, unsupported := range []string{"", "skylight", "thinksmart", "sparrow", "android", "unknown"} {
		if got, ok := BoardFor(unsupported); ok || got != "" {
			t.Errorf("BoardFor(%q) = (%q, %v), want (\"\", false)", unsupported, got, ok)
		}
	}
}

func TestOfferable(t *testing.T) {
	dir := t.TempDir()
	hPath := filepath.Join(dir, "pryon_stream")
	ePath := filepath.Join(dir, "vendorwake-exec")

	oldHelper, oldExec, oldBoard, oldStore := helperPath, execPath, currentBoard, storeDir
	t.Cleanup(func() {
		helperPath = oldHelper
		execPath = oldExec
		currentBoard = oldBoard
		storeDir = oldStore
	})
	helperPath = hPath
	execPath = ePath
	currentBoard = func() string { return "cronos" }
	storeDir = filepath.Join(dir, "store", "techo5")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	// Missing both binaries -> false (inert on Shows today before Phase 3 ships helper).
	if Offerable() {
		t.Fatal("Offerable() = true with missing helper and launcher, want false")
	}

	// Only helper present -> false.
	if err := os.WriteFile(hPath, []byte("helper"), 0o755); err != nil {
		t.Fatal(err)
	}
	if Offerable() {
		t.Fatal("Offerable() = true with missing launcher, want false")
	}

	// Helper and launcher present on Show (no AdoptScript needed) -> true.
	if err := os.WriteFile(ePath, []byte("exec"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !Offerable() {
		t.Fatal("Offerable() = false on cronos with helper and launcher present, want true")
	}

	// Also true on a Dot (Dots that lost Fire OS get upload too).
	currentBoard = func() string { return "biscuit" }
	if !Offerable() {
		t.Fatal("Offerable() = false on biscuit with helper and launcher present, want true")
	}

	// False on a non-Echo panel board even if binaries exist.
	currentBoard = func() string { return "skylight" }
	if Offerable() {
		t.Fatal("Offerable() = true on skylight, want false")
	}
}

// A unit whose store did not mount is not offered the upload: the store must be
// a real directory holding the .techo5-store marker, as the Dot adopt script
// requires.
func TestOfferableNeedsTheStore(t *testing.T) {
	dir := t.TempDir()
	hPath := filepath.Join(dir, "pryon_stream")
	ePath := filepath.Join(dir, "vendorwake-exec")
	for _, p := range []string{hPath, ePath} {
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldHelper, oldExec, oldBoard, oldStore := helperPath, execPath, currentBoard, storeDir
	t.Cleanup(func() {
		helperPath, execPath, currentBoard, storeDir = oldHelper, oldExec, oldBoard, oldStore
	})
	helperPath, execPath = hPath, ePath
	currentBoard = func() string { return "biscuit" }
	real := filepath.Join(dir, "store", "techo5")

	storeDir = real
	if Offerable() {
		t.Error("offered with no store directory at all")
	}
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if Offerable() {
		t.Error("offered with a store directory but no .techo5-store marker (store not mounted)")
	}
	if err := os.Mkdir(filepath.Join(real, ".techo5-store"), 0o755); err != nil {
		t.Fatal(err)
	}
	if Offerable() {
		t.Error("offered with a directory where the marker should be")
	}
	if err := os.Remove(filepath.Join(real, ".techo5-store")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "marker"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "marker"), filepath.Join(real, ".techo5-store")); err != nil {
		t.Fatal(err)
	}
	if Offerable() {
		t.Error("offered with the marker a symlink")
	}
	if err := os.Remove(filepath.Join(real, ".techo5-store")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !Offerable() {
		t.Error("not offered with the store and its marker there")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	storeDir = link
	if Offerable() {
		t.Error("offered with the store directory a symlink")
	}
}

// Job folders a crashed run left under the staging root are removed once the
// job lock is held; nothing else there is touched, and a symlink is removed
// neither as a folder nor through.
func TestStaleStagingIsSweptUnderTheLock(t *testing.T) {
	root := withTempStagingRoot(t)
	if err := os.MkdirAll(filepath.Join(root, "job-111", "system", "lib"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "job-111", "system", "lib", "libpryon.so"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "job-222"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "keep-me"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "precious"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "job-link")); err != nil {
		t.Fatal(err)
	}
	// A job that fails at once, after taking the lock, still sweeps.
	if _, err := Run(context.Background(), nil, "biscuit", t.TempDir(), nil); err == nil {
		t.Fatal("a nil job ran")
	}
	for _, gone := range []string{"job-111", "job-222"} {
		if _, err := os.Lstat(filepath.Join(root, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left behind (%v)", gone, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "keep-me")); err != nil {
		t.Errorf("a folder not named job-* was removed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "job-link")); err != nil {
		t.Errorf("a symlink was removed as a job folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "precious")); err != nil {
		t.Errorf("the sweep followed a symlink: %v", err)
	}

	// Held by another job, the lock stops the sweep: that job's folder is live.
	if err := os.Mkdir(filepath.Join(root, "job-live"), 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := acquireJobLock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), nil, "biscuit", t.TempDir(), nil); !errors.Is(err, ErrBusy) {
		t.Errorf("Run with the lock held = %v, want ErrBusy", err)
	}
	unlock()
	if _, err := os.Lstat(filepath.Join(root, "job-live")); err != nil {
		t.Errorf("a live job's folder was removed while its lock was held: %v", err)
	}
}

func TestRunAdoptSuccess(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	storeDir := t.TempDir()

	img := buildValidSystemTar(t, "cronos", "7500123", "PS7500/123", "de-DE")
	ctx := context.Background()
	job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))

	var stages []string
	var messages []string
	res, err := RunWithHooks(ctx, job, "cronos", storeDir, []string{"de-DE"}, Hooks{
		OnProgress: func(p rangefeed.Progress) {
			stages = append(stages, p.Stage)
			messages = append(messages, p.Message)
		},
	})
	if err != nil {
		t.Fatalf("RunWithHooks: %v", err)
	}
	assertStagingEmpty(t, stagingRoot)

	if !res.Found {
		t.Fatal("Result.Found = false, want true")
	}
	if res.BuildID != "PS7500/123" {
		t.Errorf("Result.BuildID = %q, want PS7500/123", res.BuildID)
	}
	if !slices.Contains(res.Locales, "en-US") || !slices.Contains(res.Locales, "de-DE") {
		t.Errorf("Result.Locales = %v, want en-US and de-DE", res.Locales)
	}
	if !vendorwake.Adopted(storeDir, "en-US") {
		t.Error("vendorwake.Adopted(storeDir, en-US) = false, want true")
	}
	if !vendorwake.Adopted(storeDir, "de-DE") {
		t.Error("vendorwake.Adopted(storeDir, de-DE) = false, want true")
	}

	for _, wantStage := range []string{StageChecking, StageReading, StageIdentified, StageCopying, StageVerifying, StageDone} {
		if !slices.Contains(stages, wantStage) {
			t.Errorf("progress stages %v missing %q", stages, wantStage)
		}
	}
	foundIdentified := false
	for _, m := range messages {
		if strings.Contains(m, "cronos") && strings.Contains(m, "7500123") {
			foundIdentified = true
			break
		}
	}
	if !foundIdentified {
		t.Errorf("progress messages %v missing identified board/build", messages)
	}
}

func TestRunWrongBoard(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	storeDir := t.TempDir()

	img := buildValidSystemTar(t, "athena", "7500100", "PS7500/100")
	ctx := context.Background()
	job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))

	_, err := Run(ctx, job, "cronos", storeDir, nil)
	assertStagingEmpty(t, stagingRoot)
	if !errors.Is(err, extract.ErrWrongBoard) {
		t.Fatalf("err = %v, want extract.ErrWrongBoard", err)
	}
	kind, got, want := ClassifyError(err)
	if kind != ErrKindWrongBoard || got != "athena" || want != "cronos" {
		t.Fatalf("ClassifyError = (%q, %q, %q), want (%q, %q, %q)", kind, got, want, ErrKindWrongBoard, "athena", "cronos")
	}
	if vendorwake.Adopted(storeDir, "en-US") {
		t.Error("store should remain empty on wrong board")
	}
}

// buildUpdateZip is a full, file-based update zip: the metadata names preDevice as the
// update's target and the system tree is buildValidSystemTar's for device.
func buildUpdateZip(t *testing.T, preDevice, device string) []byte {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(buildValidSystemTar(t, device, "7500100", "PS7500/100")))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip Create %q: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip Write %q: %v", name, err)
		}
	}
	add("META-INF/com/android/metadata", []byte("ota-type=FILE\npre-device="+preDevice+"\n"))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar Next: %v", err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("tar Read: %v", err)
		}
		add(hdr.Name, data)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close: %v", err)
	}
	return buf.Bytes()
}

// An update file whose own metadata targets another model is refused even when its
// build.prop names this one, and the refusal names the model the update is for.
func TestRunWrongBoardUpdateTarget(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	storeDir := t.TempDir()

	img := buildUpdateZip(t, "athena", "cronos")
	ctx := context.Background()
	job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))

	_, err := Run(ctx, job, "cronos", storeDir, nil)
	assertStagingEmpty(t, stagingRoot)
	if !errors.Is(err, extract.ErrWrongBoard) {
		t.Fatalf("err = %v, want extract.ErrWrongBoard", err)
	}
	kind, got, want := ClassifyError(err)
	if kind != ErrKindWrongBoard || got != "athena" || want != "cronos" {
		t.Fatalf("ClassifyError = (%q, %q, %q), want (%q, %q, %q)", kind, got, want, ErrKindWrongBoard, "athena", "cronos")
	}
	if vendorwake.Adopted(storeDir, "en-US") {
		t.Error("store should remain empty on wrong board")
	}
}

// The same update file adopts on the model it is made for.
func TestRunUpdateZipForThisBoard(t *testing.T) {
	withTempStagingRoot(t)
	storeDir := t.TempDir()

	img := buildUpdateZip(t, "cronos", "cronos")
	ctx := context.Background()
	job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))

	if _, err := Run(ctx, job, "cronos", storeDir, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !vendorwake.Adopted(storeDir, "en-US") {
		t.Error("engine not adopted from an update file for this model")
	}
}

func TestRunIncremental(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	storeDir := t.TempDir()

	img := buildIncrementalZip(t, "cronos")
	ctx := context.Background()
	job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))

	_, err := Run(ctx, job, "cronos", storeDir, nil)
	assertStagingEmpty(t, stagingRoot)
	if !errors.Is(err, extract.ErrIncremental) {
		t.Fatalf("err = %v, want extract.ErrIncremental", err)
	}
	if kind, _, _ := ClassifyError(err); kind != ErrKindIncremental {
		t.Fatalf("ClassifyError = %q, want %q", kind, ErrKindIncremental)
	}
}

func TestRunNoEngine(t *testing.T) {
	t.Run("no pryon libraries staged", func(t *testing.T) {
		stagingRoot := withTempStagingRoot(t)
		storeDir := t.TempDir()

		img := buildTarImage(t, []tarEntry{
			{name: "system/build.prop", data: []byte("ro.product.device=cronos\nro.build.display.id=PS7000/1\n")},
			{name: "system/bin/linker", mode: 0o755, data: buildARM32ELF(nil)},
			{name: "system/lib/libc.so", data: buildARM32ELF(nil)},
		})
		ctx := context.Background()
		job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))

		_, err := Run(ctx, job, "cronos", storeDir, nil)
		assertStagingEmpty(t, stagingRoot)
		if !errors.Is(err, ErrNoEngine) {
			t.Fatalf("err = %v, want ErrNoEngine", err)
		}
		if kind, _, _ := ClassifyError(err); kind != ErrKindNoEngine {
			t.Fatalf("ClassifyError = %q, want %q", kind, ErrKindNoEngine)
		}
	})

	t.Run("adopt reports Found false when libpryon.so absent", func(t *testing.T) {
		stagingRoot := withTempStagingRoot(t)
		storeDir := t.TempDir()

		img := buildTarImage(t, []tarEntry{
			{name: "system/build.prop", data: []byte("ro.product.device=cronos\nro.build.display.id=PS7000/1\n")},
			{name: "system/bin/linker", mode: 0o755, data: buildARM32ELF(nil)},
			{name: "system/lib/libPryonDetector.so", data: buildARM32ELF(nil)},
			{name: "system/local/models/keyword/en-US/ALEXA/pryon.manifest", data: []byte("model\n")},
		})
		ctx := context.Background()
		job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))

		_, err := Run(ctx, job, "cronos", storeDir, nil)
		assertStagingEmpty(t, stagingRoot)
		if !errors.Is(err, ErrNoEngine) {
			t.Fatalf("err = %v, want ErrNoEngine", err)
		}
		if kind, _, _ := ClassifyError(err); kind != ErrKindNoEngine {
			t.Fatalf("ClassifyError = %q, want %q", kind, ErrKindNoEngine)
		}
	})
}

func TestRunCancelMidway(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	storeDir := t.TempDir()

	// Make the tar larger than one 4 KiB block so multiple range requests occur.
	img := buildTarImage(t, []tarEntry{
		{name: "system/build.prop", data: []byte("ro.product.device=cronos\nro.build.display.id=PS7000/1\n")},
		{name: "system/bin/linker", mode: 0o755, data: buildARM32ELF(nil)},
		{name: "system/lib/libpryon.so", data: buildARM32ELF(nil)},
		{name: "system/local/models/keyword/en-US/ALEXA/pryon.manifest", data: bytes.Repeat([]byte("M"), 32<<10)},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var calls int
	tr := &fakeTransport{
		data: img,
		onRequest: func(_ context.Context, _, _ int64) error {
			calls++
			if calls >= 2 {
				cancel()
				return context.Canceled
			}
			return nil
		},
	}
	src, err := rangefeed.NewSource(ctx, tr, int64(len(img)), rangefeed.Options{
		BlockSize:   4 << 10,
		MaxCoalesce: 4 << 10,
	})
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	job := &rangefeed.Job{
		Name:   "system.tar",
		Size:   int64(len(img)),
		Source: src,
	}

	_, err = Run(ctx, job, "cronos", storeDir, nil)
	assertStagingEmpty(t, stagingRoot)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if kind, _, _ := ClassifyError(err); kind != ErrKindCanceled {
		t.Fatalf("ClassifyError = %q, want %q", kind, ErrKindCanceled)
	}
	if vendorwake.Adopted(storeDir, "en-US") {
		t.Error("store should remain empty after cancel")
	}
}

func TestRunOneJobGuard(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	storeDir := t.TempDir()

	img := buildValidSystemTar(t, "cronos", "7500123", "PS7500/123")

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	tr1 := &fakeTransport{
		data: img,
		onRequest: func(ctx context.Context, _, _ int64) error {
			once.Do(func() { close(entered) })
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}

	ctx := context.Background()
	job1 := newTestJob(t, ctx, tr1, int64(len(img)))

	var wg sync.WaitGroup
	var err1 error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err1 = Run(ctx, job1, "cronos", storeDir, nil)
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first job did not reach transport")
	}

	job2 := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))
	_, err2 := Run(ctx, job2, "cronos", storeDir, nil)
	if !errors.Is(err2, ErrBusy) {
		close(release)
		wg.Wait()
		t.Fatalf("second concurrent Run err = %v, want ErrBusy", err2)
	}
	if kind, _, _ := ClassifyError(err2); kind != ErrKindBusy {
		t.Errorf("ClassifyError(ErrBusy) = %q, want %q", kind, ErrKindBusy)
	}

	close(release)
	wg.Wait()
	if err1 != nil {
		t.Fatalf("first job failed after release: %v", err1)
	}
	assertStagingEmpty(t, stagingRoot)
}

func TestRunCrossProcessLockBusy(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	storeDir := t.TempDir()
	img := buildValidSystemTar(t, "athena", "7500123", "PS7500/123")

	lockPath := stagingRoot + ".lock"
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open lock file: %v", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		t.Fatalf("acquire test flock: %v", err)
	}

	ctx := context.Background()
	job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))
	if _, err := Run(ctx, job, "athena", storeDir, nil); !errors.Is(err, ErrBusy) {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		t.Fatalf("Run while lock held by peer: got %v, want ErrBusy", err)
	}

	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()

	job2 := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))
	if _, err := Run(ctx, job2, "athena", storeDir, nil); err != nil {
		t.Fatalf("Run after lock released: %v", err)
	}
	assertStagingEmpty(t, stagingRoot)
}

// buildMinimalBlockOTAZip builds a valid single-group 4 KiB-block ext4 image
// containing build.prop, bin/linker, lib/libpryon.so, lib/libc.so, and en-US
// ALEXA models, wrapped in a block-based OTA zip (system.transfer.list + system.new.dat).
func buildMinimalBlockOTAZip(t *testing.T, device string) []byte {
	t.Helper()
	const (
		blkSize   = 4096
		inodeSize = 256
		numInodes = 32
		numBlocks = 32
	)
	raw := make([]byte, numBlocks*blkSize)

	// Superblock at offset 1024 (block 0).
	sb := raw[1024:2048]
	binary.LittleEndian.PutUint32(sb[0x00:0x04], numInodes)      // s_inodes_count
	binary.LittleEndian.PutUint32(sb[0x04:0x08], numBlocks)      // s_blocks_count_lo
	binary.LittleEndian.PutUint32(sb[0x14:0x18], 0)              // s_first_data_block
	binary.LittleEndian.PutUint32(sb[0x18:0x1C], 2)              // s_log_block_size (4 KiB)
	binary.LittleEndian.PutUint32(sb[0x20:0x24], numBlocks)      // s_blocks_per_group
	binary.LittleEndian.PutUint32(sb[0x28:0x2C], numInodes)      // s_inodes_per_group
	binary.LittleEndian.PutUint16(sb[0x38:0x3A], 0xEF53)         // s_magic
	binary.LittleEndian.PutUint32(sb[0x4C:0x50], 1)              // s_rev_level (dynamic)
	binary.LittleEndian.PutUint16(sb[0x58:0x5A], inodeSize)      // s_inode_size
	binary.LittleEndian.PutUint32(sb[0x60:0x64], 0x02|0x40|0x80) // filetype|extents|64bit
	binary.LittleEndian.PutUint16(sb[0xFE:0x100], 64)            // s_desc_size

	// Group 0 descriptor in block 1 -> inode table at block 2 (2 blocks for 32*256 bytes).
	binary.LittleEndian.PutUint32(raw[blkSize+0x08:blkSize+0x0C], 2)

	writeExtent := func(blk uint64) []byte {
		var ib [60]byte
		binary.LittleEndian.PutUint16(ib[0:2], 0xF30A) // eh_magic
		binary.LittleEndian.PutUint16(ib[2:4], 1)      // eh_entries
		binary.LittleEndian.PutUint16(ib[4:6], 4)      // eh_max
		binary.LittleEndian.PutUint16(ib[6:8], 0)      // eh_depth
		binary.LittleEndian.PutUint32(ib[12:16], 0)    // ee_block
		binary.LittleEndian.PutUint16(ib[16:18], 1)    // ee_len
		binary.LittleEndian.PutUint16(ib[18:20], uint16(blk>>32))
		binary.LittleEndian.PutUint32(ib[20:24], uint32(blk))
		return ib[:]
	}
	writeInode := func(ino uint32, mode uint16, size uint64, blk uint64) {
		off := 2*blkSize + uint64(ino-1)*inodeSize
		p := raw[off : off+128]
		binary.LittleEndian.PutUint16(p[0x00:0x02], mode)
		binary.LittleEndian.PutUint32(p[0x04:0x08], uint32(size))
		binary.LittleEndian.PutUint16(p[0x1A:0x1C], 1)
		binary.LittleEndian.PutUint32(p[0x1C:0x20], 8)
		binary.LittleEndian.PutUint32(p[0x20:0x24], 0x80000) // EXT4_EXTENTS_FL
		copy(p[0x28:0x64], writeExtent(blk))
		binary.LittleEndian.PutUint32(p[0x6C:0x70], uint32(size>>32))
	}
	type dirEnt struct {
		ino  uint32
		name string
		ft   byte
	}
	writeDir := func(ino, parentIno uint32, blk uint64, extra []dirEnt) {
		writeInode(ino, 0x4000|0o755, blkSize, blk)
		ents := append([]dirEnt{{ino, ".", 2}, {parentIno, "..", 2}}, extra...)
		b := raw[blk*blkSize : (blk+1)*blkSize]
		var off uint32
		for i, e := range ents {
			rl := uint32((8 + len(e.name) + 3) &^ 3)
			if i == len(ents)-1 {
				rl = blkSize - off
			}
			binary.LittleEndian.PutUint32(b[off:off+4], e.ino)
			binary.LittleEndian.PutUint16(b[off+4:off+6], uint16(rl))
			b[off+6] = byte(len(e.name))
			b[off+7] = e.ft
			copy(b[off+8:], e.name)
			off += rl
		}
	}
	writeFile := func(ino uint32, blk uint64, data []byte) {
		copy(raw[blk*blkSize:], data)
		writeInode(ino, 0x8000|0o644, uint64(len(data)), blk)
	}

	// Directories: root(2), bin(11), lib(12), local(13), models(14), keyword(15), en-US(16), ALEXA(17).
	writeDir(2, 2, 4, []dirEnt{
		{18, "build.prop", 1},
		{11, "bin", 2},
		{12, "lib", 2},
		{13, "local", 2},
	})
	writeDir(11, 2, 5, []dirEnt{{19, "linker", 1}})
	writeDir(12, 2, 6, []dirEnt{{20, "libpryon.so", 1}, {21, "libc.so", 1}})
	writeDir(13, 2, 7, []dirEnt{{14, "models", 2}})
	writeDir(14, 13, 8, []dirEnt{{15, "keyword", 2}})
	writeDir(15, 14, 9, []dirEnt{{16, "en-US", 2}})
	writeDir(16, 15, 10, []dirEnt{{17, "ALEXA", 2}})
	writeDir(17, 16, 11, []dirEnt{{22, "pryon.manifest", 1}})

	// Regular files in blocks 12..16.
	writeFile(18, 12, []byte("ro.product.device="+device+"\nro.build.version.incremental=7500123\nro.build.display.id=PS7500/123\n"))
	writeFile(19, 13, buildARM32ELF(nil))
	writeFile(20, 14, buildARM32ELF([]string{"libc.so"}))
	writeFile(21, 15, buildARM32ELF(nil))
	writeFile(22, 16, []byte("model=alexa-en-US\n"))

	tl := fmt.Sprintf("4\n%d\n0\n0\nnew 2,0,%d\n", numBlocks, numBlocks)
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{"META-INF/com/android/metadata", []byte("ota-type=BLOCK\npre-device=" + device + "\n")},
		{"system.transfer.list", []byte(tl)},
		{"system.new.dat", raw},
		{"system.patch.dat", nil},
	} {
		hdr := &zip.FileHeader{Name: entry.name, Method: zip.Store}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip CreateHeader %q: %v", entry.name, err)
		}
		if _, err := w.Write(entry.data); err != nil {
			t.Fatalf("zip Write %q: %v", entry.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close: %v", err)
	}
	return zbuf.Bytes()
}

func TestRunBlockOTAFetchCap(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)

	// Non-block-OTA source keeps the default 5x fetch cap.
	tarImg := buildValidSystemTar(t, "cronos", "7500123", "PS7500/123")
	ctx := context.Background()
	tarJob := newTestJob(t, ctx, &fakeTransport{data: tarImg}, int64(len(tarImg)))
	if _, err := Run(ctx, tarJob, "cronos", t.TempDir(), nil); err != nil {
		t.Fatalf("Run tar: %v", err)
	}
	if got, want := tarJob.Source.MaxFetchBytes(), int64(len(tarImg))*rangefeed.DefaultFetchMultiple; got != want {
		t.Fatalf("tar MaxFetchBytes = %d, want %d (default %dx)", got, want, rangefeed.DefaultFetchMultiple)
	}

	// Sequential block OTA raises the fetch cap to (BlockOTAMaxPasses + 1) * size.
	otaImg := buildMinimalBlockOTAZip(t, "checkers")
	otaJob := newTestJob(t, ctx, &fakeTransport{data: otaImg}, int64(len(otaImg)))
	storeDir := t.TempDir()
	res, err := Run(ctx, otaJob, "checkers", storeDir, nil)
	if err != nil {
		t.Fatalf("Run block OTA: %v", err)
	}
	assertStagingEmpty(t, stagingRoot)
	if !res.Found || !vendorwake.Adopted(storeDir, "en-US") {
		t.Fatalf("expected adopted block OTA, got %+v", res)
	}
	wantCap := int64(len(otaImg)) * int64(extract.BlockOTAMaxPasses+1)
	if got := otaJob.Source.MaxFetchBytes(); got != wantCap {
		t.Fatalf("block OTA MaxFetchBytes = %d, want %d (%dx)", got, wantCap, extract.BlockOTAMaxPasses+1)
	}
}

func TestBudgetForRAMAndCheckResources(t *testing.T) {
	small := BudgetForRAM(512<<20, 300<<20)
	if small.CacheBytes != 16<<20 || small.MaxOutstanding != 4 || small.MaxRangeRequestBytes != 1<<20 || small.ChildMemoryBytes != 192<<20 {
		t.Fatalf("512 MiB budget = %+v, want cache=16MiB out=4 req=1MiB child=192MiB", small)
	}
	// MinFreeBytes must account for tmpfs staging (80 MiB) + cache (16 MiB) +
	// child memory cap (192 MiB) + headroom (64 MiB) = 352 MiB.
	if want := int64(80<<20) + 16<<20 + 192<<20 + 64<<20; small.MinFreeBytes != want {
		t.Fatalf("512 MiB MinFreeBytes = %d, want %d", small.MinFreeBytes, want)
	}
	if want := int64(80<<20) + 64<<20; small.MinStagingFreeBytes != want {
		t.Fatalf("512 MiB MinStagingFreeBytes = %d, want %d", small.MinStagingFreeBytes, want)
	}

	// Unknown / failed /proc/meminfo read (totalBytes == 0) must default to the
	// conservative small-RAM budget, never the large-RAM budget.
	unknown := BudgetForRAM(0, 0)
	if unknown != small {
		t.Fatalf("BudgetForRAM(0, 0) = %+v, want conservative small budget %+v", unknown, small)
	}

	med := BudgetForRAM(1<<30, 700<<20)
	if med.CacheBytes != 32<<20 || med.MaxOutstanding != 8 || med.MaxRangeRequestBytes != 4<<20 || med.ChildMemoryBytes != 512<<20 {
		t.Fatalf("1 GiB budget = %+v, want cache=32MiB out=8 req=4MiB child=512MiB", med)
	}
	if want := int64(80<<20) + 32<<20 + 512<<20 + 64<<20; med.MinFreeBytes != want {
		t.Fatalf("1 GiB MinFreeBytes = %d, want %d", med.MinFreeBytes, want)
	}

	big := BudgetForRAM(4<<30, 2<<30)
	if big.CacheBytes != 64<<20 || big.MaxOutstanding != 8 || big.MaxRangeRequestBytes != 4<<20 || big.ChildMemoryBytes != 512<<20 {
		t.Fatalf("4 GiB budget = %+v, want cache=64MiB out=8 req=4MiB child=512MiB", big)
	}

	oldMem := readMemInfo
	oldFS := statfsFreeFunc
	t.Cleanup(func() {
		readMemInfo = oldMem
		statfsFreeFunc = oldFS
	})

	// SourceOptions on a 512 MiB device must cap MaxCoalesce to 1 MiB.
	readMemInfo = func() (uint64, uint64, bool) { return 512 << 20, 380 << 20, true }
	if opts := SourceOptions(); opts.CacheBytes != 16<<20 || opts.MaxCoalesce != 1<<20 {
		t.Fatalf("512 MiB SourceOptions = %+v, want CacheBytes=16MiB MaxCoalesce=1MiB", opts)
	}

	// Refuse when MemAvailable (300 MiB) is below 352 MiB (even if /run has 256 MiB free).
	readMemInfo = func() (uint64, uint64, bool) { return 512 << 20, 300 << 20, true }
	statfsFreeFunc = func(p string) (string, uint64, error) { return "/run", 256 << 20, nil }
	if err := CheckResources("/run/techo5/vw-stage", small); !errors.Is(err, ErrLowResources) {
		t.Fatalf("300 MiB MemAvailable on 512 MiB Dot: got %v, want ErrLowResources", err)
	} else if kind, _, _ := ClassifyError(err); kind != ErrKindLowResources {
		t.Fatalf("ClassifyError(ErrLowResources) = %q, want %q", kind, ErrKindLowResources)
	}

	// Refuse when /proc/meminfo cannot be read (fail closed).
	readMemInfo = func() (uint64, uint64, bool) { return 0, 0, false }
	if err := CheckResources("/run/techo5/vw-stage", small); !errors.Is(err, ErrLowResources) {
		t.Fatalf("unreadable /proc/meminfo: got %v, want ErrLowResources", err)
	}

	// Refuse negative budgets instead of wrapping uint64 conversions.
	readMemInfo = func() (uint64, uint64, bool) { return 512 << 20, 400 << 20, true }
	badBudget := small
	badBudget.MinFreeBytes = -1
	if err := CheckResources("/run/techo5/vw-stage", badBudget); !errors.Is(err, ErrLowResources) {
		t.Fatalf("negative MinFreeBytes: got %v, want ErrLowResources", err)
	}

	// Refuse when /run free space is under MinStagingFreeBytes (144 MiB).
	readMemInfo = func() (uint64, uint64, bool) { return 512 << 20, 380 << 20, true }
	statfsFreeFunc = func(p string) (string, uint64, error) { return "/run", 100 << 20, nil }
	if err := CheckResources("/run/techo5/vw-stage", small); !errors.Is(err, ErrLowResources) {
		t.Fatalf("low /run free space: got %v, want ErrLowResources", err)
	}

	// Succeed on a 512 MiB Dot when MemAvailable >= 352 MiB and /run tmpfs >= 144 MiB
	// (256 MiB /run tmpfs does not need to exceed total MemAvailable threshold).
	statfsFreeFunc = func(p string) (string, uint64, error) { return "/run", 160 << 20, nil }
	if err := CheckResources("/run/techo5/vw-stage", small); err != nil {
		t.Fatalf("sufficient resources rejected: %v", err)
	}

	// Run refuses before staging when resources are too low.
	stagingRoot := withTempStagingRoot(t)
	statfsFreeFunc = func(p string) (string, uint64, error) { return stagingRoot, 32 << 20, nil }
	img := buildValidSystemTar(t, "biscuit", "7500123", "PS7500/123")
	job := newTestJob(t, context.Background(), &fakeTransport{data: img}, int64(len(img)))
	if _, err := Run(context.Background(), job, "biscuit", t.TempDir(), nil); !errors.Is(err, ErrLowResources) {
		t.Fatalf("Run with low free space: got %v, want ErrLowResources", err)
	}
	assertStagingEmpty(t, stagingRoot)
}

func TestWaitProcessBoundedAndExitGrace(t *testing.T) {
	if extractExitGrace != 10*time.Second {
		t.Fatalf("extractExitGrace = %v, want 10s", extractExitGrace)
	}

	// Simulate an unkillable (D-state) child whose Wait never returns.
	never := make(chan struct{})
	defer close(never)

	var killed bool
	start := time.Now()
	err := waitProcessBounded(
		func() error {
			<-never
			return nil
		},
		func() { killed = true },
		30*time.Millisecond,
	)
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "did not exit after kill") {
		t.Fatalf("waitProcessBounded hung child: got %v, want 'did not exit after kill'", err)
	}
	if !killed {
		t.Fatal("expected onTimeout kill callback to run")
	}
	if elapsed > time.Second {
		t.Fatalf("waitProcessBounded took %v, expected bounded return", elapsed)
	}
}

func TestMaxTotalServedBytesAndTextSanitization(t *testing.T) {
	// Images where totalSize*(BlockOTAMaxPasses+1) <= 1 GiB (<= ~93 MiB) keep
	// the 1 GiB floor; mid-size images scale with BlockOTAMaxPasses+1 (11x);
	// larger images (>= ~1.45 GiB) are capped at maxTotalServedCeiling (16 GiB).
	if got := maxTotalServedBytes(0); got != extractproto.DefaultMaxTotalServedBytes {
		t.Fatalf("maxTotalServedBytes(0) = %d, want %d", got, extractproto.DefaultMaxTotalServedBytes)
	}
	if got := maxTotalServedBytes(64 << 20); got != extractproto.DefaultMaxTotalServedBytes {
		t.Fatalf("maxTotalServedBytes(64 MiB) = %d, want %d", got, extractproto.DefaultMaxTotalServedBytes)
	}
	want512 := int64(512<<20) * int64(extract.BlockOTAMaxPasses+1)
	if got := maxTotalServedBytes(512 << 20); got != want512 {
		t.Fatalf("maxTotalServedBytes(512 MiB) = %d, want %d", got, want512)
	}
	if got := maxTotalServedBytes(2 << 30); got != maxTotalServedCeiling {
		t.Fatalf("maxTotalServedBytes(2 GiB) = %d, want ceiling %d", got, maxTotalServedCeiling)
	}
	if got := maxTotalServedBytes(10 << 30); got != maxTotalServedCeiling {
		t.Fatalf("maxTotalServedBytes(10 GiB) = %d, want ceiling %d", got, maxTotalServedCeiling)
	}

	// Child End.ErrMsg, stderr tail, and labels must strip ANSI CSI/OSC, C1
	// controls (0x9b), and Unicode bidi overrides (U+202E).
	dirty := "\x1b[31mred\x1b]0;title\x07-\u009b2J-\u202erev\r\n"
	mapped := mapExtractEndError(extractproto.End{
		ErrKind: extractproto.ErrKindFormat,
		ErrMsg:  dirty,
	}, "athena")
	if strings.ContainsAny(mapped.Error(), "\x1b\x07\r\n\u009b\u202e") {
		t.Fatalf("mapExtractEndError leaked control/bidi chars: %q", mapped.Error())
	}
	if !strings.Contains(mapped.Error(), "red-2J-rev") {
		t.Fatalf("mapExtractEndError unexpected text: %q", mapped.Error())
	}

	formatted := formatExtractorErr("extract", errors.New("boom"), nil, dirty)
	if strings.ContainsAny(formatted.Error(), "\x1b\x07\r\n\u009b\u202e") {
		t.Fatalf("formatExtractorErr leaked control/bidi chars: %q", formatted.Error())
	}

	if got := sanitizeLabel(dirty); strings.ContainsAny(got, "\x1b\x07\r\n\u009b\u202e") || got != "red-2J-rev" {
		t.Fatalf("sanitizeLabel(%q) = %q, want %q", dirty, got, "red-2J-rev")
	}
}

func TestRunSubprocessCancelsBothSidesPromptly(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	img := buildValidSystemTar(t, "athena", "7500123", "PS7500/123")

	// When ServeRanges encounters a transport timeout, the extractor child and
	// ReceiveAndStage must terminate promptly without deadlocking.
	trTimeout := &fakeTransport{
		data: img,
		onRequest: func(ctx context.Context, off, n int64) error {
			return rangefeed.ErrTimeout
		},
	}
	ctx := context.Background()
	jobTimeout := newTestJob(t, ctx, trTimeout, int64(len(img)))
	start := time.Now()
	_, err := Run(ctx, jobTimeout, "athena", t.TempDir(), nil)
	if !errors.Is(err, rangefeed.ErrTimeout) {
		t.Fatalf("transport timeout: got %v, want ErrTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("transport timeout took %v, expected prompt cancellation", elapsed)
	}
	assertStagingEmpty(t, stagingRoot)

	// When ReceiveAndStage rejects a wrong board while a transport read is
	// in progress or ctx cancels while transport is blocked, Run exits promptly.
	started := make(chan struct{})
	trBlock := &fakeTransport{
		data: img,
		onRequest: func(reqCtx context.Context, off, n int64) error {
			select {
			case <-started:
			default:
				close(started)
			}
			<-reqCtx.Done()
			return reqCtx.Err()
		},
	}
	runCtx, runCancel := context.WithCancel(context.Background())
	jobBlock := newTestJob(t, context.Background(), trBlock, int64(len(img)))
	errCh := make(chan error, 1)
	go func() {
		_, rerr := Run(runCtx, jobBlock, "athena", t.TempDir(), nil)
		errCh <- rerr
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		runCancel()
		t.Fatal("extractor did not reach transport")
	}
	runCancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled Run: got %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run hung after context cancellation while transport was blocked")
	}
	assertStagingEmpty(t, stagingRoot)
}
