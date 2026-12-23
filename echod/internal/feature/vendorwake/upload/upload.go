// Package upload runs the setup-page job that extracts and adopts Amazon's
// Pryon wake-word engine from an owner-selected Fire OS backup or update file
// streamed on demand over rangefeed.
//
// This package lives outside package vendorwake so vendorwake never imports
// extract, extractproto, or rangefeed. Production jobs always parse untrusted
// bytes inside the confined vendorwake-exec extract child process.
package upload

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/rangefeed"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// StagingRoot is the parent directory for per-job staging folders.
// Each job creates a fresh 0700 subdirectory inside StagingRoot and removes it
// before returning on every path. Tests override StagingRoot to a temp dir.
var StagingRoot = "/run/techo5/vw-stage"

// ExtractRootDir is the empty 0555 chroot directory prepared by the parent for
// the confined extractor child process.
var ExtractRootDir = sandbox.DefaultExtractRootDir

// Package hooks overridden in tests.
var (
	helperPath   = sandbox.DefaultHelperPath
	execPath     = sandbox.DefaultExecPath
	currentBoard = func() string { return layout.Board }

	// extractStartConfigOverride, when non-nil (tests only), customizes how
	// StartExtractProcess launches the child subprocess.
	extractStartConfigOverride func() sandbox.ExtractStartConfig

	// testInProcessExtract, when true (tests only), falls back to in-process
	// extraction. Always false in production.
	testInProcessExtract bool
)

// SetTestExtractStartConfig overrides how Run launches the extractor child
// process during tests and returns a function that restores the previous hook.
func SetTestExtractStartConfig(fn func() sandbox.ExtractStartConfig) func() {
	old := extractStartConfigOverride
	extractStartConfigOverride = fn
	return func() {
		extractStartConfigOverride = old
	}
}

// SetTestInProcessExtract makes Run parse in this process instead of the confined child, for tests in
// other packages whose test binary cannot stand in for vendorwake-exec (it would start the whole
// daemon inside the sandbox). It returns a function that restores the previous mode. Never used in
// production.
func SetTestInProcessExtract(on bool) func() {
	old := testInProcessExtract
	testInProcessExtract = on
	return func() { testInProcessExtract = old }
}

// Progress stage names reported on rangefeed.Progress.Stage.
const (
	StageChecking   = "checking"
	StageIdentified = "identified"
	StageReading    = "reading"
	StageCopying    = "copying"
	StageVerifying  = "verifying"
	StageDone       = "done"
)

// ErrorKind classifies an adoption failure for plain-language UI messages.
type ErrorKind string

const (
	ErrKindWrongBoard   ErrorKind = "wrong_board"
	ErrKindIncremental  ErrorKind = "incremental"
	ErrKindEncrypted    ErrorKind = "encrypted"
	ErrKindNoEngine     ErrorKind = "no_engine"
	ErrKindTooLarge     ErrorKind = "too_large"
	ErrKindTimeout      ErrorKind = "timeout"
	ErrKindCanceled     ErrorKind = "canceled"
	ErrKindBusy         ErrorKind = "busy"
	ErrKindAuth         ErrorKind = "auth"
	ErrKindLowResources ErrorKind = "low_resources"
	ErrKindUnreadable   ErrorKind = "unreadable"
)

var (
	// ErrBusy is returned when another adoption job is already running on this unit.
	ErrBusy = errors.New("upload: another adoption job is already running")
	// ErrNoEngine is returned when the supplied image is for this board but does
	// not contain Amazon's Pryon wake-word engine.
	ErrNoEngine = errors.New("upload: no Amazon wake engine found in this file")
	// ErrStoreNotReady is returned when the target device store directory is not
	// mounted or ready for adoption on this board.
	ErrStoreNotReady = errors.New("upload: device store is not ready")
)

// WrongBoardError wraps extract.ErrWrongBoard with the sanitized device name
// found in the file and the target board name of this unit.
type WrongBoardError struct {
	Got  string
	Want string
	Err  error
}

