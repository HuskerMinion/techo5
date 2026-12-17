//go:build linux

package sandbox

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	extractMemoryCgroupName = "techo5-vendorwake-extract"
	extractMemlockBytes     = 64 * 1024
	stderrHeadCap           = 2 * 1024

	// Linux waitid(2) ABI constants from <linux/wait.h> (identical across
	// amd64, arm64, and arm).
	waitidPPID    uintptr = 1          // P_PID
	waitidWExited uintptr = 0x00000004 // WEXITED
	waitidWNoWait uintptr = 0x01000000 // WNOWAIT
)

// PrepareExtractRoot creates (if absent) and verifies the empty 0555 directory
// into which the parser child chroots before touching untrusted upload bytes.
func PrepareExtractRoot(dir string) error {
	if err := checkAbsCleanPath("extract_root_dir", dir); err != nil {
		return err
	}
	if dir == "/" {
		return errors.New("extract_root_dir must not be /")
	}

	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create extract root parent %s: %w", parent, err)
	}
	if err := rejectSymlinkPath(parent); err != nil {
		return fmt.Errorf("verify extract root parent %s: %w", parent, err)
	}

	if err := os.Mkdir(dir, 0o555); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create extract root %s: %w", dir, err)
	}
	if err := rejectSymlinkPath(dir); err != nil {
		return fmt.Errorf("verify extract root %s: %w", dir, err)
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("lstat extract root %s: %w", dir, err)
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("extract root %s is not a real directory", dir)
	}
	if entries, err := os.ReadDir(dir); err != nil {
		return fmt.Errorf("read extract root %s: %w", dir, err)
	} else if len(entries) != 0 {
		return fmt.Errorf("extract root %s must be empty (has %d entries)", dir, len(entries))
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		return fmt.Errorf("chmod extract root %s: %w", dir, err)
	}
	return verifyExtractRootDir(dir)
}

