//go:build linux

package sandbox

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type fakeExtractOps struct {
	euid          int
	uid           int
	gid           int
	egid          int
	arch          string
	memcgOK       bool
	memcgErr      error
	verifyRootErr error
	chrootErr     error
	seccompErr    error
	parentErr     error
	steps         []string
	rlimits       map[int]unix.Rlimit
	stderrLines   []string
	seccompCalled bool
}

func newFakeExtractOps() *fakeExtractOps {
	return &fakeExtractOps{
		euid:    0,
		uid:     0,
		gid:     0,
		egid:    0,
		arch:    "arm64",
		memcgOK: true,
		rlimits: make(map[int]unix.Rlimit),
	}
}

func (f *fakeExtractOps) geteuid() int { return f.euid }
func (f *fakeExtractOps) closeOtherFDs(keep []int) error {
	f.steps = append(f.steps, "close-fds")
	return nil
}
func (f *fakeExtractOps) joinMemoryCgroup(limit uint64) (bool, error) {
	f.steps = append(f.steps, "memcg")
	return f.memcgOK, f.memcgErr
}
func (f *fakeExtractOps) writeOOMScoreAdj(val []byte) error {
	f.steps = append(f.steps, "oom")
	return nil
}
func (f *fakeExtractOps) setpriority(which, who, prio int) error {
	f.steps = append(f.steps, "nice")
	return nil
}
func (f *fakeExtractOps) verifyExtractRoot(path string) error {
	f.steps = append(f.steps, "verify-root:"+path)
	return f.verifyRootErr
}
func (f *fakeExtractOps) chroot(path string) error {
	f.steps = append(f.steps, "chroot:"+path)
	return f.chrootErr
}
func (f *fakeExtractOps) chdir(path string) error {
	f.steps = append(f.steps, "chdir:"+path)
	return nil
}
func (f *fakeExtractOps) setrlimit(resource int, rlim *unix.Rlimit) error {
	f.steps = append(f.steps, "rlimit")
	f.rlimits[resource] = *rlim
	return nil
}
func (f *fakeExtractOps) setgroups(gids []int) error {
	f.steps = append(f.steps, "setgroups")
	return nil
}
func (f *fakeExtractOps) setresgid(r, e, s int) error {
	f.steps = append(f.steps, "setresgid")
	f.gid = r
	f.egid = e
	return nil
}
func (f *fakeExtractOps) setresuid(r, e, s int) error {
	f.steps = append(f.steps, "setresuid")
	f.uid = r
	f.euid = e
	return nil
}
func (f *fakeExtractOps) getuid() int  { return f.uid }
func (f *fakeExtractOps) getgid() int  { return f.gid }
func (f *fakeExtractOps) getegid() int { return f.egid }
func (f *fakeExtractOps) prctl(option int, a2, a3, a4, a5 uintptr) error {
	f.steps = append(f.steps, "prctl")
	return nil
}
func (f *fakeExtractOps) verifyParentAlive(parentPID int) error {
	f.steps = append(f.steps, "parent-alive")
	return f.parentErr
}
func (f *fakeExtractOps) setNonblock(fd int, nonblocking bool) error {
	f.steps = append(f.steps, "nonblock")
	return nil
}
func (f *fakeExtractOps) installExtractSeccomp(goarch string) error {
	f.steps = append(f.steps, "seccomp:"+goarch)
	f.seccompCalled = true
	return f.seccompErr
}
func (f *fakeExtractOps) writeStderr(p []byte) {
	f.stderrLines = append(f.stderrLines, strings.TrimSpace(string(p)))
}
func (f *fakeExtractOps) goarch() string { return f.arch }

func TestConfineExtractProductionOrderAndLimits(t *testing.T) {
	ops := newFakeExtractOps()
	ops.memcgOK = false // exercise RLIMIT_AS fallback
	cfg := ExtractSandboxConfig{
		RootDir:          DefaultExtractRootDir,
		UID:              ExtractUID,
		GID:              ExtractGID,
		ParentPID:        100,
		MemoryLimitBytes: ExtractMemoryLimitBytes,
	}
	if err := confineExtract(cfg, ops); err != nil {
		t.Fatalf("confineExtract: %v", err)
	}
	if !ops.seccompCalled {
		t.Fatalf("expected seccomp to be installed")
	}
	if ops.uid != ExtractUID || ops.euid != ExtractUID || ops.gid != ExtractGID || ops.egid != ExtractGID {
		t.Fatalf("credentials not dropped: uid=%d euid=%d gid=%d egid=%d", ops.uid, ops.euid, ops.gid, ops.egid)
	}
	if got := ops.rlimits[unix.RLIMIT_NOFILE].Cur; got != ExtractNofileLimit {
		t.Errorf("RLIMIT_NOFILE = %d, want %d", got, ExtractNofileLimit)
	}
	if got := ops.rlimits[unix.RLIMIT_FSIZE].Cur; got != 0 {
		t.Errorf("RLIMIT_FSIZE = %d, want 0", got)
	}
	if got := ops.rlimits[unix.RLIMIT_CORE].Cur; got != 0 {
		t.Errorf("RLIMIT_CORE = %d, want 0", got)
	}
	if got := ops.rlimits[unix.RLIMIT_NPROC].Cur; got != extractMaxThreads {
		t.Errorf("RLIMIT_NPROC = %d, want %d", got, extractMaxThreads)
	}
	if got := ops.rlimits[unix.RLIMIT_AS].Cur; got != ExtractMemoryLimitBytes*ExtractAddressSpaceFactor {
		t.Errorf("RLIMIT_AS = %d, want %d", got, ExtractMemoryLimitBytes*ExtractAddressSpaceFactor)
	}
	for _, step := range ops.steps {
		if step == "unshare" {
			t.Fatalf("confineExtract must not call per-thread unshare inside the multi-threaded Go child: steps=%v", ops.steps)
		}
	}
}

