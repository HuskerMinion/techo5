//go:build linux

package upload

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

const (
	testHelperExtractArg = "--test-helper-extract"
	testHelperHostileArg = "--test-helper-hostile"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case testHelperExtractArg:
			if err := runTestHelperExtract(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "test-helper-extract: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		case testHelperHostileArg:
			if err := runTestHelperHostile(); err != nil {
				fmt.Fprintf(os.Stderr, "test-helper-hostile: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

type testRawFDReader struct {
	fd int
}

func (r testRawFDReader) Read(p []byte) (int, error) {
	for {
		n, err := unix.Read(r.fd, p)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 && len(p) > 0 {
			return 0, io.EOF
		}
		return n, nil
	}
}

func runTestHelperExtract(args []string) error {
	fs := flag.NewFlagSet("test-helper-extract", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	testUnpriv := fs.Bool("test-unprivileged", false, "skip root confinement steps when not root")
	if err := fs.Parse(args); err != nil {
		return err
	}

	initMsg, err := extractproto.ReadInit(testRawFDReader{fd: sandbox.ExtractRangeFD})
	if err != nil {
		return fmt.Errorf("read init: %w", err)
	}

	rootDir := initMsg.RootDir
	if rootDir == "" {
		rootDir = sandbox.DefaultExtractRootDir
	}
	uid := initMsg.UID
	if uid == 0 {
		uid = sandbox.ExtractUID
	}
	gid := initMsg.GID
	if gid == 0 {
		gid = sandbox.ExtractGID
	}
	memLimit := uint64(initMsg.MemoryLimitBytes)
	if memLimit == 0 {
		memLimit = sandbox.ExtractMemoryLimitBytes
	}

	if err := sandbox.ConfineExtract(sandbox.ExtractSandboxConfig{
		RootDir:          rootDir,
		UID:              uid,
		GID:              gid,
		ParentPID:        initMsg.ParentPID,
		MemoryLimitBytes: memLimit,
		TestUnprivileged: *testUnpriv,
	}); err != nil {
		return fmt.Errorf("confinement failed: %w", err)
	}

	rangeFile := os.NewFile(uintptr(sandbox.ExtractRangeFD), "extract-range")
	if rangeFile == nil {
		return errors.New("missing range fd 3")
	}
	defer rangeFile.Close()

	outFile := os.NewFile(uintptr(sandbox.ExtractOutFD), "extract-out")
	if outFile == nil {
		return errors.New("missing output fd 4")
	}
	defer outFile.Close()

	sw := extractproto.NewStreamWriter(outFile)
	client := extractproto.NewReadAheadReaderAt(extractproto.NewRangeClient(rangeFile, initMsg.FileSize), initMsg.FileSize)

	fsys, info, err := extract.OpenSystemWords(client, initMsg.FileSize, extract.DefaultLimits(), nil, initMsg.Words)
	if err != nil {
		return sw.WriteEnd(extractproto.End{
			ErrKind: testClassifyErr(err, false),
			ErrMsg:  err.Error(),
		})
	}

	if err := sw.WriteHeader(extractproto.Header{
		Kind:        string(info.Kind),
		Device:      info.Device,
		OTADevice:   info.OTADevice,
		Build:       info.Build,
		DisplayID:   info.DisplayID,
		Fingerprint: info.Fingerprint,
		SystemRoot:  info.SystemRoot,
		Incremental: info.Incremental,
	}); err != nil {
		return err
	}

	if err := extract.CheckBoard(info, initMsg.Board); err != nil {
		return sw.WriteEnd(extractproto.End{
			ErrKind:   testClassifyErr(err, false),
			ErrMsg:    err.Error(),
			GotBoard:  mismatchedDevice(err, info),
			WantBoard: initMsg.Board,
		})
	}

	staged, err := extract.StageStreamWords(fsys, sw, initMsg.Locales, initMsg.Words, extract.DefaultStageLimits())
	if err != nil {
		return sw.WriteEnd(extractproto.End{
			ErrKind: testClassifyErr(err, true),
			ErrMsg:  err.Error(),
		})
	}

	return sw.WriteEnd(extractproto.End{
		ErrKind:    extractproto.ErrKindOK,
		Files:      staged.Files,
		Libs:       staged.Libs,
		ModelFiles: staged.ModelFiles,
		Bytes:      staged.Bytes,
		Locales:    staged.Locales,
		Words:      staged.Words,
		FoundWords: staged.FoundWords,
	})
}

func runTestHelperHostile() error {
	if _, err := extractproto.ReadInit(testRawFDReader{fd: sandbox.ExtractRangeFD}); err != nil {
		return err
	}
	outFile := os.NewFile(uintptr(sandbox.ExtractOutFD), "extract-out")
	if outFile == nil {
		return errors.New("missing output fd 4")
	}
	defer outFile.Close()

	sw := extractproto.NewStreamWriter(outFile)
	if err := sw.WriteHeader(extractproto.Header{
		Kind:   string(extract.SourceTWRPTar),
		Device: "cronos",
		Build:  "7500123",
	}); err != nil {
		return err
	}

	// Bypass StreamWriter validation and send a raw traversal entry frame.
	rawMeta, err := json.Marshal(extractproto.EntryMeta{
		Path: "../escape.so",
		Mode: extractproto.ModeFile,
		Size: 4,
	})
	if err != nil {
		return err
	}
	hdr := [5]byte{
		2, // recEntry
		byte(len(rawMeta) >> 24),
		byte(len(rawMeta) >> 16),
		byte(len(rawMeta) >> 8),
		byte(len(rawMeta)),
	}
	if _, err := outFile.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := outFile.Write(rawMeta); err != nil {
		return err
	}
	_, _ = outFile.Write([]byte("evil"))
	return nil
}

func testClassifyErr(err error, staging bool) extractproto.ErrKind {
	switch {
	case errors.Is(err, extract.ErrWrongBoard):
		return extractproto.ErrKindWrongBoard
	case errors.Is(err, extract.ErrIncremental):
		return extractproto.ErrKindIncremental
	case errors.Is(err, extract.ErrUnsupported) && strings.Contains(strings.ToLower(err.Error()), "encrypted"):
		return extractproto.ErrKindEncrypted
	case errors.Is(err, extract.ErrNotFound):
		if staging {
			return extractproto.ErrKindNoEngine
		}
		return extractproto.ErrKindNotFound
	case errors.Is(err, extract.ErrLimit), errors.Is(err, extractproto.ErrLimit):
		return extractproto.ErrKindLimit
	case errors.Is(err, extract.ErrUnsupported):
		return extractproto.ErrKindUnsupported
	case errors.Is(err, extract.ErrFormat):
		return extractproto.ErrKindFormat
	case errors.Is(err, context.Canceled):
		return extractproto.ErrKindCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return extractproto.ErrKindTimeout
	default:
		return extractproto.ErrKindInternal
	}
}

func setupTestExtractor(t *testing.T) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	rootDir := filepath.Join(t.TempDir(), "vw-extract-root")
	args := []string{testHelperExtractArg}
	if os.Geteuid() != 0 {
		args = append(args, "--test-unprivileged")
	} else if err := sandbox.PrepareExtractRoot(rootDir); err != nil {
		t.Fatalf("PrepareExtractRoot: %v", err)
	}

	oldOverride := extractStartConfigOverride
	oldRoot := ExtractRootDir
	oldInProc := testInProcessExtract
	ExtractRootDir = rootDir
	testInProcessExtract = false
	extractStartConfigOverride = func() sandbox.ExtractStartConfig {
		return sandbox.ExtractStartConfig{
			ExecPath:       exe,
			Args:           args,
			TestSkipVerify: true,
		}
	}
	t.Cleanup(func() {
		extractStartConfigOverride = oldOverride
		ExtractRootDir = oldRoot
		testInProcessExtract = oldInProc
	})
}

func TestRunInProcessFallbackHook(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	storeDir := newTestStore(t)

	old := testInProcessExtract
	testInProcessExtract = true
	t.Cleanup(func() { testInProcessExtract = old })

	img := buildValidSystemTar(t, "cronos", "7500123", "PS7500/123")
	ctx := context.Background()
	job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))

	res, err := Run(ctx, job, "cronos", storeDir, nil)
	if err != nil {
		t.Fatalf("Run (in-process hook): %v", err)
	}
	assertStagingEmpty(t, stagingRoot)
	if !res.Found || !vendorwake.Adopted(storeDir, "en-US") {
		t.Fatalf("expected adoption via test-only in-process hook, got %+v", res)
	}
}

func TestRunProductionConfinementFailClosed(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	storeDir := newTestStore(t)

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	// Non-empty chroot dir guarantees ConfineExtract fails in production mode
	// even if tests are executed as root, and omitting --test-unprivileged
	// also causes non-root confinement to fail immediately.
	badRoot := filepath.Join(t.TempDir(), "nonempty-root")
	if err := os.MkdirAll(badRoot, 0o755); err != nil {
		t.Fatalf("mkdir badRoot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(badRoot, "stale"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write stale file: %v", err)
	}

	ExtractRootDir = badRoot
	extractStartConfigOverride = func() sandbox.ExtractStartConfig {
		return sandbox.ExtractStartConfig{
			ExecPath:       exe,
			Args:           []string{testHelperExtractArg}, // production confinement mode
			TestSkipVerify: true,
		}
	}

	img := buildValidSystemTar(t, "cronos", "7500123", "PS7500/123")
	var rangeCalls atomic.Int32
	tr := &fakeTransport{
		data: img,
		onRequest: func(_ context.Context, _, _ int64) error {
			rangeCalls.Add(1)
			return nil
		},
	}
	ctx := context.Background()
	job := newTestJob(t, ctx, tr, int64(len(img)))

	_, err = Run(ctx, job, "cronos", storeDir, nil)
	if err == nil {
		t.Fatal("Run succeeded despite failed confinement; expected fail-closed error")
	}
	if got := rangeCalls.Load(); got != 0 {
		t.Fatalf("child issued %d range requests despite failed confinement, want 0", got)
	}
	assertStagingEmpty(t, stagingRoot)
	if vendorwake.Adopted(storeDir, "en-US") {
		t.Fatal("store should remain empty when confinement fails")
	}
}

func TestRunRejectsHostileChildStream(t *testing.T) {
	stagingRoot := withTempStagingRoot(t)
	storeDir := newTestStore(t)

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	extractStartConfigOverride = func() sandbox.ExtractStartConfig {
		return sandbox.ExtractStartConfig{
			ExecPath:       exe,
			Args:           []string{testHelperHostileArg},
			TestSkipVerify: true,
		}
	}

	img := buildValidSystemTar(t, "cronos", "7500123", "PS7500/123")
	ctx := context.Background()
	job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))

	_, err = Run(ctx, job, "cronos", storeDir, nil)
	if err == nil {
		t.Fatal("Run accepted hostile path-traversal stream from child")
	}
	assertStagingEmpty(t, stagingRoot)
	if _, statErr := os.Lstat(filepath.Join(stagingRoot, "escape.so")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("escape.so exists outside staging dir (err=%v)", statErr)
	}
	if vendorwake.Adopted(storeDir, "en-US") {
		t.Fatal("store should remain empty after hostile child stream")
	}
}