func verifyExtractRootDir(dir string) error {
	if err := rejectSymlinkPath(dir); err != nil {
		return fmt.Errorf("verify extract root %s: %w", dir, err)
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("lstat extract root %s: %w", dir, err)
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("extract root %s is not a real directory", dir)
	}
	if st.Mode().Perm() != 0o555 {
		return fmt.Errorf("extract root %s mode is %#o, want 0555", dir, st.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read extract root %s: %w", dir, err)
	}
	if len(entries) != 0 {
		return fmt.Errorf("extract root %s must be empty (has %d entries)", dir, len(entries))
	}
	return nil
}

// ExtractStartConfig controls how StartExtractProcess launches vendorwake-exec extract.
type ExtractStartConfig struct {
	// ExecPath is the path to vendorwake-exec. Defaults to DefaultExecPath.
	ExecPath string
	// Args are the argv arguments passed after ExecPath (defaults to ["extract"]).
	Args []string
	// Logger receives bounded stderr output and optional-namespace messages.
	Logger *slog.Logger
	// TestSkipVerify skips root-privilege, root-ownership, and PID-namespace
	// checks for unprivileged subprocess tests. Never set in production.
	TestSkipVerify bool
}

// ExtractProcess represents a running vendorwake-exec extract child process.
type ExtractProcess struct {
	cmd      *exec.Cmd
	logger   *slog.Logger
	usePIDNS bool

	rangeFile *os.File
	outFile   *os.File
	errFile   *os.File

	stderrDone     chan struct{}
	stderrMu       sync.Mutex
	stderrHead     []string
	stderrHeadLen  int
	stderrHeadFull bool
	stderrTail     []string
	stderrLen      int

	waitOnce sync.Once
	waitErr  error
	stateMu  sync.Mutex
	exited   bool
	killOnce sync.Once

	// Test hooks (nil in production).
	testPID        int
	waitBeforeReap func(pid int) error
	waitCmd        func() error
	killProc       func() error
	killGroup      func(pid int) error
}

type extractOptionalCloneFlag struct {
	name           string
	flag           uintptr
	allowOpNotSupp bool
}

// extractOptionalCloneFlags lists optional namespaces applied at clone(2) time
// when spawning vendorwake-exec extract so every Go runtime thread in the child
// inherits private PID, NET, IPC, and UTS namespaces before execve.
var extractOptionalCloneFlags = []extractOptionalCloneFlag{
	{"pid", unix.CLONE_NEWPID, false},
	{"net", unix.CLONE_NEWNET, true},
	{"ipc", unix.CLONE_NEWIPC, false},
	{"uts", unix.CLONE_NEWUTS, false},
}

func startExtractWithOptionalCloneFlags(
	logger *slog.Logger,
	flags []extractOptionalCloneFlag,
	startOnce func(cloneFlags uintptr) (*ExtractProcess, error),
) (*ExtractProcess, uintptr, error) {
	hasOpNotSupp := func(mask uintptr) bool {
		for _, opt := range flags {
			if mask&opt.flag != 0 && opt.allowOpNotSupp {
				return true
			}
		}
		return false
	}

	allFlags := uintptr(0)
	for _, opt := range flags {
		allFlags |= opt.flag
	}

	proc, err := startOnce(allFlags)
	if err == nil || allFlags == 0 || !isOptionalNSUnavailable(err, hasOpNotSupp(allFlags)) {
		return proc, allFlags, err
	}

	// Probe subsets in decreasing cardinality (dropping 1, then 2, ..., up to n
	// flags) so we keep the largest supported namespace combination even when
	// two or more non-leading flags are unsupported on an older kernel. Check
	// hasOpNotSupp dynamically for each candidate so EOPNOTSUPP is only treated
	// as optional-NS unavailability while CLONE_NEWNET is still in the mask.
	lastErr := err
	n := len(flags)
	for drop := 1; drop <= n; drop++ {
		var (
			foundProc *ExtractProcess
			foundMask uintptr
			fatalErr  error
			fatalMask uintptr
		)
		var visit func(start, rem int, omitted uintptr) bool
		visit = func(start, rem int, omitted uintptr) bool {
			if rem == 0 {
				candidate := allFlags &^ omitted
				p, tryErr := startOnce(candidate)
				if tryErr == nil {
					foundProc = p
					foundMask = candidate
					return true
				}
				lastErr = tryErr
				if !isOptionalNSUnavailable(tryErr, hasOpNotSupp(candidate)) {
					fatalErr = tryErr
					fatalMask = candidate
					return true
				}
				return false
			}
			for i := start; i <= n-rem; i++ {
				if visit(i+1, rem-1, omitted|flags[i].flag) {
					return true
				}
			}
			return false
		}
		if visit(0, drop, 0) {
			if fatalErr != nil {
				return nil, fatalMask, fatalErr
			}
			for _, opt := range flags {
				if foundMask&opt.flag == 0 {
					logOptionalNSUnavailable(logger, opt.name, err)
				}
			}
			return foundProc, foundMask, nil
		}
	}
	return nil, 0, lastErr
}

// StartExtractProcess launches vendorwake-exec extract with an empty environment
// and ONLY the two protocol file descriptors (fd 3 bidirectional range channel,
// fd 4 child->parent output stream) plus a bounded stderr log pipe (fd 2).
func StartExtractProcess(cfg ExtractStartConfig) (*ExtractProcess, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	execPath, err := resolveExecPath(cfg.ExecPath)
	if err != nil {
		return nil, err
	}
	if !cfg.TestSkipVerify {
		if effectiveUID() != 0 {
			return nil, errors.New("vendor-wake extractor sandbox requires root privileges")
		}
		if err := verifyTrustedBinary("vendorwake-exec", execPath); err != nil {
			return nil, err
		}
	}

	args := cfg.Args
	if len(args) == 0 {
		args = []string{"extract"}
	}

	startOnce := func(cloneFlags uintptr) (*ExtractProcess, error) {
		fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			return nil, fmt.Errorf("create range socketpair: %w", err)
		}
		// Put only the parent end into non-blocking mode before os.NewFile so Go
		// registers it with the runtime netpoller (enabling SetReadDeadline and
		// immediate unblocking on Close/Kill). Leave the child end blocking.
		if err := unix.SetNonblock(fds[0], true); err != nil {
			_ = unix.Close(fds[0])
			_ = unix.Close(fds[1])
			return nil, fmt.Errorf("set nonblock on parent range socket: %w", err)
		}
		parentRange := os.NewFile(uintptr(fds[0]), "extract-range-parent")
		childRange := os.NewFile(uintptr(fds[1]), "extract-range-child")

		outR, outW, err := os.Pipe()
		if err != nil {
			_ = parentRange.Close()
			_ = childRange.Close()
			return nil, fmt.Errorf("create output pipe: %w", err)
		}
		errR, errW, err := os.Pipe()
		if err != nil {
			_ = parentRange.Close()
			_ = childRange.Close()
			_ = outR.Close()
			_ = outW.Close()
			return nil, fmt.Errorf("create stderr pipe: %w", err)
		}
		devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
		if err != nil {
			_ = parentRange.Close()
			_ = childRange.Close()
			_ = outR.Close()
			_ = outW.Close()
			_ = errR.Close()
			_ = errW.Close()
			return nil, fmt.Errorf("open %s: %w", os.DevNull, err)
		}

		cmd := exec.Command(execPath, args...)
		cmd.Env = []string{} // empty environment
		cmd.Stdin = devNull
		cmd.Stdout = devNull
		cmd.Stderr = errW
		cmd.ExtraFiles = []*os.File{childRange, outW} // fd 3 = range, fd 4 = output stream
		cmd.WaitDelay = pipeWaitDelay
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setpgid:    true,
			Cloneflags: cloneFlags,
		}

		startErr := defaultHelperSpawner.start(cmd.Start)

		// Always close child-side descriptors in parent.
		_ = devNull.Close()
		_ = childRange.Close()
		_ = outW.Close()
		_ = errW.Close()

		if startErr != nil {
			_ = parentRange.Close()
			_ = outR.Close()
			_ = errR.Close()
			return nil, startErr
		}

		proc := &ExtractProcess{
			cmd:        cmd,
			logger:     logger,
			usePIDNS:   cloneFlags&unix.CLONE_NEWPID != 0,
			rangeFile:  parentRange,
			outFile:    outR,
			errFile:    errR,
			stderrDone: make(chan struct{}),
		}
		go func() {
			defer close(proc.stderrDone)
			defer errR.Close()
			proc.readStderr(errR)
		}()
		return proc, nil
	}

	if cfg.TestSkipVerify {
		return startOnce(0)
	}

	proc, _, err := startExtractWithOptionalCloneFlags(logger, extractOptionalCloneFlags, startOnce)
	if err != nil {
		return nil, fmt.Errorf("start vendorwake-exec extract: %w", err)
	}
	return proc, nil
}

// Range returns the parent end of the bidirectional fd 3 range socketpair.
func (p *ExtractProcess) Range() *os.File { return p.rangeFile }

// Output returns the parent read end of the fd 4 output stream pipe.
func (p *ExtractProcess) Output() *os.File { return p.outFile }

