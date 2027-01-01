//go:build linux

package sandbox

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

var errFakeExecReached = errors.New("fake exec reached")

type fakeChildOps struct {
	uid           int
	gid           int
	unshareMntErr error
	unshareOptErr error
	unshareErrBy  map[int]error
	rlimits       map[int]unix.Rlimit
	seccompCalled bool
	seccompLog    bool
	stderr        bytes.Buffer
	execPath      string
	execArgs      []string
	execEnv       []string
	cloexecCalled bool
	cloexecErr    error
	memcgLimit    uint64
	memcgOK       bool
	memcgErr      error
}

func (f *fakeChildOps) cloexecInherited() error { f.cloexecCalled = true; return f.cloexecErr }
func (f *fakeChildOps) joinMemoryCgroup(_ string, limit uint64) (bool, error) {
	f.memcgLimit = limit
	return f.memcgOK, f.memcgErr
}

func newFakeChildOps() *fakeChildOps {
	return &fakeChildOps{
		rlimits: make(map[int]unix.Rlimit),
		memcgOK: true,
	}
}

func (f *fakeChildOps) unshare(flags int) error {
	if flags == unix.CLONE_NEWNS {
		return f.unshareMntErr
	}
	if err, ok := f.unshareErrBy[flags]; ok {
		return err
	}
	if f.unshareOptErr != nil {
		return f.unshareOptErr
	}
	return nil
}

func (f *fakeChildOps) mount(string, string, string, uintptr, string) error { return nil }
func (f *fakeChildOps) mkdir(string, os.FileMode) error                     { return nil }
func (f *fakeChildOps) chmod(string, os.FileMode) error                     { return nil }
func (f *fakeChildOps) createEmptyFile(string, os.FileMode) error           { return nil }
func (f *fakeChildOps) bindMountNoFollow(string, string, bool) error        { return nil }
func (f *fakeChildOps) makeCharDevice(string, uint32, uint32) error         { return nil }
func (f *fakeChildOps) symlink(string, string) error                        { return nil }
func (f *fakeChildOps) writeCPUInfo(string) error                           { return nil }
func (f *fakeChildOps) ensureICUDir(string) error                           { return nil }
func (f *fakeChildOps) writeOOMScoreAdj([]byte) error                       { return nil }
func (f *fakeChildOps) setpriority(int, int, int) error                     { return nil }
func (f *fakeChildOps) chroot(string) error                                 { return nil }
func (f *fakeChildOps) chdir(string) error                                  { return nil }

func (f *fakeChildOps) setrlimit(resource int, rlim *unix.Rlimit) error {
	f.rlimits[resource] = *rlim
	return nil
}

func (f *fakeChildOps) setgroups([]int) error { return nil }
func (f *fakeChildOps) setgid(gid int) error  { f.gid = gid; return nil }
func (f *fakeChildOps) setuid(uid int) error  { f.uid = uid; return nil }
func (f *fakeChildOps) getuid() int           { return f.uid }
func (f *fakeChildOps) geteuid() int          { return f.uid }
func (f *fakeChildOps) getgid() int           { return f.gid }
func (f *fakeChildOps) getegid() int          { return f.gid }
func (f *fakeChildOps) prctl(int, uintptr, uintptr, uintptr, uintptr) error {
	return nil
}
func (f *fakeChildOps) verifyParentAlive(int) error { return nil }

func (f *fakeChildOps) installSeccompFilter(logOnly bool) error {
	f.seccompCalled = true
	f.seccompLog = logOnly
	return nil
}

func (f *fakeChildOps) writeStderr(p []byte) {
	_, _ = f.stderr.Write(p)
}

func (f *fakeChildOps) exec(argv0 string, argv, envv []string) error {
	f.execPath = argv0
	f.execArgs = append([]string(nil), argv...)
	f.execEnv = append([]string(nil), envv...)
	return errFakeExecReached
}

