//go:build linux

package sandbox

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

var errFakeExecReached = errors.New("fake exec reached")

type fakeChildOps struct {
	uid           int
	gid           int
	unshareOptErr error
	rlimits       map[int]unix.Rlimit
	seccompCalled bool
	seccompLog    bool
	stderr        bytes.Buffer
	execPath      string
	execArgs      []string
	execEnv       []string
}

func newFakeChildOps() *fakeChildOps {
	return &fakeChildOps{
		rlimits: make(map[int]unix.Rlimit),
	}
}

func (f *fakeChildOps) unshare(flags int) error {
	if flags != unix.CLONE_NEWNS && f.unshareOptErr != nil {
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
		"vendor-wake: step 1 unshare-mnt ok",
		"vendor-wake: step 2 mount-private ok",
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
		"vendor-wake: step 16 pre-exec ok (nofile=32 nproc=8 core=0 fsize=0 cpu=unset helper_as=536870912)",
	}
	if !slices.Equal(stepLines, wantSteps) {
		t.Fatalf("trace step lines mismatch:\n got:\n%s\nwant:\n%s",
			strings.Join(stepLines, "\n"), strings.Join(wantSteps, "\n"))
	}

	if _, hasAS := ops.rlimits[unix.RLIMIT_AS]; hasAS {
		t.Error("launcher unexpectedly set RLIMIT_AS; it must be delegated to pryon_stream -A")
	}
	for _, res := range []int{unix.RLIMIT_NOFILE, unix.RLIMIT_NPROC, unix.RLIMIT_CORE, unix.RLIMIT_FSIZE} {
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