// PID returns the child process ID.
func (p *ExtractProcess) PID() int {
	if p == nil {
		return 0
	}
	if p.testPID > 0 {
		return p.testPID
	}
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// extractStderrWaitDelay bounds how long ExtractProcess.Wait waits for stderr
// to reach EOF after the child exits (in case a descendant holds the write end).
// Overridden in tests.
var extractStderrWaitDelay = pipeWaitDelay

// waitUntilWaitable blocks until child pid has exited without reaping it so
// the kernel will not reuse pid/pgid before cmd.Wait() reaps the zombie.
func waitUntilWaitable(pid int) error {
	var siginfo [16]uint64 // 128-byte, 8-byte-aligned Linux siginfo_t buffer
	for {
		_, _, errno := unix.Syscall6(
			unix.SYS_WAITID,
			waitidPPID,
			uintptr(pid),
			uintptr(unsafe.Pointer(&siginfo[0])),
			waitidWExited|waitidWNoWait,
			0,
			0,
		)
		if errno == 0 {
			return nil
		}
		if errno == unix.EINTR {
			continue
		}
		return errno
	}
}

// Kill terminates the extractor child process immediately and closes protocol fds.
// Signaling is synchronized under stateMu against Wait() reaping the zombie so
// Kill never signals a reaped/reused PID or process group.
func (p *ExtractProcess) Kill() {
	if p == nil {
		return
	}
	p.killOnce.Do(func() {
		p.stateMu.Lock()
		if !p.exited {
			pid := p.PID()
			if p.usePIDNS {
				if p.killProc != nil {
					_ = p.killProc()
				} else if p.cmd != nil && p.cmd.Process != nil {
					_ = p.cmd.Process.Kill()
				}
			} else if pid > 0 {
				if p.killGroup != nil {
					_ = p.killGroup(pid)
				} else {
					_ = unix.Kill(-pid, unix.SIGKILL)
				}
				if p.killProc != nil {
					_ = p.killProc()
				} else if p.cmd != nil && p.cmd.Process != nil {
					_ = p.cmd.Process.Kill()
				}
			}
		}
		p.stateMu.Unlock()

		if p.rangeFile != nil {
			_ = p.rangeFile.Close()
		}
		if p.outFile != nil {
			_ = p.outFile.Close()
		}
	})
}

// Wait waits for the extractor child to exit and for its stderr pipe to drain
// (bounded by pipeWaitDelay in case a descendant holds stderr open).
func (p *ExtractProcess) Wait() error {
	if p == nil {
		return nil
	}
	p.waitOnce.Do(func() {
		// Wait for the child to exit WITHOUT reaping it first, then mark exited
		// under stateMu before cmd.Wait() reaps the zombie. Because a zombie's
		// PID/PGID cannot be reused until reaped, Kill() can never race with
		// Wait() to signal an unrelated recycled process group. If waitid fails
		// with an unexpected error (not ECHILD), leave p.exited=false until
		// cmd.Wait() finishes so Kill() can still terminate a live child.
		preReaped := false
		if pid := p.PID(); pid > 0 {
			var preErr error
			if p.waitBeforeReap != nil {
				preErr = p.waitBeforeReap(pid)
			} else {
				preErr = waitUntilWaitable(pid)
			}
			if preErr == nil || errors.Is(preErr, unix.ECHILD) {
				preReaped = true
			}
		}
		if preReaped {
			p.stateMu.Lock()
			p.exited = true
			p.stateMu.Unlock()
		}

		if p.waitCmd != nil {
			p.waitErr = p.waitCmd()
		} else if p.cmd != nil {
			p.waitErr = p.cmd.Wait()
		}

		if !preReaped {
			p.stateMu.Lock()
			p.exited = true
			p.stateMu.Unlock()
		}

		if p.stderrDone != nil {
			delay := extractStderrWaitDelay
			if delay <= 0 {
				delay = pipeWaitDelay
			}
			timer := time.NewTimer(delay)
			select {
			case <-p.stderrDone:
				timer.Stop()
			case <-timer.C:
				if p.errFile != nil {
					_ = p.errFile.Close()
				}
				<-p.stderrDone
			}
		}
		if p.rangeFile != nil {
			_ = p.rangeFile.Close()
		}
		if p.outFile != nil {
			_ = p.outFile.Close()
		}
	})
	return p.waitErr
}

// StderrHead returns the bounded initial stderr lines from the extractor child
// (up to ~2 KiB), preserving crash headers such as fatal runtime errors or
// signals that long stack traces would otherwise push out of StderrTail.
func (p *ExtractProcess) StderrHead() string {
	if p == nil {
		return ""
	}
	p.stderrMu.Lock()
	defer p.stderrMu.Unlock()
	return strings.Join(p.stderrHead, "; ")
}

// StderrTail returns the bounded recent stderr lines from the extractor child.
func (p *ExtractProcess) StderrTail() string {
	if p == nil {
		return ""
	}
	p.stderrMu.Lock()
	defer p.stderrMu.Unlock()
	return strings.Join(p.stderrTail, "; ")
}

func (p *ExtractProcess) readStderr(r io.Reader) {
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
					p.logger.Warn("vendor-wake extractor stderr log cap reached; suppressing further lines")
				} else {
					logOptionalNSUnavailable(p.logger, ns, nil)
				}
			}
			continue
		}
		p.recordStderrLine(line)
		if capped {
			continue
		}
		logged += len(line) + 1
		if logged > stderrLogCapBytes {
			capped = true
			p.logger.Warn("vendor-wake extractor stderr log cap reached; suppressing further lines")
			continue
		}
		p.logger.Warn("vendor-wake extractor", "stderr", line)
	}
	_, _ = io.Copy(io.Discard, r)
}

func (p *ExtractProcess) recordStderrLine(line string) {
	p.stderrMu.Lock()
	defer p.stderrMu.Unlock()

	if !p.stderrHeadFull {
		add := len(line) + 1
		if p.stderrHeadLen+add <= stderrHeadCap {
			p.stderrHead = append(p.stderrHead, line)
			p.stderrHeadLen += add
		} else {
			if len(p.stderrHead) == 0 && len(line) > 0 {
				n := min(len(line), stderrHeadCap)
				p.stderrHead = append(p.stderrHead, line[:n])
				p.stderrHeadLen = n
			}
			p.stderrHeadFull = true
		}
	}

	p.stderrTail = append(p.stderrTail, line)
	p.stderrLen += len(line) + 1
	for p.stderrLen > stderrTailCap && len(p.stderrTail) > 1 {
		p.stderrLen -= len(p.stderrTail[0]) + 1
		p.stderrTail = p.stderrTail[1:]
	}
}