func (e *WrongBoardError) Error() string {
	if e == nil {
		return ""
	}
	if e.Got != "" && e.Want != "" {
		return fmt.Sprintf("this file is for %s; this is a %s", e.Got, e.Want)
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return extract.ErrWrongBoard.Error()
}

func (e *WrongBoardError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ProgressEvent carries structured progress details for FormatProgress.
type ProgressEvent struct {
	Stage   string
	Device  string
	Build   string
	Read    int64
	Total   int64
	Pass    int
	Passes  int
	Locales []string
}

// Hooks customizes progress formatting, observation, and session keepalive
// during RunWithHooks. Zero-value fields use sensible defaults.
type Hooks struct {
	// Words is the words besides Alexa to copy (folder names such as COMPUTER), each once as
	// keywords.Pick chooses; the words the store already holds are copied again so they are kept.
	Words []string
	// FormatProgress formats a ProgressEvent into the user-visible Message sent
	// to the browser. When nil, DefaultFormatProgress is used.
	FormatProgress func(ProgressEvent) string
	// OnProgress, when non-nil, receives every Progress message emitted by the job.
	OnProgress func(rangefeed.Progress)
	// OnActivity, when non-nil, is called as bytes are read and stages advance
	// so callers can refresh idle session deadlines.
	OnActivity func()
}

// boardKeys lists every TECHO5 layout.Board name that maps to a supported Echo
// board key in extract.CheckBoard.
var boardKeys = map[string]string{
	// Echo Shows and Echo Spot.
	"rook":     "rook",
	"athena":   "athena",
	"cronos":   "cronos",
	"checkers": "checkers",
	"crown":    "crown",

	// Echo Dots.
	"biscuit":        "biscuit",
	"biscuit_puffin": "biscuit_puffin",
	"donut":          "donut",
	"donut_puffin":   "donut_puffin",
	"radar":          "radar",
	"cupcake":        "cupcake",
	"crumpet":        "crumpet",
	"cannoli":        "cannoli",
	"brownie":        "brownie",
	"laser":          "laser",
	"churro":         "churro",
}

// BoardFor maps a TECHO5 layout.Board identifier to the board key expected by
// extract.CheckBoard. Non-Echo boards (such as panels) return ("", false).
func BoardFor(layoutBoard string) (string, bool) {
	key, ok := boardKeys[strings.TrimSpace(layoutBoard)]
	return key, ok
}

// Offerable reports whether the setup page should offer browser-based Fire OS
// wake-engine adoption on this unit.
//
// It is false on the Panel. On Echo builds it is true when both the sandboxed
// helper and its launcher binary are present on a supported Echo board and the
// board's device store is ready (on Dots, a real directory holding the
// .techo5-store marker; on Shows and Spot, a writable /data store whose parent
// directory exists). Unlike vendorwake.Offerable, it does not require the
// Dot-only Fire OS adopt script or an already-adopted copy.
func Offerable() bool {
	if isPanel {
		return false
	}
	if _, ok := BoardFor(currentBoard()); !ok {
		return false
	}
	for _, p := range []string{helperPath, execPath} {
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() {
			return false
		}
	}
	return storeReady(vendorwake.StoreDir)
}

// activeJob enforces at most one upload adoption job at a time per unit.
var activeJob atomic.Bool

// Busy reports whether an adoption job is currently running in this process.
func Busy() bool {
	return activeJob.Load()
}

// Run opens the owner's file through job.Source, verifies it is a full Fire OS
// system image for board, stages only the files needed for Pryon into a fresh
// 0700 directory under StagingRoot (always removed before Run returns), and
// hands the staged directory to vendorwake.Adopt.
func Run(ctx context.Context, job *rangefeed.Job, board, store string, locales []string) (vendorwake.Result, error) {
	return RunWithHooks(ctx, job, board, store, locales, Hooks{})
}

// RunWithHooks runs the same adoption pipeline as Run with optional progress
// formatting, progress observation, and activity keepalive hooks.
func RunWithHooks(ctx context.Context, job *rangefeed.Job, board, store string, locales []string, hooks Hooks) (vendorwake.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return vendorwake.Result{}, err
	}
	if !activeJob.CompareAndSwap(false, true) {
		return vendorwake.Result{}, ErrBusy
	}
	defer activeJob.Store(false)

	unlock, err := acquireJobLock()
	if err != nil {
		return vendorwake.Result{}, err
	}
	defer unlock()
	// The lock proves no job is running, so any job folder left under the
	// staging root is from a run that crashed or was killed: free its tmpfs
	// before the resources are checked.
	sweepStaleStaging()

	if job == nil || job.Source == nil {
		return vendorwake.Result{}, fmt.Errorf("%w: nil job source", rangefeed.ErrFormat)
	}
	if strings.TrimSpace(store) == "" {
		return vendorwake.Result{}, fmt.Errorf("%w: empty store directory", rangefeed.ErrFormat)
	}
	canonicalBoard, ok := BoardFor(board)
	if !ok {
		return vendorwake.Result{}, fmt.Errorf("%w: unsupported board %q", extract.ErrUnsupported, sanitizeLabel(board))
	}
	if !storeReady(store) {
		return vendorwake.Result{}, fmt.Errorf("%w: %q", ErrStoreNotReady, store)
	}

	budget := DeviceBudget()
	if err := CheckResources(StagingRoot, budget); err != nil {
		return vendorwake.Result{}, err
	}

	totalSize := job.Size
	if totalSize <= 0 {
		totalSize = job.Source.Size()
	}

	format := hooks.FormatProgress
	if format == nil {
		format = DefaultFormatProgress
	}

	var emitMu sync.Mutex
	onActivity := func() {
		if hooks.OnActivity == nil {
			return
		}
		emitMu.Lock()
		hooks.OnActivity()
		emitMu.Unlock()
	}
	emit := func(ev ProgressEvent) {
		emitMu.Lock()
		defer emitMu.Unlock()
		if hooks.OnActivity != nil {
			hooks.OnActivity()
		}
		p := rangefeed.Progress{
			Stage:   ev.Stage,
			Message: format(ev),
			Read:    ev.Read,
			Total:   ev.Total,
			Pass:    ev.Pass,
			Passes:  ev.Passes,
		}
		if hooks.OnProgress != nil {
			hooks.OnProgress(p)
		}
		_ = job.Progress(p)
	}

	emit(ProgressEvent{Stage: StageChecking, Total: totalSize})

	reader := &progressReaderAt{
		ctx:         ctx,
		src:         job.Source,
		total:       totalSize,
		emit:        emit,
		onActivity:  onActivity,
		minDelta:    512 << 10,
		minInterval: 250 * time.Millisecond,
	}

	stagingDir, err := makeStagingDir()
	if err != nil {
		return vendorwake.Result{}, err
	}
	defer os.RemoveAll(stagingDir)

	words, ok := keywords.Words(append(slices.Clone(hooks.Words), vendorwake.HeldWords(store)...))
	if !ok {
		return vendorwake.Result{}, fmt.Errorf("%w: invalid word in %q", rangefeed.ErrFormat, hooks.Words)
	}
	// Another Echo model's file is taken for its words alone, onto the engine copy this unit already
	// holds (owner, 2026-12-18: the owner's words from their other devices).
	otherModel := vendorwake.HasEngineCopy(store)
	var (
		devLabel   string
		buildLabel string
		found      []string
		wordsOnly  bool
	)
	if testInProcessExtract {
		devLabel, buildLabel, found, wordsOnly, err = runInProcessExtract(ctx, reader, totalSize, canonicalBoard, otherModel, locales, words, stagingDir, emit, job.Source.Fetched)
	} else {
		devLabel, buildLabel, found, wordsOnly, err = runSubprocessExtract(ctx, reader, totalSize, canonicalBoard, otherModel, locales, words, stagingDir, budget, emit, job.Source.Fetched)
	}
	if err != nil {
		return vendorwake.Result{}, err
	}

	if err := ctx.Err(); err != nil {
		return vendorwake.Result{}, err
	}

	emit(ProgressEvent{
		Stage:  StageVerifying,
		Device: devLabel,
		Build:  buildLabel,
		Read:   job.Source.Fetched(),
		Total:  totalSize,
	})

	var res vendorwake.Result
	if wordsOnly {
		// Only the words newly asked for: those held stay as they are.
		res, err = vendorwake.AdoptWords(vendorwake.WordsOptions{
			WordsDir:    stagingDir,
			StoreDir:    store,
			Locales:     locales,
			Words:       hooks.Words,
			TECHO5Build: vendorwake.TECHO5Build,
			Ctx:         ctx,
		})
	} else {
		res, err = vendorwake.Adopt(vendorwake.Options{
			FromFile:    true,
			SystemDir:   stagingDir,
			StoreDir:    store,
			Locales:     locales,
			Words:       words,
			TECHO5Build: vendorwake.TECHO5Build,
			Ctx:         ctx,
		})
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return vendorwake.Result{}, ctxErr
		}
		return vendorwake.Result{}, err
	}
	if !res.Found {
		return vendorwake.Result{}, fmt.Errorf("%w: lib/libpryon.so absent", ErrNoEngine)
	}
	// The staging holds only the words copied; the file's own list of the words it holds is the
	// extractor's.
	res.FoundWords = found

	doneBuild := sanitizeLabel(res.BuildID)
	if doneBuild == "" {
		doneBuild = buildLabel
	}
	emit(ProgressEvent{
		Stage:   StageDone,
		Device:  devLabel,
		Build:   doneBuild,
		Read:    job.Source.Fetched(),
		Total:   totalSize,
		Locales: res.Locales,
	})

	return res, nil
}

