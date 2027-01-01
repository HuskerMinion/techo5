//go:build linux

package sandbox

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	startupTimeout    = 15 * time.Second
	closeTimeout      = 3 * time.Second
	pipeWaitDelay     = 1 * time.Second
	stderrLogCapBytes = 64 * 1024
	stdoutLogCapBytes = stderrLogCapBytes
	stderrTailCap     = 4 * 1024
	stdoutLineMax     = 8 * 1024
	stderrLineMax     = 4 * 1024
	linesChanBuffer   = 64
)

// restartLogInterval is the least time between two warnings about the helper rebuilding its decoder
// (its "RESTART n ok|failed" line; at most one a second): each warning carries how many came since the
// last. A variable for tests.
var restartLogInterval = time.Minute

// effectiveUID returns the caller's effective UID. Overridable in unit tests
// so host-input validation in Spawn can be exercised without root privileges.
var effectiveUID = os.Geteuid

// optionalCloneFlags lists every optional namespace flag passed via
// SysProcAttr.Cloneflags. Older Amazon 3.18/4.4/4.9 kernels may omit some
// namespaces (such as CONFIG_PID_NS) and reject Cloneflags with
// EINVAL/ENOSYS (a kernel without them; EPERM is a refusal and fails), so Spawn retries without each unsupported optional
// flag. CLONE_NEWNS is intentionally NOT here: it is unshared inside
// ExecChild and is mandatory.
var optionalCloneFlags = []struct {
	name string
	flag uintptr
}{
	{"pid", unix.CLONE_NEWPID},
}

// optionalNSLog records optional namespaces already reported absent on this
// kernel so each is logged at Info once per process and at Debug on helper
// restarts rather than looking like a recurring error on 3.18/4.4 kernels.
var optionalNSLog = struct {
	mu   sync.Mutex
	seen map[string]bool
}{seen: map[string]bool{}}

func logOptionalNSUnavailable(logger *slog.Logger, ns string, err error) {
	msg := optionalNSUnavailableLine(ns)
	optionalNSLog.mu.Lock()
	first := !optionalNSLog.seen[ns]
	if first {
		optionalNSLog.seen[ns] = true
	}
	optionalNSLog.mu.Unlock()
	if first {
		logger.Info(msg)
		return
	}
	if err != nil {
		logger.Debug(msg, "err", err)
		return
	}
	logger.Debug(msg)
}

func startWithOptionalCloneFlags(logger *slog.Logger, start func(cloneFlags uintptr) (startedCmd, error)) (startedCmd, uintptr, error) {
	activeFlags := uintptr(0)
	for _, opt := range optionalCloneFlags {
		activeFlags |= opt.flag
	}
	started, err := start(activeFlags)
	if err != nil && activeFlags != 0 && isOptionalNSUnavailable(err, false) {
		for _, opt := range optionalCloneFlags {
			if activeFlags&opt.flag == 0 {
				continue
			}
			logOptionalNSUnavailable(logger, opt.name, err)
			activeFlags &^= opt.flag
			started, err = start(activeFlags)
			if err == nil || !isOptionalNSUnavailable(err, false) {
				break
			}
		}
	}
	return started, activeFlags, err
}

// Helper represents a running, sandboxed pryon_stream child process.
// Callers feed 16 kHz mono s16le audio via Write, read keyword detections from
// Lines, and shut the process down cleanly via Close.
type Helper struct {
	cmd      *exec.Cmd
	logger   *slog.Logger
	usePIDNS bool

	// writeMu serializes concurrent Write callers and protects writeBuf.
	// Close never acquires writeMu so a child that stops reading stdin cannot
	// deadlock Close.
	writeMu  sync.Mutex
	writeBuf []byte

	stdin          io.WriteCloser
	closed         atomic.Bool
	exited         atomic.Bool
	stdinCloseOnce sync.Once

	lines            chan Detection
	droppedLines     atomic.Uint64
	droppedInvalidKW atomic.Uint64
	readyCh          chan struct{}
	killCh           chan struct{}
	doneCh           chan struct{}

	errMu   sync.Mutex
	waitErr error

	stderrMu   sync.Mutex
	stderrTail []string
	stderrLen  int

	// Overridable in unit tests; zero/nil uses production defaults.
	closeWait   time.Duration
	killFn      func()
	killProcFn  func() error
	killGroupFn func(pid int) error

	closeOnce sync.Once
	killOnce  sync.Once
}