// extractOps abstracts OS confinement calls so unit tests can verify step
// ordering, fail-closed behavior, and root refusal of test mode without root.
type extractOps interface {
	geteuid() int
	closeOtherFDs(keep []int) error
	joinMemoryCgroup(limit uint64) (bool, error)
	writeOOMScoreAdj(val []byte) error
	setpriority(which, who, prio int) error
	verifyExtractRoot(path string) error
	chroot(path string) error
	chdir(path string) error
	setrlimit(resource int, rlim *unix.Rlimit) error
	setgroups(gids []int) error
	setresgid(rgid, egid, sgid int) error
	setresuid(ruid, euid, suid int) error
	getuid() int
	getgid() int
	getegid() int
	prctl(option int, arg2, arg3, arg4, arg5 uintptr) error
	verifyParentAlive(parentPID int) error
	setNonblock(fd int, nonblocking bool) error
	installExtractSeccomp(goarch string) error
	writeStderr(p []byte)
	goarch() string
}

type realExtractOps struct{}

func (realExtractOps) geteuid() int                   { return unix.Geteuid() }
func (realExtractOps) closeOtherFDs(keep []int) error { return closeOtherFDs(keep) }
func (realExtractOps) joinMemoryCgroup(limit uint64) (bool, error) {
	return joinExtractMemoryCgroup(limit)
}
func (realExtractOps) writeOOMScoreAdj(val []byte) error {
	return os.WriteFile("/proc/self/oom_score_adj", val, 0)
}
func (realExtractOps) setpriority(which, who, prio int) error {
	return unix.Setpriority(which, who, prio)
}
func (realExtractOps) verifyExtractRoot(path string) error { return verifyExtractRootDir(path) }
func (realExtractOps) chroot(path string) error            { return unix.Chroot(path) }
func (realExtractOps) chdir(path string) error             { return unix.Chdir(path) }
func (realExtractOps) setrlimit(resource int, rlim *unix.Rlimit) error {
	return unix.Setrlimit(resource, rlim)
}

// Use Go's stdlib syscall credential helpers rather than golang.org/x/sys/unix
// so Linux applies setgroups, setresgid, and setresuid atomically across every
// OS thread in the Go runtime (via AllThreadsSyscall).
func (realExtractOps) setgroups(gids []int) error  { return syscall.Setgroups(gids) }
func (realExtractOps) setresgid(r, e, s int) error { return syscall.Setresgid(r, e, s) }
func (realExtractOps) setresuid(r, e, s int) error { return syscall.Setresuid(r, e, s) }
func (realExtractOps) getuid() int                 { return unix.Getuid() }
func (realExtractOps) getgid() int                 { return unix.Getgid() }
func (realExtractOps) getegid() int                { return unix.Getegid() }
func (realExtractOps) prctl(option int, a2, a3, a4, a5 uintptr) error {
	return unix.Prctl(option, a2, a3, a4, a5)
}
func (realExtractOps) verifyParentAlive(parentPID int) error {
	return verifyExtractParentAlive(parentPID)
}

// extractMaxThreads caps the extract child's threads (RLIMIT_NPROC counts them for its own uid): the
// Go runtime's few plus some blocked in system calls.
const extractMaxThreads = 32

func (realExtractOps) setNonblock(fd int, nonblocking bool) error {
	return unix.SetNonblock(fd, nonblocking)
}
func (realExtractOps) installExtractSeccomp(goarch string) error {
	return installExtractSeccompFilter(goarch)
}
func (realExtractOps) writeStderr(p []byte) { _, _ = unix.Write(2, p) }
func (realExtractOps) goarch() string       { return runtime.GOARCH }

// ConfineExtract applies all parser sandbox restrictions in the current
// vendorwake-exec extract process before any untrusted bytes are read or
// parsed. Any failure returns an error and the caller must exit without
// parsing.
func ConfineExtract(cfg ExtractSandboxConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	// Lock this goroutine to one OS thread before applying per-thread attributes
	// (PR_SET_PDEATHSIG, PR_SET_NO_NEW_PRIVS, and seccomp TSYNC which propagates
	// NO_NEW_PRIVS and the filter across all runtime threads) so the Go scheduler
	// cannot migrate across threads mid-confinement and the thread carrying
	// PR_SET_PDEATHSIG remains alive for the process lifetime.
	//
	// Process-wide optional namespaces (PID, NET, IPC, UTS) are already applied
	// at clone(2) time by StartExtractProcess before execve so every runtime
	// thread inherits them; unshare(2) is intentionally not called here because
	// it would affect only this single OS thread, not sibling Go runtime threads.
	runtime.LockOSThread()
	// Pin Go to a single OS execution processor so parsing never spawns extra
	// worker threads past the small RLIMIT_NPROC cap, and give Go a soft memory
	// limit at 3/4 of the cap. It is soft: Go collects harder near it but can go
	// over. The cap itself is the memory cgroup's limit where one is mounted, and
	// echod's watch on the child's resident size where none is (see
	// ExtractMemoryLimitBytes).
	runtime.GOMAXPROCS(1)
	if cfg.MemoryLimitBytes > 0 {
		soft := int64(cfg.MemoryLimitBytes * 3 / 4)
		if soft > 0 {
			debug.SetMemoryLimit(soft)
		}
	}
	return confineExtract(cfg, realExtractOps{})
}