// ClassifyError maps any error returned by Run, RunWithHooks, or rangefeed into
// a stable ErrorKind. When kind is ErrKindWrongBoard, gotBoard and wantBoard
// hold the sanitized board names if available.
func ClassifyError(err error) (kind ErrorKind, gotBoard, wantBoard string) {
	if err == nil {
		return "", "", ""
	}
	var wb *WrongBoardError
	if errors.As(err, &wb) {
		return ErrKindWrongBoard, wb.Got, wb.Want
	}
	if errors.Is(err, extract.ErrWrongBoard) {
		return ErrKindWrongBoard, "", ""
	}
	if errors.Is(err, extract.ErrIncremental) {
		return ErrKindIncremental, "", ""
	}
	if errors.Is(err, ErrNoEngine) {
		return ErrKindNoEngine, "", ""
	}
	if errors.Is(err, ErrBusy) {
		return ErrKindBusy, "", ""
	}
	if errors.Is(err, ErrLowResources) {
		return ErrKindLowResources, "", ""
	}
	if errors.Is(err, rangefeed.ErrAuth) {
		return ErrKindAuth, "", ""
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, rangefeed.ErrTimeout) {
		return ErrKindTimeout, "", ""
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, rangefeed.ErrClosed) {
		return ErrKindCanceled, "", ""
	}
	if errors.Is(err, rangefeed.ErrLimit) || errors.Is(err, extract.ErrLimit) || errors.Is(err, extractproto.ErrLimit) {
		return ErrKindTooLarge, "", ""
	}
	if errors.Is(err, extract.ErrUnsupported) && strings.Contains(strings.ToLower(err.Error()), "encrypted") {
		return ErrKindEncrypted, "", ""
	}
	return ErrKindUnreadable, "", ""
}