func TestExecChildTraceStepsInOrder(t *testing.T) {
	ops := newFakeChildOps()
	ops.unshareOptErr = unix.EINVAL

	cfg := ChildConfig{
		StoreSystem:      "/data/misc/techo5/vendor-wake/system",
		HelperPath:       DefaultHelperPath,
		Manifest:         "/system/local/models/keyword/en-US/ALEXA/pryon.manifest",
		RootDir:          DefaultRootDir,
		UID:              DefaultUID,
		GID:              DefaultGID,
		ParentPID:        1234,
		MemoryLimitBytes: DefaultMemoryLimitBytes,
		Trace:            true,
	}

	err := execChild(cfg, ops)
	if !errors.Is(err, errFakeExecReached) {
		t.Fatalf("execChild err = %v, want errFakeExecReached", err)
	}

	var stepLines []string
	for _, line := range strings.Split(strings.TrimSpace(ops.stderr.String()), "\n") {
		if strings.HasPrefix(line, "vendor-wake: step ") {
			stepLines = append(stepLines, line)
		}
	}

	wantSteps := []string{
		"vendor-wake: step 0 cloexec ok",
		"vendor-wake: step 1 unshare-mnt ok",
		"vendor-wake: step 2 mount-private ok",
		"vendor-wake: step 2 memcg ok",
		"vendor-wake: step 3 mount-tmpfs ok",
		"vendor-wake: step 4 bind-system ok",
		"vendor-wake: step 5 bind-helper ok",
		"vendor-wake: step 6 mknod-dev ok",
		"vendor-wake: step 7 remount-ro ok",
		"vendor-wake: step 8 oom-nice ok",
		"vendor-wake: step 9 unshare-opt ok",
		"vendor-wake: step 10 chroot ok",
		"vendor-wake: step 11 rlimits ok",
		"vendor-wake: step 12 drop-privs ok",
		"vendor-wake: step 13 pdeathsig ok",
		"vendor-wake: step 14 no-new-privs ok",
		"vendor-wake: step 15 seccomp ok",
		"vendor-wake: step 16 pre-exec ok (nofile=32 nproc=8 core=0 fsize=0 rtprio=0 nice=0 memlock=65536 cpu=unset helper_as=536870912)",
	}
	if !slices.Equal(stepLines, wantSteps) {
		t.Fatalf("trace step lines mismatch:\n got:\n%s\nwant:\n%s",
			strings.Join(stepLines, "\n"), strings.Join(wantSteps, "\n"))
	}

	if _, hasAS := ops.rlimits[unix.RLIMIT_AS]; hasAS {
		t.Error("launcher unexpectedly set RLIMIT_AS; it must be delegated to pryon_stream -A")
	}
	if ops.memcgLimit != DefaultMemoryLimitBytes {
		t.Errorf("memory cgroup limit = %d, want %d", ops.memcgLimit, DefaultMemoryLimitBytes)
	}
	for _, res := range []int{unix.RLIMIT_RTPRIO, unix.RLIMIT_NICE} {
		if r, ok := ops.rlimits[res]; !ok || r.Cur != 0 || r.Max != 0 {
			t.Errorf("rlimit %d = %+v (set %v), want 0/0", res, r, ok)
		}
	}
	for _, res := range []int{unix.RLIMIT_NOFILE, unix.RLIMIT_NPROC, unix.RLIMIT_CORE, unix.RLIMIT_FSIZE, unix.RLIMIT_MEMLOCK} {
		if _, ok := ops.rlimits[res]; !ok {
			t.Errorf("launcher did not set expected rlimit %d", res)
		}
	}

	if !ops.seccompCalled || ops.seccompLog {
		t.Errorf("seccompCalled=%v seccompLog=%v, want true/false", ops.seccompCalled, ops.seccompLog)
	}
	if ops.execPath != "/pryon_stream" {
		t.Errorf("execPath = %q, want /pryon_stream", ops.execPath)
	}
	wantArgs := []string{"/pryon_stream", "-A", "536870912", "-m", cfg.Manifest}
	if !slices.Equal(ops.execArgs, wantArgs) {
		t.Errorf("execArgs = %v, want %v", ops.execArgs, wantArgs)
	}
	if !slices.Contains(ops.execEnv, "VENDORWAKE_TRACE=1") {
		t.Errorf("execEnv %v missing VENDORWAKE_TRACE=1", ops.execEnv)
	}
}

