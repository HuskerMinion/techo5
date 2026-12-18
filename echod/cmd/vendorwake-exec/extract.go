package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

// extractKeepaliveInterval controls how often the extractor child emits
// keepalive records on fd 4 while OpenSystem or StageStream is running.
// Overridden in tests with short idle timeouts.
var extractKeepaliveInterval = extractproto.StreamKeepaliveInterval

func runExtract(args []string) error {
	fs := flag.NewFlagSet("extract", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	testUnpriv := fs.Bool("test-unprivileged", false, "test-only: skip root confinement steps when not running as root")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}

	// Read the trusted Init frame using raw fd 3 I/O before confinement so fd 3
	// stays blocking and outside Go's netpoller prior to closeOtherFDs.
	initMsg, err := extractproto.ReadInit(rawFDReader{fd: sandbox.ExtractRangeFD})
	if err != nil {
		return fmt.Errorf("read init frame: %w", err)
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

	sbCfg := sandbox.ExtractSandboxConfig{
		RootDir:          rootDir,
		UID:              uid,
		GID:              gid,
		ParentPID:        initMsg.ParentPID,
		MemoryLimitBytes: memLimit,
		Trace:            initMsg.Trace,
		TestUnprivileged: *testUnpriv,
	}

	// Fail closed: refuse to parse any untrusted bytes if confinement fails.
	if err := sandbox.ConfineExtract(sbCfg); err != nil {
		return fmt.Errorf("confinement failed: %w", err)
	}

	rangeFile := os.NewFile(uintptr(sandbox.ExtractRangeFD), "extract-range")
	if rangeFile == nil {
		return errors.New("missing range channel on fd 3")
	}
	defer rangeFile.Close()

	outFile := os.NewFile(uintptr(sandbox.ExtractOutFD), "extract-out")
	if outFile == nil {
		return errors.New("missing output stream on fd 4")
	}
	defer outFile.Close()

	return runExtractConfined(rangeFile, outFile, initMsg)
}

func startStreamKeepalive(sw *extractproto.StreamWriter, interval time.Duration) func() {
	if sw == nil || interval <= 0 {
		return func() {}
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				if err := sw.WriteKeepalive(); err != nil {
					return
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stopCh)
			<-doneCh
		})
	}
}

func runExtractConfined(rangeRW io.ReadWriter, outW io.Writer, initMsg extractproto.Init) error {
	sw := extractproto.NewStreamWriter(outW)
	stopKeepalive := startStreamKeepalive(sw, extractKeepaliveInterval)
	defer stopKeepalive()
	finish := func(end extractproto.End) error {
		stopKeepalive()
		return sw.WriteEnd(end)
	}

	client := extractproto.NewRangeClientWithLimits(rangeRW, initMsg.FileSize, initMsg.MaxRangeBytes, initMsg.MaxOutstanding)
	// The readers ask for small pieces; the cache turns them into few, larger range requests.
	src := extractproto.NewReadAheadReaderAt(client, initMsg.FileSize)

	fsys, info, err := extract.OpenSystemWords(src, initMsg.FileSize, extract.DefaultLimits(), nil, initMsg.Words)
	if err != nil {
		return finish(extractproto.End{
			ErrKind: classifyExtractError(err, false),
			ErrMsg:  err.Error(),
		})
	}

	hdr := extractproto.Header{
		Kind:        string(info.Kind),
		Device:      info.Device,
		OTADevice:   info.OTADevice,
		Build:       info.Build,
		DisplayID:   info.DisplayID,
		Fingerprint: info.Fingerprint,
		SystemRoot:  info.SystemRoot,
		Incremental: info.Incremental,
	}
	if err := sw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("write stream header: %w", err)
	}

	wordsOnly, err := false, extract.CheckBoard(info, initMsg.Board)
	if initMsg.OtherModelWords {
		wordsOnly, err = extract.CheckBoardWords(info, initMsg.Board)
	}
	if err != nil {
		end := extractproto.End{
			ErrKind:   classifyExtractError(err, false),
			ErrMsg:    err.Error(),
			GotBoard:  wrongBoardDevice(err, info),
			WantBoard: initMsg.Board,
		}
		return finish(end)
	}

	// A word file for this model (wake words alone, no engine) adds its words to the engine the device
	// holds, as another model's file does.
	if !wordsOnly && initMsg.OtherModelWords && !extract.HoldsEngine(fsys) {
		wordsOnly = true
	}
	stage := extract.StageStreamWords
	if wordsOnly {
		stage = extract.StageStreamWordsOnly
	}
	staged, err := stage(fsys, sw, initMsg.Locales, initMsg.Words, extract.DefaultStageLimits())
	if err != nil {
		return finish(extractproto.End{
			ErrKind: classifyExtractError(err, true),
			ErrMsg:  err.Error(),
		})
	}

	return finish(extractproto.End{
		ErrKind:    extractproto.ErrKindOK,
		Files:      staged.Files,
		Libs:       staged.Libs,
		ModelFiles: staged.ModelFiles,
		Bytes:      staged.Bytes,
		Locales:    staged.Locales,
		Words:      staged.Words,
		FoundWords: staged.FoundWords,
		WordsOnly:  wordsOnly,
	})
}

// wrongBoardDevice names the device a refused file was made for: the name CheckBoard found
// wrong (the build.prop device or the update's own target), else the file's device.
func wrongBoardDevice(err error, info extract.SourceInfo) string {
	var bm *extract.BoardMismatchError
	if errors.As(err, &bm) {
		return bm.Got
	}
	return info.Device
}

func classifyExtractError(err error, staging bool) extractproto.ErrKind {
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