// DefaultFormatProgress returns a plain US English progress string for ev.
func DefaultFormatProgress(ev ProgressEvent) string {
	switch ev.Stage {
	case StageChecking:
		return "Checking the file…"
	case StageIdentified:
		if ev.Build != "" {
			return fmt.Sprintf("This is for %s (build %s).", ev.Device, ev.Build)
		}
		return fmt.Sprintf("This is for %s.", ev.Device)
	case StageReading:
		return fmt.Sprintf("%s MB read so far…", FormatMB(ev.Read))
	case StageCopying:
		return "Copying the engine files…"
	case StageVerifying:
		return "Checking the engine…"
	case StageDone:
		return "Done. Alexa (Amazon's engine) is ready."
	default:
		return ""
	}
}

// FormatMB formats a byte count as megabytes with one decimal place.
func FormatMB(n int64) string {
	if n < 0 {
		n = 0
	}
	return fmt.Sprintf("%.1f", float64(n)/(1024*1024))
}

type progressReaderAt struct {
	ctx         context.Context
	src         *rangefeed.Source
	total       int64
	emit        func(ProgressEvent)
	onActivity  func()
	minDelta    int64
	minInterval time.Duration

	mu        sync.Mutex
	lastBytes int64
	lastAt    time.Time
	lastErr   error
}

func (p *progressReaderAt) transportErr() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastErr
}

func (p *progressReaderAt) ReadAt(dst []byte, off int64) (int, error) {
	return p.ReadAtContext(p.ctx, dst, off)
}

func (p *progressReaderAt) ReadAtContext(ctx context.Context, dst []byte, off int64) (int, error) {
	if ctx == nil {
		ctx = p.ctx
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.src.ReadAtContext(ctx, dst, off)
	if err != nil && (errors.Is(err, rangefeed.ErrTimeout) ||
		errors.Is(err, rangefeed.ErrAuth) ||
		errors.Is(err, rangefeed.ErrClosed) ||
		errors.Is(err, rangefeed.ErrLimit) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled)) {
		p.mu.Lock()
		if p.lastErr == nil {
			p.lastErr = err
		}
		p.mu.Unlock()
	}
	if p.onActivity != nil {
		p.onActivity()
	}
	fetched := p.src.Fetched()
	if fetched > 0 {
		now := time.Now()
		shouldEmit := false
		p.mu.Lock()
		if fetched > p.lastBytes && (p.lastBytes == 0 || fetched-p.lastBytes >= p.minDelta || now.Sub(p.lastAt) >= p.minInterval) {
			p.lastBytes = fetched
			p.lastAt = now
			shouldEmit = true
		}
		p.mu.Unlock()
		if shouldEmit {
			p.emit(ProgressEvent{
				Stage: StageReading,
				Read:  fetched,
				Total: p.total,
			})
		}
	}
	return n, err
}

// acquireJobLock takes a non-blocking exclusive flock next to StagingRoot so a
// daemon setup-page job and a CLI adoption process cannot run at the same time.
func acquireJobLock() (func(), error) {
	root := filepath.Clean(StagingRoot)
	if root == "" || root == "." || root == string(filepath.Separator) {
		return nil, fmt.Errorf("upload: invalid staging root %q", StagingRoot)
	}
	dir := filepath.Dir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("upload: create lock dir: %w", err)
	}
	lockPath := root + ".lock"
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("upload: open job lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrBusy
		}
		return nil, fmt.Errorf("upload: lock job file: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// sweepStaleStaging removes the job-* folders under StagingRoot that a run
// which never returned (echod killed, out of memory, a crash) left behind. Call
// it only with the job lock held and before this job makes its own folder. It
// touches only real directories directly under that exact root, never follows a
// symlink (the root's or an entry's; os.RemoveAll does not follow links inside
// either), and leaves anything else there alone.
func sweepStaleStaging() {
	root := filepath.Clean(StagingRoot)
	if root == "" || root == "." || root == string(filepath.Separator) {
		return
	}
	st, err := os.Lstat(root)
	if err != nil || !st.IsDir() {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "job-") || e.Type() != os.ModeDir {
			continue
		}
		_ = os.RemoveAll(filepath.Join(root, e.Name()))
	}
}