func TestExecChildPassesEveryManifest(t *testing.T) {
	ops := newFakeChildOps()
	cfg := ChildConfig{
		StoreSystem:      "/data/misc/techo5/vendor-wake/system",
		HelperPath:       DefaultHelperPath,
		Manifest:         "/system/local/models/keyword/en-US/ALEXA/pryon.manifest",
		ExtraManifests:   []string{"/system/local/models/keyword/en-US/COMPUTER/pryon.manifest"},
		RootDir:          DefaultRootDir,
		UID:              DefaultUID,
		GID:              DefaultGID,
		ParentPID:        1234,
		MemoryLimitBytes: DefaultMemoryLimitBytes,
	}
	if err := execChild(cfg, ops); !errors.Is(err, errFakeExecReached) {
		t.Fatalf("execChild err = %v, want errFakeExecReached", err)
	}
	wantArgs := []string{"/pryon_stream", "-A", "536870912", "-m", cfg.Manifest, "-m", cfg.ExtraManifests[0]}
	if !slices.Equal(ops.execArgs, wantArgs) {
		t.Errorf("execArgs = %v, want %v", ops.execArgs, wantArgs)
	}
}

func TestExecChildNoTraceAndNoMemoryLimit(t *testing.T) {
	ops := newFakeChildOps()

	cfg := ChildConfig{
		StoreSystem:      "/data/misc/techo5/vendor-wake/system",
		HelperPath:       DefaultHelperPath,
		Manifest:         "/system/local/models/keyword/en-US/ALEXA/pryon.manifest",
		RootDir:          DefaultRootDir,
		UID:              DefaultUID,
		GID:              DefaultGID,
		ParentPID:        1234,
		MemoryLimitBytes: 0,
		NoMemoryLimit:    true,
		Trace:            false,
	}

	err := execChild(cfg, ops)
	if !errors.Is(err, errFakeExecReached) {
		t.Fatalf("execChild err = %v, want errFakeExecReached", err)
	}

	if strings.Contains(ops.stderr.String(), "vendor-wake: step ") {
		t.Errorf("unexpected trace lines when Trace=false:\n%s", ops.stderr.String())
	}
	if _, hasAS := ops.rlimits[unix.RLIMIT_AS]; hasAS {
		t.Error("launcher unexpectedly set RLIMIT_AS")
	}
	if !ops.seccompCalled || ops.seccompLog {
		t.Errorf("seccompCalled=%v seccompLog=%v, want true/false", ops.seccompCalled, ops.seccompLog)
	}
	if slices.Contains(ops.execArgs, "-A") {
		t.Errorf("execArgs %v unexpectedly contains -A when NoMemoryLimit=true", ops.execArgs)
	}
	if ops.memcgLimit != 0 {
		t.Errorf("memory cgroup joined (%d) when NoMemoryLimit=true", ops.memcgLimit)
	}
	if slices.Contains(ops.execEnv, "VENDORWAKE_TRACE=1") {
		t.Errorf("execEnv %v unexpectedly contains VENDORWAKE_TRACE=1 when Trace=false", ops.execEnv)
	}
}