func confineExtract(cfg ExtractSandboxConfig, ops extractOps) error {
	traceStep := func(name string) {
		if cfg.Trace {
			ops.writeStderr([]byte("vendor-wake-extract: " + name + " ok\n"))
		}
	}

	if cfg.TestUnprivileged {
		if ops.geteuid() == 0 {
			return errors.New("refusing --test-unprivileged when running as root")
		}
		if err := ops.closeOtherFDs([]int{0, 1, 2, ExtractRangeFD, ExtractOutFD}); err != nil {
			return fmt.Errorf("close inherited fds: %w", err)
		}
		if err := ops.prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
			return fmt.Errorf("prctl(PR_SET_DUMPABLE=0): %w", err)
		}
		for _, item := range []rlimitSpec{
			{"RLIMIT_CORE", unix.RLIMIT_CORE, unix.Rlimit{Cur: 0, Max: 0}},
			{"RLIMIT_FSIZE", unix.RLIMIT_FSIZE, unix.Rlimit{Cur: 0, Max: 0}},
		} {
			r := item.rlim
			if err := ops.setrlimit(item.res, &r); err != nil {
				return fmt.Errorf("setrlimit(%s): %w", item.name, err)
			}
		}
		if err := ops.prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0); err != nil {
			return fmt.Errorf("prctl(PR_SET_PDEATHSIG): %w", err)
		}
		if cfg.ParentPID > 0 {
			if err := ops.verifyParentAlive(cfg.ParentPID); err != nil {
				return err
			}
		}
		if err := ops.prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
			return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", err)
		}
		if err := ops.setNonblock(ExtractRangeFD, false); err != nil {
			return fmt.Errorf("set nonblock on range fd: %w", err)
		}
		if err := ops.setNonblock(ExtractOutFD, false); err != nil {
			return fmt.Errorf("set nonblock on output fd: %w", err)
		}
		traceStep("test-unprivileged")
		return nil
	}

	if ops.geteuid() != 0 {
		return errors.New("vendorwake-exec extract requires root privileges for sandbox confinement")
	}

	// 1. Close every file descriptor except 0, 1, 2, 3 (range), and 4 (output),
	// keeping only the Go runtime's positively identified Linux netpoll
	// descriptors (exact one eventpoll and at most one watched eventfd).
	if err := ops.closeOtherFDs([]int{0, 1, 2, ExtractRangeFD, ExtractOutFD}); err != nil {
		return fmt.Errorf("close inherited fds: %w", err)
	}
	traceStep("close-fds")

	// 2. Mark OOM killer preference and lower CPU priority for the entire
	// process group while /proc is visible.
	if err := ops.writeOOMScoreAdj([]byte("1000\n")); err != nil {
		return fmt.Errorf("write /proc/self/oom_score_adj: %w", err)
	}
	if err := ops.setpriority(unix.PRIO_PGRP, 0, helperNiceLevel); err != nil {
		return fmt.Errorf("setpriority(nice=%d): %w", helperNiceLevel, err)
	}
	traceStep("oom-nice")

	// 3. Join a memory cgroup (capped by cfg.MemoryLimitBytes) when a memory
	// hierarchy is mounted. We intentionally do NOT call unshare(2) for any
	// namespace inside this already multi-threaded Go child: unshare(2) only
	// isolates the calling OS thread (not sibling Go runtime threads), and
	// CLONE_NEWNS also implies CLONE_FS which would prevent chroot below from
	// confining sibling threads. Process-wide optional namespaces (PID, NET,
	// IPC, UTS) are applied at clone(2) time by StartExtractProcess before execve.
	memcgOK, err := ops.joinMemoryCgroup(cfg.MemoryLimitBytes)
	if err != nil {
		return fmt.Errorf("memory cgroup: %w", err)
	}
	if !memcgOK {
		ops.writeStderr([]byte("vendor-wake-extract: memory cgroup unavailable; falling back to RLIMIT_AS\n"))
	}
	traceStep("memcg")

	// 4. Verify and chroot into the empty 0555 directory prepared by the parent,
	// then chdir /. Because all Go threads share fs_struct (CLONE_FS), this
	// confines every thread.
	if err := ops.verifyExtractRoot(cfg.RootDir); err != nil {
		return err
	}
	if err := ops.chroot(cfg.RootDir); err != nil {
		return fmt.Errorf("chroot(%s): %w", cfg.RootDir, err)
	}
	if err := ops.chdir("/"); err != nil {
		return fmt.Errorf("chdir(/): %w", err)
	}
	traceStep("chroot")

	// 6. Disable ptrace/core dumps via PR_SET_DUMPABLE=0.
	if err := ops.prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_DUMPABLE=0): %w", err)
	}
	traceStep("dumpable")

	// 7. Apply resource limits before dropping privileges.
	limits := []rlimitSpec{
		{"RLIMIT_NOFILE", unix.RLIMIT_NOFILE, unix.Rlimit{Cur: ExtractNofileLimit, Max: ExtractNofileLimit}},
		{"RLIMIT_FSIZE", unix.RLIMIT_FSIZE, unix.Rlimit{Cur: 0, Max: 0}},
		{"RLIMIT_CORE", unix.RLIMIT_CORE, unix.Rlimit{Cur: 0, Max: 0}},
		{"RLIMIT_RTPRIO", unix.RLIMIT_RTPRIO, unix.Rlimit{Cur: 0, Max: 0}},
		{"RLIMIT_NICE", unix.RLIMIT_NICE, unix.Rlimit{Cur: 0, Max: 0}},
		{"RLIMIT_MEMLOCK", unix.RLIMIT_MEMLOCK, unix.Rlimit{Cur: extractMemlockBytes, Max: extractMemlockBytes}},
	}
	if !memcgOK && cfg.MemoryLimitBytes > 0 {
		// Address space, not memory in use: see ExtractAddressSpaceFactor. With no
		// memory cgroup, memory in use is kept to the cap by echod (upload/memwatch.go).
		as := cfg.MemoryLimitBytes * ExtractAddressSpaceFactor
		limits = append(limits, rlimitSpec{
			name: "RLIMIT_AS",
			res:  unix.RLIMIT_AS,
			rlim: unix.Rlimit{Cur: as, Max: as},
		})
	}
	for _, item := range limits {
		r := item.rlim
		if err := ops.setrlimit(item.res, &r); err != nil {
			return fmt.Errorf("setrlimit(%s): %w", item.name, err)
		}
	}
	traceStep("rlimits")

	// 8. Drop supplementary groups, GID, and UID across all Go threads via
	// setgroups(0) + setresgid + setresuid, then verify every ID.
	if err := ops.setgroups([]int{}); err != nil {
		return fmt.Errorf("setgroups(empty): %w", err)
	}
	if err := ops.setresgid(cfg.GID, cfg.GID, cfg.GID); err != nil {
		return fmt.Errorf("setresgid(%d): %w", cfg.GID, err)
	}
	if err := ops.setresuid(cfg.UID, cfg.UID, cfg.UID); err != nil {
		return fmt.Errorf("setresuid(%d): %w", cfg.UID, err)
	}
	if got := ops.getuid(); got != cfg.UID {
		return fmt.Errorf("uid verification failed: got %d, want %d", got, cfg.UID)
	}
	if got := ops.geteuid(); got != cfg.UID {
		return fmt.Errorf("euid verification failed: got %d, want %d", got, cfg.UID)
	}
	if got := ops.getgid(); got != cfg.GID {
		return fmt.Errorf("gid verification failed: got %d, want %d", got, cfg.GID)
	}
	if got := ops.getegid(); got != cfg.GID {
		return fmt.Errorf("egid verification failed: got %d, want %d", got, cfg.GID)
	}
	traceStep("drop-privs")

	// 9. Re-assert PR_SET_DUMPABLE=0 (credential changes may reset it) and arm
	// PR_SET_PDEATHSIG(SIGKILL) after credential drop, then verify parent alive.
	if err := ops.prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_DUMPABLE=0 post-setuid): %w", err)
	}
	if err := ops.prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_PDEATHSIG): %w", err)
	}
	if err := ops.verifyParentAlive(cfg.ParentPID); err != nil {
		return err
	}
	traceStep("pdeathsig")

	// 10. Keep protocol fds 3 and 4 blocking: reads and writes on them are plain blocking system
	// calls, which need no poller (the poller did not take them, and a non-blocking fd outside it reads
	// EAGAIN). A blocking call may need the runtime to start another thread, so RLIMIT_NPROC is a small
	// cap rather than 0; seccomp allows clone with thread flags only, never a new process.
	if err := ops.setNonblock(ExtractRangeFD, false); err != nil {
		return fmt.Errorf("set nonblock on range fd: %w", err)
	}
	if err := ops.setNonblock(ExtractOutFD, false); err != nil {
		return fmt.Errorf("set nonblock on output fd: %w", err)
	}
	nproc := unix.Rlimit{Cur: extractMaxThreads, Max: extractMaxThreads}
	if err := ops.setrlimit(unix.RLIMIT_NPROC, &nproc); err != nil {
		return fmt.Errorf("setrlimit(RLIMIT_NPROC): %w", err)
	}
	traceStep("nproc")

	// 11. Set PR_SET_NO_NEW_PRIVS and install the multi-thread seccomp filter
	// across all runtime threads atomically (SECCOMP_FILTER_FLAG_TSYNC).
	if err := ops.prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", err)
	}
	if err := ops.installExtractSeccomp(ops.goarch()); err != nil {
		return err
	}
	traceStep("seccomp")
	return nil
}