func makeStagingDir() (string, error) {
	root := filepath.Clean(StagingRoot)
	if root == "" || root == "." || root == string(filepath.Separator) {
		return "", fmt.Errorf("upload: invalid staging root %q", StagingRoot)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("upload: create staging root: %w", err)
	}
	st, err := os.Lstat(root)
	if err != nil {
		return "", fmt.Errorf("upload: stat staging root: %w", err)
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("upload: staging root is not a real directory")
	}
	dir, err := os.MkdirTemp(root, "job-*")
	if err != nil {
		return "", fmt.Errorf("upload: create staging dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("upload: chmod staging dir: %w", err)
	}
	return dir, nil
}

// preferTransportErr returns ctx.Err() or a captured rangefeed transport error
// when err is not already a more specific format/board/limit sentinel.
func preferTransportErr(ctx context.Context, transportErr, err error) error {
	if errors.Is(err, extract.ErrWrongBoard) ||
		errors.Is(err, extract.ErrIncremental) ||
		errors.Is(err, extract.ErrLimit) ||
		errors.Is(err, extractproto.ErrLimit) ||
		errors.Is(err, rangefeed.ErrLimit) ||
		errors.Is(err, ErrNoEngine) {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if transportErr != nil {
		return transportErr
	}
	return err
}

// extractExitGrace bounds how long the parent waits for the extractor child or
// range server goroutine to exit cleanly before forcing termination (and again
// after kill before giving up so a D-state child cannot wedge activeJob/flock).
var extractExitGrace = 10 * time.Second

// maxTotalServedCeiling hard-caps total bytes served across fd 3 even for large
// multi-pass block OTAs (>1 GiB) so a rogue child cannot spin indefinitely on
// cached range reads.
const maxTotalServedCeiling int64 = 16 << 30

// maxTotalServedBytes computes the fd 3 served-bytes limit for an image of
// totalSize bytes: at least extractproto.DefaultMaxTotalServedBytes (1 GiB,
// covering images up to ~93 MiB), scaling by (BlockOTAMaxPasses+1) to match
// rangefeed's block-OTA fetch budget (and narrow multi-pass TWRP scans), and
// hard-capped at maxTotalServedCeiling (16 GiB, reached at ~1.45 GiB).
func maxTotalServedBytes(totalSize int64) int64 {
	mult := int64(extract.BlockOTAMaxPasses + 1)
	var scaled int64
	if totalSize > 0 {
		if totalSize > maxTotalServedCeiling/mult {
			scaled = maxTotalServedCeiling
		} else {
			scaled = totalSize * mult
		}
	}
	if scaled < extractproto.DefaultMaxTotalServedBytes {
		return extractproto.DefaultMaxTotalServedBytes
	}
	return scaled
}

func waitProcessBounded(waitFn func() error, onTimeout func(), grace time.Duration) error {
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- waitFn()
	}()
	t1 := time.NewTimer(grace)
	defer t1.Stop()
	select {
	case wErr := <-waitCh:
		return wErr
	case <-t1.C:
		if onTimeout != nil {
			onTimeout()
		}
		t2 := time.NewTimer(grace)
		defer t2.Stop()
		select {
		case wErr := <-waitCh:
			if wErr == nil {
				return errors.New("extractor child did not exit after closing output stream")
			}
			return wErr
		case <-t2.C:
			return errors.New("extractor child did not exit after kill")
		}
	}
}

func runSubprocessExtract(
	ctx context.Context,
	reader *progressReaderAt,
	totalSize int64,
	canonicalBoard string,
	otherModel bool,
	locales []string,
	words []string,
	stagingDir string,
	budget MemoryBudget,
	emit func(ProgressEvent),
	fetched func() int64,
) (dev string, build string, found []string, wordsOnly bool, err error) {
	var startCfg sandbox.ExtractStartConfig
	if extractStartConfigOverride != nil {
		startCfg = extractStartConfigOverride()
	} else {
		startCfg = sandbox.ExtractStartConfig{
			ExecPath: execPath,
		}
	}

	rootDir := ExtractRootDir
	if !startCfg.TestSkipVerify {
		if err := sandbox.PrepareExtractRoot(rootDir); err != nil {
			return "", "", nil, false, fmt.Errorf("upload: prepare extractor root: %w", err)
		}
	}

	proc, err := sandbox.StartExtractProcess(startCfg)
	if err != nil {
		return "", "", nil, false, fmt.Errorf("upload: start extractor: %w", err)
	}

	// Single cancelable context for the whole extraction (ServeRanges, the range
	// reader, and ReceiveAndStage). Any side failing cancels extCtx and kills
	// the child + closes fds so the other side unblocks immediately.
	extCtx, extCancel := context.WithCancel(ctx)
	defer extCancel()

	waited := false
	waitProcBounded := func() error {
		waited = true
		return waitProcessBounded(proc.Wait, func() {
			extCancel()
			proc.Kill()
		}, extractExitGrace)
	}
	defer func() {
		if !waited {
			extCancel()
			proc.Kill()
			// Always bound cleanup wait so an unkillable (D-state) child never
			// holds activeJob or the staging flock indefinitely.
			_ = waitProcessBounded(proc.Wait, nil, extractExitGrace)
		}
	}()

	stopKill := context.AfterFunc(extCtx, func() {
		proc.Kill()
	})
	defer stopKill()

	// Watch the child's memory while it runs (memwatch.go); when the watch ends
	// the job, its reason is what the job failed with.
	mw := startMemWatch(extCtx, proc.PID(), budget.ChildMemoryBytes, func() {
		extCancel()
		proc.Kill()
	})
	defer func() {
		mw.Stop()
		if mwErr := mw.Err(); mwErr != nil && ctx.Err() == nil {
			dev, build, err = "", "", mwErr
		}
	}()

	memLimit := budget.ChildMemoryBytes
	if memLimit <= 0 {
		memLimit = int64(sandbox.ExtractMemoryLimitBytes)
	}
	initMsg := extractproto.Init{
		FileSize:         totalSize,
		Board:            canonicalBoard,
		Locales:          locales,
		Words:            words,
		OtherModelWords:  otherModel,
		RootDir:          rootDir,
		UID:              sandbox.ExtractUID,
		GID:              sandbox.ExtractGID,
		ParentPID:        os.Getpid(),
		MemoryLimitBytes: memLimit,
		MaxRangeBytes:    budget.MaxRangeRequestBytes,
		MaxOutstanding:   budget.MaxOutstanding,
	}
	if err := extractproto.WriteInit(proc.Range(), initMsg); err != nil {
		extCancel()
		proc.Kill()
		waitErr := waitProcBounded()
		return "", "", nil, false, preferTransportErr(ctx, reader.transportErr(), formatExtractorErr("send extractor init", err, waitErr, proc.StderrTail()))
	}

	srvErrCh := make(chan error, 1)
	go func() {
		sErr := extractproto.ServeRangesWithOptions(extCtx, proc.Range(), reader, totalSize, nil, extractproto.ServeRangesOptions{
			MaxRequestBytes:     budget.MaxRangeRequestBytes,
			MaxOutstanding:      budget.MaxOutstanding,
			MaxTotalServedBytes: maxTotalServedBytes(totalSize),
		})
		if sErr != nil {
			extCancel()
			proc.Kill()
		}
		srvErrCh <- sErr
	}()

	waitSrvBounded := func() error {
		t1 := time.NewTimer(extractExitGrace)
		defer t1.Stop()
		select {
		case sErr := <-srvErrCh:
			return sErr
		case <-t1.C:
			extCancel()
			proc.Kill()
			t2 := time.NewTimer(extractExitGrace)
			defer t2.Stop()
			select {
			case sErr := <-srvErrCh:
				if sErr == nil {
					return errors.New("extractor child did not close range channel")
				}
				return sErr
			case <-t2.C:
				return errors.New("extractor range server did not stop")
			}
		}
	}

	var (
		devLabel    string
		buildLabel  string
		headerOther bool // the header names another model (checked here, not taken from the child)
	)
	onHeader := func(hdr extractproto.Header) error {
		info := extract.SourceInfo{
			Kind:        extract.SourceKind(hdr.Kind),
			Device:      hdr.Device,
			OTADevice:   hdr.OTADevice,
			Build:       hdr.Build,
			DisplayID:   hdr.DisplayID,
			Fingerprint: hdr.Fingerprint,
			SystemRoot:  hdr.SystemRoot,
			Incremental: hdr.Incremental,
		}
		var err error
		if otherModel {
			_, err = extract.CheckBoardWords(info, canonicalBoard)
		} else {
			err = extract.CheckBoard(info, canonicalBoard)
		}
		if err != nil {
			if errors.Is(err, extract.ErrWrongBoard) {
				return &WrongBoardError{
					Got:  sanitizeLabel(mismatchedDevice(err, info)),
					Want: canonicalBoard,
					Err:  err,
				}
			}
			return err
		}
		if info.Kind == extract.SourceBlockOTA {
			if err := reader.src.SetMaxFetchMultiple(int64(extract.BlockOTAMaxPasses + 1)); err != nil {
				return err
			}
		}

		buildLabel = sanitizeLabel(info.Build)
		if buildLabel == "" {
			buildLabel = sanitizeLabel(info.DisplayID)
		}
		headerOther = extract.CheckBoard(info, canonicalBoard) != nil
		devLabel = sanitizeLabel(info.Device)
		if devLabel == "" {
			devLabel = canonicalBoard
		}

		emit(ProgressEvent{
			Stage:  StageIdentified,
			Device: devLabel,
			Build:  buildLabel,
			Read:   fetched(),
			Total:  totalSize,
		})
		if err := extCtx.Err(); err != nil {
			return err
		}
		emit(ProgressEvent{
			Stage:  StageCopying,
			Device: devLabel,
			Build:  buildLabel,
			Read:   fetched(),
			Total:  totalSize,
		})
		return nil
	}

	stageRes, stageErr := extractproto.ReceiveAndStage(proc.Output(), stagingDir, onHeader)
	if stageErr != nil {
		extCancel()
		proc.Kill()
		srvErr := waitSrvBounded()
		waitErr := waitProcBounded()
		var wb *WrongBoardError
		if errors.As(stageErr, &wb) {
			return "", "", nil, false, stageErr
		}
		if srvErr != nil && (errors.Is(srvErr, extractproto.ErrLimit) ||
			errors.Is(srvErr, extractproto.ErrProtocol) ||
			errors.Is(srvErr, rangefeed.ErrLimit) ||
			errors.Is(srvErr, rangefeed.ErrTimeout) ||
			errors.Is(srvErr, rangefeed.ErrClosed) ||
			errors.Is(srvErr, rangefeed.ErrAuth)) {
			return "", "", nil, false, preferTransportErr(ctx, reader.transportErr(), fmt.Errorf("upload: range server: %w", srvErr))
		}
		return "", "", nil, false, preferTransportErr(ctx, reader.transportErr(), formatExtractorErr("receive staged output", stageErr, waitErr, proc.StderrTail()))
	}

	srvErr := waitSrvBounded()
	waitErr := waitProcBounded()

	if stageRes.End.ErrKind != extractproto.ErrKindOK {
		endErr := mapExtractEndError(stageRes.End, canonicalBoard)
		return "", "", nil, false, preferTransportErr(ctx, reader.transportErr(), endErr)
	}
	if waitErr != nil {
		return "", "", nil, false, preferTransportErr(ctx, reader.transportErr(), formatExtractorErr("extractor exit", waitErr, nil, proc.StderrTail()))
	}
	if srvErr != nil {
		return "", "", nil, false, preferTransportErr(ctx, reader.transportErr(), fmt.Errorf("upload: range server: %w", srvErr))
	}
	if !stageRes.HasHeader {
		return "", "", nil, false, errors.New("upload: extractor succeeded without sending header")
	}

	// The child's say on words-only must agree with the header: another model's file is never taken as a
	// full copy, and a file for this model as words alone only where the device holds an engine to add
	// them to (a word file: AdoptWords then takes word folders and nothing else from it).
	if (headerOther && !stageRes.End.WordsOnly) || (stageRes.End.WordsOnly && !headerOther && !otherModel) {
		return "", "", nil, false, fmt.Errorf("%w: extractor words-only %v for a file of %s", extractproto.ErrProtocol, stageRes.End.WordsOnly, devLabel)
	}
	// A copy of the engine is held to its own staged build.prop, as one read on the owner's computer is.
	if !stageRes.End.WordsOnly {
		h := stageRes.Header
		if _, err := extract.CheckStagedBoard(stagingDir, extract.SourceInfo{Kind: extract.SourceKind(h.Kind),
			Device: h.Device, OTADevice: h.OTADevice, Incremental: h.Incremental}, canonicalBoard); err != nil {
			return "", "", nil, false, err
		}
	}
	return devLabel, buildLabel, stageRes.End.FoundWords, stageRes.End.WordsOnly, nil
}

// runInProcessExtract is retained ONLY behind the unexported testInProcessExtract
// test hook; production builds never execute it.
func runInProcessExtract(
	ctx context.Context,
	reader *progressReaderAt,
	totalSize int64,
	canonicalBoard string,
	otherModel bool,
	locales []string,
	words []string,
	stagingDir string,
	emit func(ProgressEvent),
	fetched func() int64,
) (string, string, []string, bool, error) {
	fsys, info, err := extract.OpenSystemWords(reader, totalSize, extract.DefaultLimits(), nil, words)
	if err != nil {
		return "", "", nil, false, preferTransportErr(ctx, reader.transportErr(), err)
	}

	wordsOnly, err := false, extract.CheckBoard(info, canonicalBoard)
	if otherModel {
		wordsOnly, err = extract.CheckBoardWords(info, canonicalBoard)
	}
	if err != nil {
		if errors.Is(err, extract.ErrWrongBoard) {
			return "", "", nil, false, &WrongBoardError{
				Got:  sanitizeLabel(mismatchedDevice(err, info)),
				Want: canonicalBoard,
				Err:  err,
			}
		}
		return "", "", nil, false, err
	}
	if info.Kind == extract.SourceBlockOTA {
		if err := reader.src.SetMaxFetchMultiple(int64(extract.BlockOTAMaxPasses + 1)); err != nil {
			return "", "", nil, false, err
		}
	}

	buildLabel := sanitizeLabel(info.Build)
	if buildLabel == "" {
		buildLabel = sanitizeLabel(info.DisplayID)
	}
	devLabel := sanitizeLabel(info.Device)
	if devLabel == "" {
		devLabel = canonicalBoard
	}

	emit(ProgressEvent{
		Stage:  StageIdentified,
		Device: devLabel,
		Build:  buildLabel,
		Read:   fetched(),
		Total:  totalSize,
	})
	if err := ctx.Err(); err != nil {
		return "", "", nil, false, err
	}

	emit(ProgressEvent{
		Stage:  StageCopying,
		Device: devLabel,
		Build:  buildLabel,
		Read:   fetched(),
		Total:  totalSize,
	})

	if !wordsOnly && otherModel && !extract.HoldsEngine(fsys) {
		// A word file for this model: its words alone, added to the engine the device holds.
		wordsOnly = true
	}
	stage := extract.StageWords
	if wordsOnly {
		stage = extract.StageWordsOnly
	}
	staged, err := stage(fsys, stagingDir, locales, words, extract.DefaultStageLimits())
	if err != nil {
		if tErr := preferTransportErr(ctx, reader.transportErr(), err); tErr != err {
			return "", "", nil, false, tErr
		}
		if errors.Is(err, extract.ErrNotFound) {
			return "", "", nil, false, fmt.Errorf("%w: %w", ErrNoEngine, err)
		}
		return "", "", nil, false, err
	}

	return devLabel, buildLabel, staged.FoundWords, wordsOnly, nil
}

func formatExtractorErr(op string, err, waitErr error, stderrTail string) error {
	if errors.Is(err, extractproto.ErrLimit) || errors.Is(err, extract.ErrLimit) {
		return err
	}
	var extra []string
	if waitErr != nil {
		extra = append(extra, fmt.Sprintf("exit=%v", waitErr))
	}
	if tail := sanitizeText(stderrTail, 512); tail != "" {
		extra = append(extra, fmt.Sprintf("stderr=%q", tail))
	}
	if len(extra) == 0 {
		return fmt.Errorf("upload: %s: %w", op, err)
	}
	return fmt.Errorf("upload: %s: %w (%s)", op, err, strings.Join(extra, ", "))
}

// mismatchedDevice names the device a refused file was made for: the name CheckBoard found
// wrong (the build.prop device or the update's own target), else the file's device.
func mismatchedDevice(err error, info extract.SourceInfo) string {
	var bm *extract.BoardMismatchError
	if errors.As(err, &bm) {
		return bm.Got
	}
	return info.Device
}

func mapExtractEndError(end extractproto.End, canonicalBoard string) error {
	msg := sanitizeText(end.ErrMsg, extractproto.MaxErrMsgBytes)
	switch end.ErrKind {
	case extractproto.ErrKindWrongBoard:
		got := sanitizeLabel(end.GotBoard)
		want := sanitizeLabel(end.WantBoard)
		if want == "" {
			want = canonicalBoard
		}
		return &WrongBoardError{
			Got:  got,
			Want: want,
			Err:  extract.ErrWrongBoard,
		}
	case extractproto.ErrKindIncremental:
		if msg != "" {
			return fmt.Errorf("%w: %s", extract.ErrIncremental, msg)
		}
		return extract.ErrIncremental
	case extractproto.ErrKindEncrypted:
		if msg != "" {
			return fmt.Errorf("%w: encrypted image: %s", extract.ErrUnsupported, msg)
		}
		return fmt.Errorf("%w: encrypted image", extract.ErrUnsupported)
	case extractproto.ErrKindNoEngine:
		if msg != "" {
			return fmt.Errorf("%w: %s", ErrNoEngine, msg)
		}
		return ErrNoEngine
	case extractproto.ErrKindNotFound:
		if msg != "" {
			return fmt.Errorf("%w: %s", extract.ErrNotFound, msg)
		}
		return extract.ErrNotFound
	case extractproto.ErrKindLimit:
		if msg != "" {
			return fmt.Errorf("%w: %s", extract.ErrLimit, msg)
		}
		return extract.ErrLimit
	case extractproto.ErrKindUnsupported:
		if msg != "" {
			return fmt.Errorf("%w: %s", extract.ErrUnsupported, msg)
		}
		return extract.ErrUnsupported
	case extractproto.ErrKindFormat:
		if msg != "" {
			return fmt.Errorf("%w: %s", extract.ErrFormat, msg)
		}
		return extract.ErrFormat
	case extractproto.ErrKindCanceled:
		return context.Canceled
	case extractproto.ErrKindTimeout:
		return context.DeadlineExceeded
	default:
		if msg != "" {
			return fmt.Errorf("upload: extractor failed: %s", msg)
		}
		return errors.New("upload: extractor failed")
	}
}

func sanitizeLabel(s string) string {
	return sanitizeText(s, 64)
}

// sanitizeText strips ANSI/VT100 CSI and OSC escape sequences, C0/DEL/C1
// control characters, and Unicode format/bidi characters (unicode.Cf) from
// untrusted child text and bounds the output to maxLen bytes on a valid UTF-8
// boundary.
func sanitizeText(raw string, maxLen int) string {
	s := strings.TrimSpace(raw)
	if s == "" || maxLen <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxLen))
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) {
			switch s[i+1] {
			case '[': // CSI sequence: ESC [ ... <final 0x40..0x7e>
				j := i + 2
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				if j < len(s) {
					j++
				}
				i = j
				continue
			case ']': // OSC sequence: ESC ] ... (BEL or ESC \)
				j := i + 2
				for j < len(s) {
					if s[j] == 0x07 {
						j++
						break
					}
					if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
				continue
			default:
				i += 2
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		i += size
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if b.Len()+size > maxLen {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