type startRequest struct {
	start func() error
	reply chan error
}

// helperSpawner runs cmd.Start calls from one dedicated, long-lived OS thread.
//
// Linux's PR_SET_PDEATHSIG fires when the parent thread that called clone(2)
// exits, not when the parent process exits. Because callers may use
// runtime.LockOSThread elsewhere (causing the Go runtime to terminate retired
// OS threads), starting a helper from an arbitrary goroutine could spuriously
// SIGKILL the helper if that thread exits. Pinning one dedicated goroutine
// with runtime.LockOSThread and never unlocking or returning keeps the parent
// thread alive while helpers run.
type helperSpawner struct {
	once sync.Once
	req  chan startRequest
}

var defaultHelperSpawner helperSpawner

func (s *helperSpawner) start(fn func() error) error {
	s.once.Do(func() {
		s.req = make(chan startRequest)
		go func() {
			runtime.LockOSThread()
			// Never unlock or return so this OS thread stays alive for every
			// helper that arms PR_SET_PDEATHSIG(SIGKILL).
			for r := range s.req {
				r.reply <- r.start()
			}
		}()
	})
	reply := make(chan error, 1)
	s.req <- startRequest{start: fn, reply: reply}
	return <-reply
}

type startedCmd struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	outR  *os.File
	errR  *os.File
}

// Spawn validates cfg, verifies ExecPath and host inputs, prepares the sandbox
// mount point, and launches the standalone vendorwake-exec binary (default
// DefaultExecPath) which sets up the sandbox and execs /pryon_stream. It waits
// until the helper reports READY on stdout or exits with an error.
func Spawn(ctx context.Context, cfg Config) (*Helper, error) {
	if effectiveUID() != 0 {
		return nil, errors.New("vendor-wake sandbox requires root privileges")
	}

	execPath, err := resolveExecPath(cfg.ExecPath)
	if err != nil {
		return nil, err
	}

	cc, err := cfg.ToChildConfig()
	if err != nil {
		return nil, err
	}
	if cc.SeccompLog {
		if err := CheckSeccompLogAvailable(); err != nil {
			return nil, err
		}
	}
	if err := verifyTrustedBinary("exec binary", execPath); err != nil {
		return nil, err
	}
	if err := verifyHostInputs(cfg.Store, cc); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cc.RootDir, 0o755); err != nil {
		return nil, fmt.Errorf("create sandbox root directory %s: %w", cc.RootDir, err)
	}

	payload, err := EncodeChildConfig(cc)
	if err != nil {
		return nil, err
	}

	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	// Start the child with all optional Cloneflags namespaces (currently
	// CLONE_NEWPID so killing PID 1 tears down any descendants) and its own
	// process group. Retry without any optional flag rejected with
	// EINVAL/ENOSYS on older kernels (e.g., Echo 2/Dot 2/Dot 3).
	started, activeFlags, err := startWithOptionalCloneFlags(logger, func(flags uintptr) (startedCmd, error) {
		return startHelperCmd(execPath, payload, flags)
	})
	if err != nil {
		return nil, fmt.Errorf("start vendorwake-exec: %w", err)
	}
	usePIDNS := activeFlags&unix.CLONE_NEWPID != 0
	if usePIDNS {
		logger.Info("vendor-wake: pidns enabled")
	}

	h := &Helper{
		cmd:      started.cmd,
		logger:   logger,
		usePIDNS: usePIDNS,
		stdin:    started.stdin,
		lines:    make(chan Detection, linesChanBuffer),
		readyCh:  make(chan struct{}),
		killCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	go func() {
		defer ioWG.Done()
		defer started.outR.Close()
		h.readStdout(started.outR)
	}()
	go func() {
		defer ioWG.Done()
		defer started.errR.Close()
		h.readStderr(started.errR)
	}()
	go func() {
		// Wait for the direct child process first, then give the pipe readers a
		// bounded grace window to drain buffered output. If a stray descendant
		// still holds stdout/stderr open past pipeWaitDelay, close the read ends
		// so ioWG and doneCh always complete.
		h.markExited(started.cmd.Wait())
		ioDone := make(chan struct{})
		go func() {
			ioWG.Wait()
			close(ioDone)
		}()
		waitTimer := time.NewTimer(pipeWaitDelay)
		select {
		case <-ioDone:
			waitTimer.Stop()
		case <-waitTimer.C:
			_ = started.outR.Close()
			_ = started.errR.Close()
			<-ioDone
		}
		close(h.doneCh)
	}()

	timer := time.NewTimer(startupTimeout)
	defer timer.Stop()

	select {
	case <-h.readyCh:
		if ctx.Done() != nil {
			go func() {
				select {
				case <-ctx.Done():
					_ = h.Close()
				case <-h.doneCh:
				}
			}()
		}
		return h, nil
	case <-h.doneCh:
		return nil, h.startupError("helper exited before READY")
	case <-ctx.Done():
		_ = h.Close()
		return nil, fmt.Errorf("vendor-wake startup canceled: %w", ctx.Err())
	case <-timer.C:
		_ = h.Close()
		return nil, h.startupError("timed out waiting for READY")
	}
}