func TestFilterCPUInfoDropsIdentifiers(t *testing.T) {
	in := "processor\t: 0\nmodel name\t: ARMv8 Processor\nFeatures\t: half thumb\nCPU part\t: 0xd04\n\nHardware\t: Board\nSerial\t\t: 123\nRevision\t: 1\n"
	got := string(filterCPUInfo([]byte(in)))
	for _, bad := range []string{"Hardware", "Serial", "Revision", "Board", "123"} {
		if strings.Contains(got, bad) {
			t.Fatalf("filtered cpuinfo still contains %q:\n%s", bad, got)
		}
	}
	for _, want := range []string{"processor", "model name", "Features", "CPU part"} {
		if !strings.Contains(got, want) {
			t.Fatalf("filtered cpuinfo lost %q:\n%s", want, got)
		}
	}
}

// A failed close-on-exec pass or memory cgroup setup stops the launcher before any mount or exec;
// a kernel with no memory controller falls back to the helper's own RLIMIT_AS, and says so.
func TestExecChildFailsClosedOnCloexecAndMemcg(t *testing.T) {
	cfg := ChildConfig{
		StoreSystem: "/data/misc/techo5/vendor-wake/system", HelperPath: DefaultHelperPath,
		Manifest: "/m", RootDir: DefaultRootDir, UID: DefaultUID, GID: DefaultGID, ParentPID: 1,
		MemoryLimitBytes: DefaultMemoryLimitBytes,
	}
	ops := newFakeChildOps()
	ops.cloexecErr = unix.EMFILE
	if err := execChild(cfg, ops); err == nil || errors.Is(err, errFakeExecReached) || ops.memcgLimit != 0 {
		t.Fatalf("cloexec failure: err=%v memcg=%d", err, ops.memcgLimit)
	}
	ops = newFakeChildOps()
	ops.memcgErr = unix.EACCES
	if err := execChild(cfg, ops); err == nil || errors.Is(err, errFakeExecReached) || ops.seccompCalled {
		t.Fatalf("memcg failure: err=%v", err)
	}
	ops = newFakeChildOps()
	ops.memcgOK = false
	if err := execChild(cfg, ops); !errors.Is(err, errFakeExecReached) {
		t.Fatalf("no memcg: err=%v", err)
	}
	if !strings.Contains(ops.stderr.String(), "memory cgroup unavailable") {
		t.Errorf("no note of the missing memory cgroup: %q", ops.stderr.String())
	}
}

// cloexecInherited marks an inherited descriptor close-on-exec and leaves 0-2 alone.
func TestCloexecInheritedMarksDescriptors(t *testing.T) {
	fd, err := unix.Open(os.DevNull, unix.O_RDONLY, 0) // no O_CLOEXEC, as an inherited fd
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	before, _ := unix.FcntlInt(uintptr(2), unix.F_GETFD, 0)
	if err := cloexecInherited(); err != nil {
		t.Fatal(err)
	}
	if fl, _ := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); fl&unix.FD_CLOEXEC == 0 {
		t.Errorf("fd %d not close-on-exec", fd)
	}
	if after, _ := unix.FcntlInt(uintptr(2), unix.F_GETFD, 0); after != before {
		t.Errorf("stderr flags changed: %d -> %d", before, after)
	}
}