const (
	eventpollReadlinkTarget = "anon_inode:[eventpoll]"
	eventfdReadlinkTarget   = "anon_inode:[eventfd]"
)

type closeOtherFDsDeps struct {
	openProbe  func() (readFD, writeFD int, closeFn func() error, err error)
	openFDDir  func() (names []string, dirFD int, closeFn func() error, err error)
	readlink   func(fd int) (string, error)
	getFDFlags func(fd int) (int, error)
	readFDInfo func(fd int) (string, error)
	closeFD    func(fd int) error
}

// closeOtherFDs closes every open descriptor except those in keep and the Go
// runtime's own Linux netpoller descriptors (exact one eventpoll and at most
// one eventfd), positively identified via a temporary non-blocking probe pipe
// registered with Go's netpoller and inspected through /proc/self/fdinfo/<fd>.
// Any inherited or extra eventpoll/eventfd is closed, and any failure to
// inspect or positively identify the runtime's descriptors fails closed.
func closeOtherFDs(keep []int) error {
	return closeOtherFDsWith(keep, closeOtherFDsDeps{
		openProbe:  openNetpollProbe,
		openFDDir:  openProcSelfFDDir,
		readlink:   readlinkProcSelfFD,
		getFDFlags: getFDFlagsProcSelf,
		readFDInfo: readProcSelfFDInfo,
		closeFD:    unix.Close,
	})
}