func startHelperCmd(execPath string, payload []byte, cloneFlags uintptr) (startedCmd, error) {
	cfgR, cfgW, err := os.Pipe()
	if err != nil {
		return startedCmd{}, fmt.Errorf("create config pipe: %w", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = cfgR.Close()
		_ = cfgW.Close()
		return startedCmd{}, fmt.Errorf("create stdout pipe: %w", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = cfgR.Close()
		_ = cfgW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return startedCmd{}, fmt.Errorf("create stderr pipe: %w", err)
	}

	cmd := exec.Command(execPath)
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.ExtraFiles = []*os.File{cfgR}
	cmd.Stdout = outW
	cmd.Stderr = errW
	cmd.WaitDelay = pipeWaitDelay
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:    true,
		Cloneflags: cloneFlags,
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = cfgR.Close()
		_ = cfgW.Close()
		_ = outR.Close()
		_ = outW.Close()
		_ = errR.Close()
		_ = errW.Close()
		return startedCmd{}, fmt.Errorf("create stdin pipe: %w", err)
	}

	if err := defaultHelperSpawner.start(cmd.Start); err != nil {
		_ = stdin.Close()
		_ = cfgR.Close()
		_ = cfgW.Close()
		_ = outR.Close()
		_ = outW.Close()
		_ = errR.Close()
		_ = errW.Close()
		return startedCmd{}, err
	}

	// Close child-side pipe ends in the parent so EOF propagates cleanly.
	_ = cfgR.Close()
	_ = outW.Close()
	_ = errW.Close()

	// Write the JSON config asynchronously so startup never blocks even on small pipe buffers.
	go func() {
		_, _ = cfgW.Write(payload)
		_ = cfgW.Close()
	}()

	return startedCmd{
		cmd:   cmd,
		stdin: stdin,
		outR:  outR,
		errR:  errR,
	}, nil
}

// rejectSymlinkPath runs Lstat on every path component from / down to target
// and returns an error if any component is a symlink or cannot be inspected.
func rejectSymlinkPath(target string) error {
	clean := filepath.Clean(target)
	if !filepath.IsAbs(clean) {
		return fmt.Errorf("path %q must be absolute", target)
	}
	trimmed := strings.TrimPrefix(clean, "/")
	if trimmed == "" {
		return nil
	}
	cur := "/"
	for _, part := range strings.Split(trimmed, "/") {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if err != nil {
			return fmt.Errorf("lstat %s: %w", cur, err)
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink not allowed in path %s (at %s)", clean, cur)
		}
	}
	return nil
}

// verifyTrustedBinary ensures target has no symlink components, is a regular
// file, is not writable by group or others, and is owned by root (uid 0).
func verifyTrustedBinary(label, target string) error {
	if err := rejectSymlinkPath(target); err != nil {
		return fmt.Errorf("%s %s: %w", label, target, err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(target, &st); err != nil {
		return fmt.Errorf("%s %s: %w", label, target, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return fmt.Errorf("%s %s is not a regular file", label, target)
	}
	if st.Mode&0o022 != 0 {
		return fmt.Errorf("%s %s must not be writable by group or others (mode %#o)", label, target, st.Mode&0o7777)
	}
	if st.Uid != 0 {
		return fmt.Errorf("%s %s must be owned by root (uid %d)", label, target, st.Uid)
	}
	return nil
}

// ownedNotShared is whether an adopted path belongs to the user running echod (root on a device)
// and no one else can write it, as the adopt step leaves it (0755/0644): a file another user could
// change would be code run in the helper.
func ownedNotShared(p string, fi os.FileInfo) error {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: no owner information", p)
	}
	if int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%s is owned by uid %d, not %d", p, st.Uid, os.Geteuid())
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is writable by group or others (mode %#o)", p, fi.Mode().Perm())
	}
	return nil
}

func verifyHostInputs(store string, cc ChildConfig) error {
	if err := rejectSymlinkPath(cc.StoreSystem); err != nil {
		return fmt.Errorf("adopted system directory %s: %w", cc.StoreSystem, err)
	}
	st, err := os.Lstat(cc.StoreSystem)
	if err != nil {
		return fmt.Errorf("adopted system directory %s: %w", cc.StoreSystem, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("adopted system path %s is not a directory", cc.StoreSystem)
	}
	for _, rel := range []string{"bin/linker", "lib/libpryon.so"} {
		p := filepath.Join(cc.StoreSystem, filepath.FromSlash(rel))
		if err := rejectSymlinkPath(p); err != nil {
			return fmt.Errorf("adopted %s: %w", rel, err)
		}
		fst, err := os.Lstat(p)
		if err != nil {
			return fmt.Errorf("adopted %s: %w", rel, err)
		}
		if !fst.Mode().IsRegular() {
			return fmt.Errorf("adopted %s is not a regular file", rel)
		}
		if err := ownedNotShared(p, fst); err != nil {
			return fmt.Errorf("adopted %s: %w", rel, err)
		}
	}
	if err := ownedNotShared(cc.StoreSystem, st); err != nil {
		return fmt.Errorf("adopted system directory: %w", err)
	}

	if err := verifyTrustedBinary("helper binary", cc.HelperPath); err != nil {
		return err
	}

	for _, m := range append([]string{cc.Manifest}, cc.ExtraManifests...) {
		hostManifest := filepath.Join(filepath.Clean(store), DirName, filepath.FromSlash(strings.TrimPrefix(m, "/")))
		if err := rejectSymlinkPath(hostManifest); err != nil {
			return fmt.Errorf("manifest %s (host %s): %w", m, hostManifest, err)
		}
		mst, err := os.Lstat(hostManifest)
		if err != nil {
			return fmt.Errorf("manifest %s (host %s): %w", m, hostManifest, err)
		}
		if !mst.Mode().IsRegular() {
			return fmt.Errorf("manifest %s is not a regular file", m)
		}
	}
	return nil
}

// Write encodes 16 kHz mono s16le PCM samples and writes them to the helper's stdin.
// If the helper has exited or Close has been called, Write fails rather than
// blocking indefinitely.
func (h *Helper) Write(pcm []int16) error {
	if len(pcm) == 0 {
		return nil
	}
	if h.closed.Load() {
		return errors.New("vendor-wake helper is closed")
	}

	h.writeMu.Lock()
	defer h.writeMu.Unlock()

	if h.closed.Load() {
		return errors.New("vendor-wake helper is closed")
	}
	select {
	case <-h.doneCh:
		return errors.New("vendor-wake helper has exited")
	default:
	}

	need := len(pcm) * 2
	if cap(h.writeBuf) < need {
		h.writeBuf = make([]byte, need)
	}
	buf := h.writeBuf[:need]
	for i, s := range pcm {
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(s))
	}

	// A helper that stops reading must not hold the caller (the audio path) for longer than
	// writeTimeout: the frame is dropped and ErrHelperStalled returned. A frame cut part-way would
	// leave the PCM stream off by a byte, so then the helper is stopped and must be started again.
	if d, ok := h.stdin.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = d.SetWriteDeadline(time.Now().Add(writeTimeout))
	}
	n, err := h.stdin.Write(buf)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		if n > 0 {
			h.logger.Warn("vendor-wake helper stalled part-way through a frame; stopping it", "written", n)
			go h.Close()
		}
		return ErrHelperStalled
	}
	return err
}

// writeTimeout bounds one Write to a helper that has stopped reading its stdin.
const writeTimeout = 200 * time.Millisecond

// Lines returns the channel of parsed KW detections from the helper.
// The channel closes once the helper's stdout reaches EOF.
func (h *Helper) Lines() <-chan Detection {
	return h.lines
}

// DroppedLines returns the number of KW detections dropped because no caller
// drained Lines() before its buffer filled.
func (h *Helper) DroppedLines() uint64 {
	return h.droppedLines.Load()
}

// DroppedInvalidKeywords returns the number of KW lines dropped because the
// keyword failed [A-Z0-9_]{1,32} validation.
func (h *Helper) DroppedInvalidKeywords() uint64 {
	return h.droppedInvalidKW.Load()
}

// Err returns the child process exit error once the helper has exited.
func (h *Helper) Err() error {
	h.errMu.Lock()
	defer h.errMu.Unlock()
	return h.waitErr
}

// Close closes the helper's stdin to request a clean exit, waits briefly for
// pryon_stream to flush and exit, and kills the process group if it does not
// stop in time. Close never acquires writeMu, so a helper that stops reading
// stdin cannot deadlock Close or Ctrl-C shutdown.
func (h *Helper) Close() error {
	h.closeOnce.Do(func() {
		h.closed.Store(true)
		h.closeStdin()

		wait := h.closeWait
		if wait <= 0 {
			wait = closeTimeout
		}
		timer := time.NewTimer(wait)
		defer timer.Stop()

		select {
		case <-h.doneCh:
		case <-timer.C:
			h.forceKill()
			<-h.doneCh
		}
	})
	return h.Err()
}

func (h *Helper) closeStdin() {
	h.stdinCloseOnce.Do(func() {
		if h.stdin != nil {
			_ = h.stdin.Close()
		}
	})
}

func (h *Helper) forceKill() {
	h.killOnce.Do(func() {
		close(h.killCh)
		if h.exited.Load() {
			return
		}
		if h.killFn != nil {
			h.killFn()
			return
		}
		// Prefer cmd.Process.Kill first: Go guards it against PID reuse after
		// Wait (and uses pidfd where available), and under CLONE_NEWPID killing
		// PID 1 tears down the entire PID namespace automatically.
		if h.killProcFn != nil {
			_ = h.killProcFn()
		} else if h.cmd != nil && h.cmd.Process != nil {
			_ = h.cmd.Process.Kill()
		}
		// Never signal a raw PID or process group once the waiter goroutine has
		// reaped the child, because the kernel may have already reused that PID.
		// When CLONE_NEWPID is active, killing PID 1 above already took every
		// descendant with it, so a group kill is only needed without pidns.
		if h.usePIDNS || h.exited.Load() {
			return
		}
		var pid int
		if h.cmd != nil && h.cmd.Process != nil {
			pid = h.cmd.Process.Pid
		}
		if h.killGroupFn != nil {
			_ = h.killGroupFn(pid)
			return
		}
		if pid > 0 {
			_ = unix.Kill(-pid, unix.SIGKILL)
		}
	})
}

func (h *Helper) markExited(err error) {
	h.exited.Store(true)
	h.setWaitErr(err)
}

func (h *Helper) setWaitErr(err error) {
	h.errMu.Lock()
	h.waitErr = err
	h.errMu.Unlock()
}

func (h *Helper) readStdout(r io.Reader) {
	defer close(h.lines)

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 1024), stdoutLineMax)
	ready := false
	var logged int
	logCapped := false
	var (
		restarts       uint64 // RESTART lines since the last warning
		lastRestartLog time.Time
		lastInvalidLog time.Time
	)

	canLog := func(line string) bool {
		if logCapped {
			return false
		}
		logged += len(line) + 1
		if logged > stdoutLogCapBytes {
			logCapped = true
			h.logger.Warn("vendor-wake helper stdout log cap reached; suppressing further lines")
			return false
		}
		return true
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if line == "READY" {
			h.logger.Debug("vendor-wake helper ready")
			if !ready {
				ready = true
				close(h.readyCh)
			}
			continue
		}

		det, isKW, err := ParseKWLine(line)
		if err != nil {
			if errors.Is(err, ErrInvalidKeyword) {
				// The first, then at most one per restartLogInterval with the count: a single line hid that
				// every word was being dropped (#866).
				total := h.droppedInvalidKW.Add(1)
				if now := time.Now(); lastInvalidLog.IsZero() || now.Sub(lastInvalidLog) >= restartLogInterval {
					h.logger.Warn("vendor-wake helper emitted invalid keyword; dropping line", "err", err, "dropped_total", total)
					lastInvalidLog = now
				}
				continue
			}
			if canLog(line) {
				h.logger.Warn("vendor-wake protocol parse error", "line", line, "err", err)
			}
			continue
		}
		if !isKW {
			// A rebuilt decoder hears nothing until it has enough audio again: one rebuilt every second
			// would never wake, so this is a warning, at most one per restartLogInterval (#866).
			if strings.HasPrefix(line, "RESTART ") {
				restarts++
				if now := time.Now(); lastRestartLog.IsZero() || now.Sub(lastRestartLog) >= restartLogInterval {
					h.logger.Warn("vendor-wake helper rebuilt its decoder", "line", line, "since_last_warning", restarts)
					lastRestartLog, restarts = now, 0
				}
				continue
			}
			if canLog(line) {
				h.logger.Debug("vendor-wake helper", "line", line)
			}
			continue
		}

		// Never block the stdout reader if the caller stops draining Lines().
		select {
		case h.lines <- det:
		default:
			if h.droppedLines.Add(1) == 1 {
				h.logger.Warn("vendor-wake detection channel full; dropping detections")
			}
		}
	}
	if err := scanner.Err(); err != nil {
		// A line over the limit ends the scanner, and every later detection would be lost while the
		// helper still looks alive: stop it instead, so the owner starts a fresh one.
		h.logger.Warn("vendor-wake stdout unreadable; stopping the helper", "err", err)
		go h.Close()
	}
	// Drain any remaining bytes (including after a >8 KiB line scanner error)
	// so a noisy child never wedges on a full stdout pipe.
	_, _ = io.Copy(io.Discard, r)
}