func TestConfineExtractFailClosed(t *testing.T) {
	baseCfg := ExtractSandboxConfig{
		RootDir:          DefaultExtractRootDir,
		UID:              ExtractUID,
		GID:              ExtractGID,
		ParentPID:        100,
		MemoryLimitBytes: ExtractMemoryLimitBytes,
	}

	t.Run("non_root_rejected", func(t *testing.T) {
		ops := newFakeExtractOps()
		ops.euid = 1000
		if err := confineExtract(baseCfg, ops); err == nil {
			t.Fatalf("expected error for non-root in production mode")
		}
		if ops.seccompCalled {
			t.Fatalf("seccomp must not run after earlier failure")
		}
	})

	t.Run("test_unprivileged_refused_as_root", func(t *testing.T) {
		ops := newFakeExtractOps()
		ops.euid = 0
		cfg := ExtractSandboxConfig{TestUnprivileged: true}
		if err := confineExtract(cfg, ops); err == nil {
			t.Fatalf("expected TestUnprivileged to be refused when euid == 0")
		}
	})

	t.Run("bad_root_fails_closed", func(t *testing.T) {
		ops := newFakeExtractOps()
		ops.verifyRootErr = errors.New("extract root must be empty")
		if err := confineExtract(baseCfg, ops); err == nil {
			t.Fatalf("expected invalid extract root to fail closed")
		}
		if ops.seccompCalled {
			t.Fatalf("seccomp must not run after extract root verification failure")
		}
	})

	t.Run("chroot_failure_fails_closed", func(t *testing.T) {
		ops := newFakeExtractOps()
		ops.chrootErr = errors.New("chroot denied")
		if err := confineExtract(baseCfg, ops); err == nil {
			t.Fatalf("expected chroot error to fail closed")
		}
	})

	t.Run("seccomp_failure_fails_closed", func(t *testing.T) {
		ops := newFakeExtractOps()
		ops.seccompErr = errors.New("seccomp failed")
		if err := confineExtract(baseCfg, ops); err == nil {
			t.Fatalf("expected seccomp error to fail closed")
		}
	})
}

func TestPrepareExtractRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "vw-extract-root")
	if err := PrepareExtractRoot(root); err != nil {
		t.Fatalf("PrepareExtractRoot: %v", err)
	}
	st, err := os.Lstat(root)
	if err != nil {
		t.Fatalf("lstat: %v", err)
	}
	if !st.IsDir() || st.Mode().Perm() != 0o555 {
		t.Fatalf("mode = %v, want dir 0555", st.Mode())
	}

	// Restore writable permission so TempDir cleanup can remove it on non-root runs.
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })

	// Non-empty directory must be rejected.
	nonEmpty := filepath.Join(base, "nonempty")
	if err := os.Mkdir(nonEmpty, 0o755); err != nil {
		t.Fatalf("mkdir nonempty: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "junk"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write junk: %v", err)
	}
	if err := PrepareExtractRoot(nonEmpty); err == nil {
		t.Fatalf("expected non-empty extract root to be rejected")
	}
}