func openNetpollProbe() (int, int, func() error, error) {
	var p [2]int
	if err := unix.Pipe2(p[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
		return -1, -1, nil, fmt.Errorf("create netpoll probe pipe: %w", err)
	}
	// Wrapping the non-blocking pipe read end with os.NewFile initializes Go's
	// Linux epoll netpoller (if not already running) and registers p[0] via
	// epoll_ctl(epfd, EPOLL_CTL_ADD, p[0], ...).
	probeR := os.NewFile(uintptr(p[0]), "netpoll-probe")
	if probeR == nil {
		_ = unix.Close(p[0])
		_ = unix.Close(p[1])
		return -1, -1, nil, errors.New("register netpoll probe pipe: os.NewFile returned nil")
	}
	// Verify p[0] is registered with Go's runtime netpoller (SetReadDeadline
	// returns os.ErrNoDeadline when the file is not pollable).
	if err := probeR.SetReadDeadline(time.Time{}); err != nil {
		_ = probeR.Close()
		_ = unix.Close(p[1])
		return -1, -1, nil, fmt.Errorf("verify netpoll probe registration: %w", err)
	}
	closeFn := func() error {
		// probeR.Close unregisters p[0] from Go's epoll instance and closes p[0].
		errR := probeR.Close()
		errW := unix.Close(p[1])
		if errW != nil && errors.Is(errW, unix.EBADF) {
			errW = nil
		}
		if errR != nil {
			return errR
		}
		return errW
	}
	return p[0], p[1], closeFn, nil
}

func openProcSelfFDDir() ([]string, int, func() error, error) {
	// Open and scan /proc/self/fd with raw syscalls and keep dirFD open until
	// the caller finishes both scanning and closing so dirFD cannot be reused
	// during the close pass.
	var dirFD int
	for {
		var err error
		dirFD, err = unix.Open("/proc/self/fd", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err == nil {
			break
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return nil, -1, nil, err
	}

	var names []string
	buf := make([]byte, 8192)
	for {
		n, err := syscall.ReadDirent(dirFD, buf)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			_ = unix.Close(dirFD)
			return nil, -1, nil, err
		}
		if n <= 0 {
			break
		}
		_, _, names = syscall.ParseDirent(buf[:n], -1, names)
	}
	closeFn := func() error {
		return unix.Close(dirFD)
	}
	return names, dirFD, closeFn, nil
}

func readlinkProcSelfFD(fd int) (string, error) {
	return os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
}

func getFDFlagsProcSelf(fd int) (int, error) {
	return unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
}

func readProcSelfFDInfo(fd int) (string, error) {
	path := "/proc/self/fdinfo/" + strconv.Itoa(fd)
	var infoFD int
	for {
		var err error
		infoFD, err = unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err == nil {
			break
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return "", err
	}

	const maxFDInfoBytes = 64 * 1024
	var out []byte
	buf := make([]byte, 4096)
	var readErr error
	for {
		n, err := unix.Read(infoFD, buf)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			readErr = err
			break
		}
		if n == 0 {
			break
		}
		if len(out)+n > maxFDInfoBytes {
			readErr = fmt.Errorf("fdinfo for fd %d exceeds %d bytes", fd, maxFDInfoBytes)
			break
		}
		out = append(out, buf[:n]...)
	}
	closeErr := unix.Close(infoFD)
	if readErr != nil {
		return "", readErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return string(out), nil
}

func parseEventpollTFDs(fdinfo string) ([]int, error) {
	var tfds []int
	for _, line := range strings.Split(fdinfo, "\n") {
		trimmed := strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(trimmed, "tfd:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return nil, fmt.Errorf("malformed tfd line %q", trimmed)
		}
		tfd, err := strconv.Atoi(fields[0])
		if err != nil || tfd < 0 {
			return nil, fmt.Errorf("invalid tfd %q in fdinfo", fields[0])
		}
		tfds = append(tfds, tfd)
	}
	return tfds, nil
}

func closeOtherFDsWith(keep []int, deps closeOtherFDsDeps) error {
	keepSet := make(map[int]bool, len(keep))
	for _, fd := range keep {
		keepSet[fd] = true
	}

	probeReadFD, probeWriteFD, closeProbe, err := deps.openProbe()
	if err != nil {
		return fmt.Errorf("probe Go runtime netpoller: %w", err)
	}
	probeClosed := false
	defer func() {
		if !probeClosed && closeProbe != nil {
			_ = closeProbe()
		}
	}()
	if probeReadFD < 0 {
		return fmt.Errorf("invalid netpoll probe read fd %d", probeReadFD)
	}

	names, dirFD, closeDir, err := deps.openFDDir()
	if err != nil {
		return fmt.Errorf("read /proc/self/fd: %w", err)
	}
	dirClosed := false
	defer func() {
		if !dirClosed && closeDir != nil {
			_ = closeDir()
		}
	}()

	type epollCandidate struct {
		fd   int
		tfds []int
	}

	var (
		toClose           []int
		epollCandidates   []epollCandidate
		cloexecEventFDs   = make(map[int]bool)
		cloexecEventOrder []int
		seenFDs           = make(map[int]bool, len(names))
	)

	for _, n := range names {
		fd, err := strconv.Atoi(n)
		if err != nil || fd < 0 {
			return fmt.Errorf("unexpected /proc/self/fd entry %q", n)
		}
		if seenFDs[fd] {
			continue
		}
		seenFDs[fd] = true
		if fd == dirFD || fd == probeReadFD || fd == probeWriteFD || keepSet[fd] {
			continue
		}
		target, err := deps.readlink(fd)
		if err != nil {
			if errors.Is(err, unix.ENOENT) || errors.Is(err, os.ErrNotExist) {
				// Descriptor was closed between ReadDirent and readlink.
				continue
			}
			return fmt.Errorf("readlink /proc/self/fd/%d: %w", fd, err)
		}

		switch target {
		case eventpollReadlinkTarget:
			flags, err := deps.getFDFlags(fd)
			if err != nil {
				if errors.Is(err, unix.EBADF) {
					continue
				}
				return fmt.Errorf("fcntl(F_GETFD) on fd %d: %w", fd, err)
			}
			if flags&unix.FD_CLOEXEC == 0 {
				// Inherited across execve; Go's runtime always sets EPOLL_CLOEXEC.
				toClose = append(toClose, fd)
				continue
			}
			info, err := deps.readFDInfo(fd)
			if err != nil {
				return fmt.Errorf("read /proc/self/fdinfo/%d: %w", fd, err)
			}
			tfds, err := parseEventpollTFDs(info)
			if err != nil {
				return fmt.Errorf("parse /proc/self/fdinfo/%d: %w", fd, err)
			}
			epollCandidates = append(epollCandidates, epollCandidate{fd: fd, tfds: tfds})

		case eventfdReadlinkTarget:
			flags, err := deps.getFDFlags(fd)
			if err != nil {
				if errors.Is(err, unix.EBADF) {
					continue
				}
				return fmt.Errorf("fcntl(F_GETFD) on fd %d: %w", fd, err)
			}
			if flags&unix.FD_CLOEXEC == 0 {
				// Inherited across execve; Go's runtime always sets EFD_CLOEXEC.
				toClose = append(toClose, fd)
				continue
			}
			cloexecEventFDs[fd] = true
			cloexecEventOrder = append(cloexecEventOrder, fd)

		default:
			toClose = append(toClose, fd)
		}
	}

	// Positively identify Go's single runtime eventpoll fd (the CLOEXEC epoll
	// instance watching our freshly registered probe pipe read end) and at most
	// one CLOEXEC eventfd watched by it. Any other eventpoll or eventfd is
	// closed; missing, ambiguous, or unexpected watched fds fail closed.
	runtimeEpollFD := -1
	runtimeEventFD := -1
	for _, cand := range epollCandidates {
		watchesProbe := false
		for _, tfd := range cand.tfds {
			if tfd == probeReadFD {
				watchesProbe = true
				break
			}
		}
		if !watchesProbe {
			toClose = append(toClose, cand.fd)
			continue
		}
		if runtimeEpollFD != -1 {
			return fmt.Errorf("ambiguous runtime eventpoll fds %d and %d both watch probe fd %d", runtimeEpollFD, cand.fd, probeReadFD)
		}
		matchedEventFD := -1
		for _, tfd := range cand.tfds {
			if tfd == probeReadFD || keepSet[tfd] {
				continue
			}
			if cloexecEventFDs[tfd] {
				if matchedEventFD != -1 && matchedEventFD != tfd {
					return fmt.Errorf("runtime eventpoll fd %d watches multiple eventfds (%d and %d)", cand.fd, matchedEventFD, tfd)
				}
				matchedEventFD = tfd
				continue
			}
			return fmt.Errorf("runtime eventpoll fd %d watches unexpected tfd %d", cand.fd, tfd)
		}
		runtimeEpollFD = cand.fd
		runtimeEventFD = matchedEventFD
	}
	if runtimeEpollFD == -1 {
		return fmt.Errorf("could not positively identify Go runtime eventpoll fd (probe fd %d not watched)", probeReadFD)
	}
	for _, evfd := range cloexecEventOrder {
		if evfd != runtimeEventFD {
			toClose = append(toClose, evfd)
		}
	}

	// Close every non-kept, non-runtime fd while dirFD is still open so dirFD
	// cannot be reused during the close pass.
	for _, fd := range toClose {
		if err := deps.closeFD(fd); err != nil && !errors.Is(err, unix.EBADF) {
			return fmt.Errorf("close fd %d: %w", fd, err)
		}
	}

	// Close the temporary probe pipe (unregistering probeReadFD from Go's
	// epoll instance) and close dirFD last.
	var probeErr error
	if closeProbe != nil {
		probeErr = closeProbe()
	}
	probeClosed = true

	var dirErr error
	if closeDir != nil {
		dirErr = closeDir()
	}
	dirClosed = true

	if probeErr != nil {
		return fmt.Errorf("close netpoll probe pipe: %w", probeErr)
	}
	if dirErr != nil {
		return fmt.Errorf("close /proc/self/fd: %w", dirErr)
	}
	return nil
}

func verifyExtractParentAlive(parentPID int) error {
	// Inside CLONE_NEWPID, this process is PID 1 and getppid() is 0. Probe the
	// inherited range socketpair (fd 3) for HUP/ERR/NVAL instead of stdin
	// (which is /dev/null for the extractor).
	if unix.Getpid() == 1 {
		fds := []unix.PollFd{{Fd: ExtractRangeFD, Events: unix.POLLIN}}
		n, err := unix.Poll(fds, 0)
		if err != nil && !errors.Is(err, unix.EINTR) {
			return fmt.Errorf("poll range fd for parent liveness: %w", err)
		}
		if n > 0 && fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0 {
			return errors.New("parent exited before extractor confinement completed (range channel closed)")
		}
		return nil
	}
	if got := unix.Getppid(); got != parentPID {
		return fmt.Errorf("parent exited before extractor confinement completed (ppid=%d, want %d)", got, parentPID)
	}
	return nil
}

// joinExtractMemoryCgroup places this process into a dedicated memory cgroup
// with the given byte limit when either a cgroup v2 hierarchy (with memory
// enabled) or a cgroup v1 memory hierarchy is already mounted. Returns (false,
// nil) when no memory cgroup hierarchy is mounted so the caller falls back to
// RLIMIT_AS.
func joinExtractMemoryCgroup(limit uint64) (bool, error) {
	if !memoryControllerEnabled() {
		return false, nil
	}
	if base := memoryHierarchyV2(); base != "" {
		if err := enterMemoryCgroupV2(filepath.Join(base, extractMemoryCgroupName), limit); err != nil {
			return false, err
		}
		return true, nil
	}
	if base := memoryHierarchy(); base != "" {
		if err := enterMemoryCgroup(filepath.Join(base, extractMemoryCgroupName), limit); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func memoryHierarchyV2() string {
	b, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 || f[2] != "cgroup2" {
			continue
		}
		base := f[1]
		ctrl, err := os.ReadFile(filepath.Join(base, "cgroup.controllers"))
		if err != nil {
			continue
		}
		hasController := false
		for _, tok := range strings.Fields(string(ctrl)) {
			if tok == "memory" {
				hasController = true
				break
			}
		}
		if !hasController {
			continue
		}
		// Verify memory is delegated to child cgroups (or can be enabled).
		if subtreeHasMemory(base) {
			return base
		}
		if err := writeExisting(filepath.Join(base, "cgroup.subtree_control"), "+memory"); err == nil && subtreeHasMemory(base) {
			return base
		}
	}
	return ""
}

func subtreeHasMemory(base string) bool {
	data, err := os.ReadFile(filepath.Join(base, "cgroup.subtree_control"))
	if err != nil {
		return false
	}
	for _, tok := range strings.Fields(string(data)) {
		if tok == "memory" {
			return true
		}
	}
	return false
}

func enterMemoryCgroupV2(dir string, limit uint64) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if st, err := os.Lstat(dir); err != nil {
		return err
	} else if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	v := strconv.FormatUint(limit, 10)
	if err := writeExisting(filepath.Join(dir, "memory.max"), v); err != nil {
		return fmt.Errorf("memory.max: %w", err)
	}
	if err := writeExisting(filepath.Join(dir, "memory.swap.max"), "0"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("memory.swap.max: %w", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "memory.max"))
	if err != nil {
		return err
	}
	if n, err := strconv.ParseUint(strings.TrimSpace(string(got)), 10, 64); err != nil || n == 0 || n > limit {
		return fmt.Errorf("memory.max reads back %q, want at most %d", strings.TrimSpace(string(got)), limit)
	}
	if err := writeExisting(filepath.Join(dir, "cgroup.procs"), strconv.Itoa(unix.Getpid())); err != nil {
		return fmt.Errorf("cgroup.procs: %w", err)
	}
	return nil
}