func (h *Helper) readStderr(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 1024), stderrLineMax)
	var logged int
	capped := false

	for scanner.Scan() {
		line := scanner.Text()
		if ns, ok := parseOptionalNSUnavailableLine(line); ok {
			if !capped {
				logged += len(line) + 1
				if logged > stderrLogCapBytes {
					capped = true
					h.logger.Warn("vendor-wake helper stderr log cap reached; suppressing further lines")
				} else {
					logOptionalNSUnavailable(h.logger, ns, nil)
				}
			}
			continue
		}
		h.appendStderrTail(line)

		if capped {
			continue
		}
		logged += len(line) + 1
		if logged > stderrLogCapBytes {
			capped = true
			h.logger.Warn("vendor-wake helper stderr log cap reached; suppressing further lines")
			continue
		}
		h.logger.Warn("vendor-wake helper", "stderr", line)
	}
	// Drain any remaining bytes so a noisy child never blocks on a full stderr pipe.
	_, _ = io.Copy(io.Discard, r)
}

func (h *Helper) appendStderrTail(line string) {
	h.stderrMu.Lock()
	defer h.stderrMu.Unlock()

	h.stderrTail = append(h.stderrTail, line)
	h.stderrLen += len(line) + 1
	for h.stderrLen > stderrTailCap && len(h.stderrTail) > 1 {
		h.stderrLen -= len(h.stderrTail[0]) + 1
		h.stderrTail = h.stderrTail[1:]
	}
}

func (h *Helper) startupError(reason string) error {
	h.stderrMu.Lock()
	tail := strings.Join(h.stderrTail, "; ")
	h.stderrMu.Unlock()

	waitErr := h.Err()
	switch {
	case tail != "" && waitErr != nil:
		return fmt.Errorf("vendor-wake: %s (%v): %s", reason, waitErr, tail)
	case tail != "":
		return fmt.Errorf("vendor-wake: %s: %s", reason, tail)
	case waitErr != nil:
		return fmt.Errorf("vendor-wake: %s: %w", reason, waitErr)
	default:
		return fmt.Errorf("vendor-wake: %s", reason)
	}
}