// enterMemoryCgroup writes the limit then the pid, needs the control files to exist already, and
// rejects a limit that reads back higher than asked.
func TestEnterMemoryCgroupFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), memoryCgroupName)
	if err := enterMemoryCgroup(dir, 1<<20); err == nil {
		t.Fatal("no control files: want an error, not files made")
	}
	for _, n := range []string{"memory.limit_in_bytes", "cgroup.procs"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := enterMemoryCgroup(dir, 1<<20); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "memory.limit_in_bytes")); string(b) != "1048576" {
		t.Errorf("limit file = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "cgroup.procs")); string(b) != strconv.Itoa(os.Getpid()) {
		t.Errorf("procs file = %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "memory.memsw.limit_in_bytes")); err == nil {
		t.Error("memsw file was created")
	}
}

// Optional namespaces returning EINVAL/ENOSYS (and EOPNOTSUPP for netns) write the expected
// non-error wording; unexpected errors on optional namespaces and any error on mandatory CLONE_NEWNS
// still fail hard before exec.
func TestExecChildOptionalNSUnavailableWordingAndRequiredFail(t *testing.T) {
	cfg := ChildConfig{
		StoreSystem:      "/data/misc/techo5/vendor-wake/system",
		HelperPath:       DefaultHelperPath,
		Manifest:         "/system/local/models/keyword/en-US/ALEXA/pryon.manifest",
		RootDir:          DefaultRootDir,
		UID:              DefaultUID,
		GID:              DefaultGID,
		ParentPID:        1234,
		MemoryLimitBytes: DefaultMemoryLimitBytes,
	}

	for _, tc := range []struct {
		name string
		errs map[int]error
	}{
		{
			name: "EINVAL",
			errs: map[int]error{unix.CLONE_NEWNET: unix.EINVAL, unix.CLONE_NEWIPC: unix.EINVAL, unix.CLONE_NEWUTS: unix.EINVAL},
		},
		{
			name: "ENOSYS and net EOPNOTSUPP",
			errs: map[int]error{unix.CLONE_NEWNET: unix.EOPNOTSUPP, unix.CLONE_NEWIPC: unix.ENOSYS, unix.CLONE_NEWUTS: unix.ENOSYS},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ops := newFakeChildOps()
			ops.unshareErrBy = tc.errs
			if err := execChild(cfg, ops); !errors.Is(err, errFakeExecReached) {
				t.Fatalf("execChild err = %v, want errFakeExecReached", err)
			}
			got := ops.stderr.String()
			for _, ns := range []string{"net", "ipc", "uts"} {
				want := "vendor-wake: this kernel has no " + ns + " namespace; the helper runs without it\n"
				if !strings.Contains(got, want) {
					t.Errorf("stderr missing %q:\n%s", want, got)
				}
			}
			if strings.Contains(got, "unavailable") {
				t.Errorf("stderr still uses old unavailable wording:\n%s", got)
			}
		})
	}

	t.Run("unexpected optional unshare error fails hard", func(t *testing.T) {
		ops := newFakeChildOps()
		ops.unshareOptErr = unix.ENOMEM
		err := execChild(cfg, ops)
		if err == nil || errors.Is(err, errFakeExecReached) {
			t.Fatalf("execChild(ENOMEM on optional ns) err = %v, want failure before exec", err)
		}
	})

	t.Run("EPERM on an optional ns fails hard: a policy refused it, the kernel has it", func(t *testing.T) {
		for _, flag := range []int{unix.CLONE_NEWNET, unix.CLONE_NEWIPC, unix.CLONE_NEWUTS} {
			ops := newFakeChildOps()
			ops.unshareErrBy = map[int]error{flag: unix.EPERM}
			err := execChild(cfg, ops)
			if err == nil || errors.Is(err, errFakeExecReached) {
				t.Fatalf("execChild(EPERM on flag %#x) err = %v, want failure before exec", flag, err)
			}
		}
	})

	t.Run("EOPNOTSUPP on non-net optional ns fails hard", func(t *testing.T) {
		ops := newFakeChildOps()
		ops.unshareErrBy = map[int]error{unix.CLONE_NEWIPC: unix.EOPNOTSUPP}
		err := execChild(cfg, ops)
		if err == nil || errors.Is(err, errFakeExecReached) {
			t.Fatalf("execChild(EOPNOTSUPP on ipcns) err = %v, want failure before exec", err)
		}
	})

	t.Run("mandatory CLONE_NEWNS fails hard even on EINVAL or EPERM", func(t *testing.T) {
		for _, mntErr := range []error{unix.EINVAL, unix.EPERM} {
			ops := newFakeChildOps()
			ops.unshareMntErr = mntErr
			err := execChild(cfg, ops)
			if err == nil || errors.Is(err, errFakeExecReached) {
				t.Fatalf("execChild(CLONE_NEWNS %v) err = %v, want failure before exec", mntErr, err)
			}
		}
	})
}