func TestStartExtractWithOptionalCloneFlags(t *testing.T) {
	logger := slog.Default()
	allWant := uintptr(unix.CLONE_NEWPID | unix.CLONE_NEWNET | unix.CLONE_NEWIPC | unix.CLONE_NEWUTS)

	t.Run("all_supported", func(t *testing.T) {
		var tried []uintptr
		proc, gotFlags, err := startExtractWithOptionalCloneFlags(logger, extractOptionalCloneFlags, func(flags uintptr) (*ExtractProcess, error) {
			tried = append(tried, flags)
			return &ExtractProcess{}, nil
		})
		if err != nil || proc == nil {
			t.Fatalf("got (%v, %v), want process and nil err", proc, err)
		}
		if gotFlags != allWant || len(tried) != 1 || tried[0] != allWant {
			t.Fatalf("gotFlags=0x%x tried=%v, want single attempt with 0x%x", gotFlags, tried, allWant)
		}
	})

	t.Run("single_unsupported_drops_only_that_flag", func(t *testing.T) {
		_, gotFlags, err := startExtractWithOptionalCloneFlags(logger, extractOptionalCloneFlags, func(flags uintptr) (*ExtractProcess, error) {
			if flags&unix.CLONE_NEWNET != 0 {
				return nil, unix.EOPNOTSUPP
			}
			return &ExtractProcess{}, nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := allWant &^ unix.CLONE_NEWNET
		if gotFlags != want {
			t.Fatalf("gotFlags=0x%x, want 0x%x (PID|IPC|UTS preserved)", gotFlags, want)
		}
	})

	t.Run("multiple_unsupported_peels_cleanly", func(t *testing.T) {
		_, gotFlags, err := startExtractWithOptionalCloneFlags(logger, extractOptionalCloneFlags, func(flags uintptr) (*ExtractProcess, error) {
			if flags&(unix.CLONE_NEWPID|unix.CLONE_NEWNET) != 0 {
				return nil, unix.ENOSYS
			}
			return &ExtractProcess{}, nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := uintptr(unix.CLONE_NEWIPC | unix.CLONE_NEWUTS)
		if gotFlags != want {
			t.Fatalf("gotFlags=0x%x, want 0x%x", gotFlags, want)
		}
	})

	t.Run("two_non_leading_unsupported_preserves_supported", func(t *testing.T) {
		// When PID and UTS are unsupported, NET and IPC must both be preserved
		// (a naive linear peel would have dropped NET and IPC before reaching UTS).
		_, gotFlags, err := startExtractWithOptionalCloneFlags(logger, extractOptionalCloneFlags, func(flags uintptr) (*ExtractProcess, error) {
			if flags&(unix.CLONE_NEWPID|unix.CLONE_NEWUTS) != 0 {
				return nil, unix.ENOSYS
			}
			return &ExtractProcess{}, nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := uintptr(unix.CLONE_NEWNET | unix.CLONE_NEWIPC)
		if gotFlags != want {
			t.Fatalf("gotFlags=0x%x, want 0x%x (NET|IPC preserved)", gotFlags, want)
		}
	})

	t.Run("eopnotsupp_without_net_fails_closed", func(t *testing.T) {
		// EOPNOTSUPP is only an optional-namespace signal while CLONE_NEWNET is
		// present in the candidate mask. Once CLONE_NEWNET is omitted, a
		// continued EOPNOTSUPP must fail closed rather than dropping all flags.
		_, _, err := startExtractWithOptionalCloneFlags(logger, extractOptionalCloneFlags, func(flags uintptr) (*ExtractProcess, error) {
			return nil, unix.EOPNOTSUPP
		})
		if !errors.Is(err, unix.EOPNOTSUPP) {
			t.Fatalf("got err=%v, want EOPNOTSUPP", err)
		}
	})

	t.Run("eperm_fails_closed", func(t *testing.T) {
		attempts := 0
		_, _, err := startExtractWithOptionalCloneFlags(logger, extractOptionalCloneFlags, func(flags uintptr) (*ExtractProcess, error) {
			attempts++
			return nil, unix.EPERM
		})
		if !errors.Is(err, unix.EPERM) {
			t.Fatalf("got err=%v, want EPERM", err)
		}
		if attempts != 1 {
			t.Fatalf("attempts=%d, want 1 (must not retry on EPERM)", attempts)
		}
	})
}

func TestExtractProcessKillGuardedAfterWait(t *testing.T) {
	var groupKills atomic.Int32
	var procKills atomic.Int32
	reapStarted := make(chan struct{})
	releaseReap := make(chan struct{})

	p := &ExtractProcess{
		testPID: 42424,
		waitBeforeReap: func(pid int) error {
			if pid != 42424 {
				t.Errorf("waitBeforeReap pid = %d, want 42424", pid)
			}
			return nil
		},
		waitCmd: func() error {
			close(reapStarted)
			<-releaseReap
			return nil
		},
		killGroup: func(pid int) error {
			groupKills.Add(1)
			return nil
		},
		killProc: func() error {
			procKills.Add(1)
			return nil
		},
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- p.Wait()
	}()

	// Wait until waitBeforeReap has finished and exited=true was recorded under
	// stateMu prior to cmd.Wait reaping the zombie.
	<-reapStarted

	// Calling Kill() while cmd.Wait is reaping (or after it finishes) must NOT
	// signal the PID/PGID because the child has already exited.
	p.Kill()
	close(releaseReap)
	if err := <-waitDone; err != nil {
		t.Fatalf("Wait returned error: %v", err)
	}
	p.Kill()

	if groupKills.Load() != 0 || procKills.Load() != 0 {
		t.Fatalf("Kill signaled exited process: groupKills=%d procKills=%d", groupKills.Load(), procKills.Load())
	}
}

func TestExtractProcessKillWorksWhenWaitBeforeReapFails(t *testing.T) {
	reapStarted := make(chan struct{})
	releaseReap := make(chan struct{})
	var groupKills, procKills atomic.Int32

	p := &ExtractProcess{
		testPID: 42426,
		waitBeforeReap: func(pid int) error {
			return unix.ENOSYS
		},
		waitCmd: func() error {
			close(reapStarted)
			<-releaseReap
			return nil
		},
		killGroup: func(pid int) error { groupKills.Add(1); return nil },
		killProc:  func() error { procKills.Add(1); return nil },
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- p.Wait()
	}()

	<-reapStarted

	// When waitBeforeReap fails (e.g. ENOSYS), the child may still be alive
	// during cmd.Wait(), so Kill() must still signal the PID/PGID.
	p.Kill()
	if groupKills.Load() != 1 || procKills.Load() != 1 {
		t.Fatalf("Kill while cmd.Wait blocked after waitBeforeReap error: groupKills=%d procKills=%d, want 1, 1",
			groupKills.Load(), procKills.Load())
	}

	close(releaseReap)
	if err := <-waitDone; err != nil {
		t.Fatalf("Wait returned error: %v", err)
	}

	// After cmd.Wait() returns, exited must be true so Kill() does not signal again.
	p.Kill()
	if groupKills.Load() != 1 || procKills.Load() != 1 {
		t.Fatalf("Kill signaled after cmd.Wait finished: groupKills=%d procKills=%d, want 1, 1",
			groupKills.Load(), procKills.Load())
	}
}

func TestExtractProcessWaitBoundsStderrDrain(t *testing.T) {
	oldDelay := extractStderrWaitDelay
	extractStderrWaitDelay = 50 * time.Millisecond
	t.Cleanup(func() { extractStderrWaitDelay = oldDelay })

	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer errW.Close() // deliberately kept open during Wait to simulate a descendant holding stderr

	p := &ExtractProcess{
		testPID:        42425,
		errFile:        errR,
		stderrDone:     make(chan struct{}),
		waitBeforeReap: func(int) error { return nil },
		waitCmd:        func() error { return nil },
	}
	go func() {
		defer close(p.stderrDone)
		defer errR.Close()
		p.readStderr(errR)
	}()

	start := time.Now()
	if err := p.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Wait hung %v waiting for held stderr pipe", elapsed)
	}
}

func TestExtractProcessStderrHeadAndTail(t *testing.T) {
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("long_output_preserves_head_and_tail", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("fatal error: synthetic runtime crash header\n")
		for i := 0; i < 200; i++ {
			fmt.Fprintf(&b, "goroutine %03d: %s\n", i, strings.Repeat("x", 40))
		}
		b.WriteString("final trailing frame line\n")

		p := &ExtractProcess{logger: discardLogger}
		p.readStderr(strings.NewReader(b.String()))

		head := p.StderrHead()
		tail := p.StderrTail()
		if !strings.HasPrefix(head, "fatal error: synthetic runtime crash header; ") {
			t.Fatalf("StderrHead did not preserve opening lines: %q", head)
		}
		if strings.Contains(head, "final trailing frame line") {
			t.Fatalf("StderrHead should be capped before trailing lines: len=%d", len(head))
		}
		if p.stderrHeadLen > stderrHeadCap {
			t.Fatalf("stderrHeadLen = %d, want <= %d", p.stderrHeadLen, stderrHeadCap)
		}
		if !strings.HasSuffix(tail, "final trailing frame line") {
			t.Fatalf("StderrTail did not preserve trailing lines: %q", tail)
		}
		if strings.Contains(tail, "fatal error: synthetic runtime crash header") {
			t.Fatalf("StderrTail should have rolled past opening lines: len=%d", len(tail))
		}
	})

	t.Run("short_output_present_in_both", func(t *testing.T) {
		p := &ExtractProcess{logger: discardLogger}
		p.readStderr(strings.NewReader("line one\nline two\n"))
		const want = "line one; line two"
		if got := p.StderrHead(); got != want {
			t.Fatalf("StderrHead = %q, want %q", got, want)
		}
		if got := p.StderrTail(); got != want {
			t.Fatalf("StderrTail = %q, want %q", got, want)
		}
	})

	t.Run("oversized_first_line_truncated_in_head", func(t *testing.T) {
		longLine := "HEAD:" + strings.Repeat("a", stderrHeadCap+500)
		p := &ExtractProcess{logger: discardLogger}
		p.readStderr(strings.NewReader(longLine + "\nsecond line\n"))
		head := p.StderrHead()
		if len(head) != stderrHeadCap || !strings.HasPrefix(head, "HEAD:") {
			t.Fatalf("StderrHead len=%d prefix=%q, want len=%d prefix HEAD:", len(head), head[:min(len(head), 10)], stderrHeadCap)
		}
	})
}

func TestParseEventpollTFDs(t *testing.T) {
	t.Run("valid_linux_fdinfo", func(t *testing.T) {
		info := strings.Join([]string{
			"pos:\t0",
			"flags:\t02000002",
			"mnt_id:\t15",
			"ino:\t12345",
			"tfd:        6 events:       19 data: ffffffffffffffff  pos:0 ino:12346 sdev:f",
			"tfd:       12 events: 8000001d data: 00007f0012345678  pos:0 ino:12347 sdev:f",
		}, "\n")
		got, err := parseEventpollTFDs(info)
		if err != nil {
			t.Fatalf("parseEventpollTFDs: %v", err)
		}
		if !slices.Equal(got, []int{6, 12}) {
			t.Fatalf("tfds = %v, want [6 12]", got)
		}
	})

	t.Run("empty_fdinfo", func(t *testing.T) {
		got, err := parseEventpollTFDs("pos:\t0\nflags:\t02000002\n")
		if err != nil {
			t.Fatalf("parseEventpollTFDs: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("tfds = %v, want empty", got)
		}
	})

	for _, bad := range []string{
		"tfd:\n",
		"tfd: notanint events: 19\n",
		"tfd: -1 events: 19\n",
	} {
		t.Run("malformed_"+strings.TrimSpace(bad), func(t *testing.T) {
			if _, err := parseEventpollTFDs(bad); err == nil {
				t.Fatalf("expected error for %q", bad)
			}
		})
	}
}

func TestOpenNetpollProbeAndProcSelfFDDir(t *testing.T) {
	probeR, probeW, closeProbe, err := openNetpollProbe()
	if err != nil {
		t.Fatalf("openNetpollProbe: %v", err)
	}
	probeClosed := false
	t.Cleanup(func() {
		if !probeClosed {
			_ = closeProbe()
		}
	})

	names, dirFD, closeDir, err := openProcSelfFDDir()
	if err != nil {
		t.Fatalf("openProcSelfFDDir: %v", err)
	}
	dirClosed := false
	t.Cleanup(func() {
		if !dirClosed {
			_ = closeDir()
		}
	})

	// dirFD must remain open while inspecting /proc/self/fd.
	dirFlags, err := getFDFlagsProcSelf(dirFD)
	if err != nil {
		t.Fatalf("dirFD %d not open after openProcSelfFDDir: %v", dirFD, err)
	}
	if dirFlags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("dirFD %d missing FD_CLOEXEC", dirFD)
	}

	var foundDir, foundProbeR, foundProbeW, foundRuntimeEpoll bool
	for _, n := range names {
		fd, err := strconv.Atoi(n)
		if err != nil {
			t.Fatalf("non-numeric /proc/self/fd entry %q: %v", n, err)
		}
		switch fd {
		case dirFD:
			foundDir = true
			continue
		case probeR:
			foundProbeR = true
			continue
		case probeW:
			foundProbeW = true
			continue
		}
		target, err := readlinkProcSelfFD(fd)
		if err != nil || target != eventpollReadlinkTarget {
			continue
		}
		flags, err := getFDFlagsProcSelf(fd)
		if err != nil || flags&unix.FD_CLOEXEC == 0 {
			continue
		}
		info, err := readProcSelfFDInfo(fd)
		if err != nil {
			t.Fatalf("readProcSelfFDInfo(%d): %v", fd, err)
		}
		tfds, err := parseEventpollTFDs(info)
		if err != nil {
			t.Fatalf("parseEventpollTFDs(%d): %v", fd, err)
		}
		if slices.Contains(tfds, probeR) {
			foundRuntimeEpoll = true
		}
	}
	if !foundDir || !foundProbeR || !foundProbeW {
		t.Fatalf("missing expected entries in /proc/self/fd: dir=%v probeR=%v probeW=%v", foundDir, foundProbeR, foundProbeW)
	}
	if !foundRuntimeEpoll {
		t.Fatalf("did not find Go runtime CLOEXEC eventpoll watching probe fd %d", probeR)
	}

	if err := closeProbe(); err != nil {
		t.Fatalf("closeProbe: %v", err)
	}
	probeClosed = true
	if err := closeDir(); err != nil {
		t.Fatalf("closeDir: %v", err)
	}
	dirClosed = true

	// After cleanup, neither dirFD nor probe pipe fds may remain open.
	for _, fd := range []int{probeR, probeW, dirFD} {
		if _, err := getFDFlagsProcSelf(fd); !errors.Is(err, unix.EBADF) {
			t.Fatalf("fd %d still inspectable after close: err=%v, want EBADF", fd, err)
		}
	}
}

func TestCloseOtherFDsFilter(t *testing.T) {
	keep := []int{0, 1, 2, ExtractRangeFD, ExtractOutFD}

	t.Run("keeps_only_runtime_netpoll_fds_and_closes_extra_and_inherited_netpoll_fds", func(t *testing.T) {
		const (
			probeR = 14
			probeW = 15
			dirFD  = 16
		)
		targets := map[int]string{
			5:  "/etc/passwd",
			6:  "pipe:[12345]",
			7:  eventpollReadlinkTarget, // inherited (FD_CLOEXEC=0)
			8:  eventfdReadlinkTarget,   // inherited (FD_CLOEXEC=0)
			9:  eventpollReadlinkTarget, // extra CLOEXEC epoll watching extra eventfd 10
			10: eventfdReadlinkTarget,   // extra CLOEXEC eventfd
			11: eventpollReadlinkTarget, // Go runtime CLOEXEC epoll watching probeR=14 and runtime eventfd 12
			12: eventfdReadlinkTarget,   // Go runtime CLOEXEC eventfd
			13: "socket:[67890]",
			17: "anon_inode:[inotify]",
			18: "/tmp/leaked (deleted)",
		}
		fdFlags := map[int]int{
			7:  0,
			8:  0,
			9:  unix.FD_CLOEXEC,
			10: unix.FD_CLOEXEC,
			11: unix.FD_CLOEXEC,
			12: unix.FD_CLOEXEC,
		}
		fdInfos := map[int]string{
			9:  "pos:\t0\ntfd:       10 events:       19 data: 0\n",
			11: "pos:\t0\ntfd:       12 events:       19 data: ffffffffffffffff\ntfd:       14 events: 8000001d data: 1234\n",
		}

		var (
			closed      []int
			events      []string
			probeClosed bool
			dirClosed   bool
		)
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) {
				return probeR, probeW, func() error {
					if dirClosed {
						t.Errorf("dirFD closed before probe pipe")
					}
					probeClosed = true
					events = append(events, "close-probe")
					return nil
				}, nil
			},
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12", "13", "14", "15", "16", "17", "18"}, dirFD, func() error {
					dirClosed = true
					events = append(events, "close-dir")
					return nil
				}, nil
			},
			readlink: func(fd int) (string, error) {
				if dirClosed || probeClosed {
					t.Errorf("readlink(%d) called after cleanup (dirClosed=%v probeClosed=%v)", fd, dirClosed, probeClosed)
				}
				target, ok := targets[fd]
				if !ok {
					t.Errorf("unexpected readlink for fd %d", fd)
					return "", unix.ENOENT
				}
				return target, nil
			},
			getFDFlags: func(fd int) (int, error) {
				if dirClosed || probeClosed {
					t.Errorf("getFDFlags(%d) called after cleanup", fd)
				}
				fl, ok := fdFlags[fd]
				if !ok {
					t.Errorf("unexpected getFDFlags for fd %d", fd)
					return 0, unix.EBADF
				}
				return fl, nil
			},
			readFDInfo: func(fd int) (string, error) {
				if dirClosed || probeClosed {
					t.Errorf("readFDInfo(%d) called after cleanup", fd)
				}
				info, ok := fdInfos[fd]
				if !ok {
					t.Errorf("unexpected readFDInfo for fd %d", fd)
					return "", unix.ENOENT
				}
				return info, nil
			},
			closeFD: func(fd int) error {
				if dirClosed || probeClosed {
					t.Errorf("closeFD(%d) called after cleanup (dirClosed=%v probeClosed=%v)", fd, dirClosed, probeClosed)
				}
				closed = append(closed, fd)
				events = append(events, fmt.Sprintf("close-%d", fd))
				return nil
			},
		})
		if err != nil {
			t.Fatalf("closeOtherFDsWith: %v", err)
		}
		if !probeClosed || !dirClosed {
			t.Fatalf("cleanup not completed: probeClosed=%v dirClosed=%v", probeClosed, dirClosed)
		}
		slices.Sort(closed)
		wantClosed := []int{5, 6, 7, 8, 9, 10, 13, 17, 18}
		if !slices.Equal(closed, wantClosed) {
			t.Fatalf("closed fds = %v, want %v", closed, wantClosed)
		}
		if len(events) < 2 || events[len(events)-2] != "close-probe" || events[len(events)-1] != "close-dir" {
			t.Fatalf("cleanup order tail = %v, want [..., close-probe, close-dir]", events)
		}
	})

	t.Run("runtime_eventpoll_without_eventfd_and_with_kept_tfd_allowed", func(t *testing.T) {
		var closed []int
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) {
				return 10, 11, func() error { return nil }, nil
			},
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"0", "1", "2", "3", "4", "7", "8", "10", "11", "12"}, 12, func() error { return nil }, nil
			},
			readlink: func(fd int) (string, error) {
				if fd == 7 {
					return eventpollReadlinkTarget, nil
				}
				if fd == 8 {
					return eventfdReadlinkTarget, nil
				}
				return "", unix.ENOENT
			},
			getFDFlags: func(fd int) (int, error) { return unix.FD_CLOEXEC, nil },
			readFDInfo: func(fd int) (string, error) {
				return "tfd: 2 events: 19\ntfd: 10 events: 19\n", nil
			},
			closeFD: func(fd int) error {
				closed = append(closed, fd)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("closeOtherFDsWith: %v", err)
		}
		if !slices.Equal(closed, []int{8}) {
			t.Fatalf("closed fds = %v, want [8]", closed)
		}
	})

	for _, tc := range []struct {
		name    string
		infoErr error
	}{
		{"eacces", unix.EACCES},
		{"enoent", unix.ENOENT},
	} {
		t.Run("unreadable_fdinfo_fails_closed_"+tc.name, func(t *testing.T) {
			var closed []int
			var probeClosed, dirClosed bool
			err := closeOtherFDsWith(keep, closeOtherFDsDeps{
				openProbe: func() (int, int, func() error, error) {
					return 10, 11, func() error { probeClosed = true; return nil }, nil
				},
				openFDDir: func() ([]string, int, func() error, error) {
					return []string{"0", "1", "2", "3", "4", "7", "10", "11", "12"}, 12, func() error { dirClosed = true; return nil }, nil
				},
				readlink:   func(fd int) (string, error) { return eventpollReadlinkTarget, nil },
				getFDFlags: func(fd int) (int, error) { return unix.FD_CLOEXEC, nil },
				readFDInfo: func(fd int) (string, error) { return "", tc.infoErr },
				closeFD: func(fd int) error {
					closed = append(closed, fd)
					return nil
				},
			})
			if !errors.Is(err, tc.infoErr) {
				t.Fatalf("err = %v, want %v", err, tc.infoErr)
			}
			if len(closed) != 0 {
				t.Fatalf("closed fds = %v, want none on fail-closed", closed)
			}
			if !probeClosed || !dirClosed {
				t.Fatalf("defer cleanup did not run: probeClosed=%v dirClosed=%v", probeClosed, dirClosed)
			}
		})
	}

	t.Run("malformed_fdinfo_tfd_fails_closed", func(t *testing.T) {
		var closed []int
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"7", "10", "11", "12"}, 12, func() error { return nil }, nil
			},
			readlink:   func(fd int) (string, error) { return eventpollReadlinkTarget, nil },
			getFDFlags: func(fd int) (int, error) { return unix.FD_CLOEXEC, nil },
			readFDInfo: func(fd int) (string, error) { return "tfd: bogus\n", nil },
			closeFD:    func(fd int) error { closed = append(closed, fd); return nil },
		})
		if err == nil || !strings.Contains(err.Error(), "parse /proc/self/fdinfo/7") {
			t.Fatalf("err = %v, want fdinfo parse error", err)
		}
		if len(closed) != 0 {
			t.Fatalf("closed = %v, want none", closed)
		}
	})

	t.Run("no_matching_runtime_eventpoll_fails_closed", func(t *testing.T) {
		var closed []int
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"7", "8", "10", "11", "12"}, 12, func() error { return nil }, nil
			},
			readlink: func(fd int) (string, error) {
				if fd == 7 {
					return eventpollReadlinkTarget, nil
				}
				return eventfdReadlinkTarget, nil
			},
			getFDFlags: func(fd int) (int, error) { return unix.FD_CLOEXEC, nil },
			readFDInfo: func(fd int) (string, error) { return "tfd: 8 events: 19\n", nil },
			closeFD:    func(fd int) error { closed = append(closed, fd); return nil },
		})
		if err == nil || !strings.Contains(err.Error(), "could not positively identify") {
			t.Fatalf("err = %v, want identification failure", err)
		}
		if len(closed) != 0 {
			t.Fatalf("closed = %v, want none", closed)
		}
	})

	t.Run("ambiguous_multiple_eventpolls_watching_probe_fails_closed", func(t *testing.T) {
		var closed []int
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"7", "8", "10", "11", "12"}, 12, func() error { return nil }, nil
			},
			readlink:   func(fd int) (string, error) { return eventpollReadlinkTarget, nil },
			getFDFlags: func(fd int) (int, error) { return unix.FD_CLOEXEC, nil },
			readFDInfo: func(fd int) (string, error) { return "tfd: 10 events: 19\n", nil },
			closeFD:    func(fd int) error { closed = append(closed, fd); return nil },
		})
		if err == nil || !strings.Contains(err.Error(), "ambiguous runtime eventpoll") {
			t.Fatalf("err = %v, want ambiguous runtime eventpoll error", err)
		}
		if len(closed) != 0 {
			t.Fatalf("closed = %v, want none", closed)
		}
	})

	t.Run("runtime_eventpoll_watching_unexpected_tfd_fails_closed", func(t *testing.T) {
		var closed []int
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"5", "7", "8", "10", "11", "12"}, 12, func() error { return nil }, nil
			},
			readlink: func(fd int) (string, error) {
				switch fd {
				case 5:
					return "pipe:[111]", nil
				case 7:
					return eventpollReadlinkTarget, nil
				case 8:
					return eventfdReadlinkTarget, nil
				}
				return "", unix.ENOENT
			},
			getFDFlags: func(fd int) (int, error) {
				if fd == 8 {
					return 0, nil // inherited eventfd (FD_CLOEXEC=0) must NOT qualify
				}
				return unix.FD_CLOEXEC, nil
			},
			readFDInfo: func(fd int) (string, error) {
				return "tfd: 10 events: 19\ntfd: 8 events: 19\n", nil
			},
			closeFD: func(fd int) error { closed = append(closed, fd); return nil },
		})
		if err == nil || !strings.Contains(err.Error(), "watches unexpected tfd 8") {
			t.Fatalf("err = %v, want unexpected tfd error", err)
		}
		if len(closed) != 0 {
			t.Fatalf("closed = %v, want none", closed)
		}
	})

	t.Run("runtime_eventpoll_watching_multiple_eventfds_fails_closed", func(t *testing.T) {
		var closed []int
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"7", "8", "9", "10", "11", "12"}, 12, func() error { return nil }, nil
			},
			readlink: func(fd int) (string, error) {
				if fd == 7 {
					return eventpollReadlinkTarget, nil
				}
				return eventfdReadlinkTarget, nil
			},
			getFDFlags: func(fd int) (int, error) { return unix.FD_CLOEXEC, nil },
			readFDInfo: func(fd int) (string, error) {
				return "tfd: 10 events: 19\ntfd: 8 events: 19\ntfd: 9 events: 19\n", nil
			},
			closeFD: func(fd int) error { closed = append(closed, fd); return nil },
		})
		if err == nil || !strings.Contains(err.Error(), "watches multiple eventfds") {
			t.Fatalf("err = %v, want multiple eventfds error", err)
		}
		if len(closed) != 0 {
			t.Fatalf("closed = %v, want none", closed)
		}
	})

	t.Run("fcntl_getfd_error_fails_closed", func(t *testing.T) {
		var closed []int
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"7", "10", "11", "12"}, 12, func() error { return nil }, nil
			},
			readlink:   func(fd int) (string, error) { return eventpollReadlinkTarget, nil },
			getFDFlags: func(fd int) (int, error) { return 0, unix.EPERM },
			readFDInfo: func(fd int) (string, error) { return "", nil },
			closeFD:    func(fd int) error { closed = append(closed, fd); return nil },
		})
		if !errors.Is(err, unix.EPERM) {
			t.Fatalf("err = %v, want EPERM", err)
		}
		if len(closed) != 0 {
			t.Fatalf("closed = %v, want none", closed)
		}
	})

	t.Run("dirfd_and_probe_close_errors_fail_closed", func(t *testing.T) {
		baseDeps := func(closeProbeErr, closeDirErr error, dirClosed *bool) closeOtherFDsDeps {
			return closeOtherFDsDeps{
				openProbe: func() (int, int, func() error, error) {
					return 10, 11, func() error { return closeProbeErr }, nil
				},
				openFDDir: func() ([]string, int, func() error, error) {
					return []string{"7", "10", "11", "12"}, 12, func() error {
						*dirClosed = true
						return closeDirErr
					}, nil
				},
				readlink:   func(fd int) (string, error) { return eventpollReadlinkTarget, nil },
				getFDFlags: func(fd int) (int, error) { return unix.FD_CLOEXEC, nil },
				readFDInfo: func(fd int) (string, error) { return "tfd: 10 events: 19\n", nil },
				closeFD:    func(fd int) error { return nil },
			}
		}

		var dirClosed bool
		if err := closeOtherFDsWith(keep, baseDeps(unix.EIO, nil, &dirClosed)); !errors.Is(err, unix.EIO) {
			t.Fatalf("probe close err = %v, want EIO", err)
		}
		if !dirClosed {
			t.Fatalf("dirFD was not closed when probe close failed")
		}

		dirClosed = false
		if err := closeOtherFDsWith(keep, baseDeps(nil, unix.EIO, &dirClosed)); !errors.Is(err, unix.EIO) {
			t.Fatalf("dirFD close err = %v, want EIO", err)
		}
	})

	t.Run("unreadable_fd_table_refused", func(t *testing.T) {
		var closed []int
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) { return nil, -1, nil, unix.EACCES },
			readlink: func(fd int) (string, error) {
				t.Errorf("readlink should not be called when fd table is unreadable (fd %d)", fd)
				return "", nil
			},
			getFDFlags: func(fd int) (int, error) { return 0, nil },
			readFDInfo: func(fd int) (string, error) { return "", nil },
			closeFD: func(fd int) error {
				closed = append(closed, fd)
				return nil
			},
		})
		if !errors.Is(err, unix.EACCES) {
			t.Fatalf("err = %v, want EACCES", err)
		}
		if len(closed) != 0 {
			t.Fatalf("closed fds = %v, want none", closed)
		}
	})

	t.Run("unreadable_fd_readlink_refused", func(t *testing.T) {
		var closed []int
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"0", "1", "2", "3", "4", "5", "10", "11", "12"}, 12, func() error { return nil }, nil
			},
			readlink:   func(fd int) (string, error) { return "", unix.EACCES },
			getFDFlags: func(fd int) (int, error) { return 0, nil },
			readFDInfo: func(fd int) (string, error) { return "", nil },
			closeFD: func(fd int) error {
				closed = append(closed, fd)
				return nil
			},
		})
		if !errors.Is(err, unix.EACCES) {
			t.Fatalf("err = %v, want EACCES", err)
		}
		if len(closed) != 0 {
			t.Fatalf("closed fds = %v, want none", closed)
		}
	})

	t.Run("vanished_fd_between_list_and_readlink_skipped", func(t *testing.T) {
		var closed []int
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"5", "6", "7", "10", "11", "12"}, 12, func() error { return nil }, nil
			},
			readlink: func(fd int) (string, error) {
				switch fd {
				case 5:
					return "", os.ErrNotExist
				case 6:
					return "pipe:[99999]", nil
				case 7:
					return eventpollReadlinkTarget, nil
				}
				return "", unix.ENOENT
			},
			getFDFlags: func(fd int) (int, error) { return unix.FD_CLOEXEC, nil },
			readFDInfo: func(fd int) (string, error) { return "tfd: 10 events: 19\n", nil },
			closeFD: func(fd int) error {
				closed = append(closed, fd)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("closeOtherFDsWith: %v", err)
		}
		if !slices.Equal(closed, []int{6}) {
			t.Fatalf("closed fds = %v, want [6]", closed)
		}
	})

	t.Run("non_numeric_fd_entry_refused", func(t *testing.T) {
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"0", "bogus"}, 12, func() error { return nil }, nil
			},
			readlink:   func(fd int) (string, error) { return "", nil },
			getFDFlags: func(fd int) (int, error) { return 0, nil },
			readFDInfo: func(fd int) (string, error) { return "", nil },
			closeFD:    func(fd int) error { return nil },
		})
		if err == nil {
			t.Fatalf("expected error for non-numeric /proc/self/fd entry")
		}
	})

	t.Run("close_error_other_than_ebadf_refused", func(t *testing.T) {
		err := closeOtherFDsWith(keep, closeOtherFDsDeps{
			openProbe: func() (int, int, func() error, error) { return 10, 11, func() error { return nil }, nil },
			openFDDir: func() ([]string, int, func() error, error) {
				return []string{"5", "6", "7", "10", "11", "12"}, 12, func() error { return nil }, nil
			},
			readlink: func(fd int) (string, error) {
				if fd == 7 {
					return eventpollReadlinkTarget, nil
				}
				return "pipe:[11111]", nil
			},
			getFDFlags: func(fd int) (int, error) { return unix.FD_CLOEXEC, nil },
			readFDInfo: func(fd int) (string, error) { return "tfd: 10 events: 19\n", nil },
			closeFD: func(fd int) error {
				if fd == 5 {
					return unix.EBADF
				}
				return unix.EIO
			},
		})
		if !errors.Is(err, unix.EIO) {
			t.Fatalf("err = %v, want EIO", err)
		}
	})
}
