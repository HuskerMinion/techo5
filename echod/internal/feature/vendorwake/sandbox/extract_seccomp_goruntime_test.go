//go:build linux

package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// extractARMConditional are the syscalls the ARM parser filter allows only for some arguments
// (buildExtractARMFilter's clone, mmap2/mprotect, tgkill and fcntl/fcntl64 blocks).
var extractARMConditional = map[uint32]string{
	armSysClone:    "clone",
	armSysMmap2:    "mmap2",
	armSysMprotect: "mprotect",
	armSysTgkill:   "tgkill",
	armSysFcntl:    "fcntl",
	armSysFcntl64:  "fcntl64",
}

// extractARMGoRuntimeUnreached are the 32-bit ARM syscalls the Go runtime has that the confined
// parser child does not allow, each with why the child never makes it after confinement. A new
// one fails TestExtractARMCoversGoRuntimeSyscalls until it is allowed or added here with a reason.
var extractARMGoRuntimeUnreached = map[uint32]string{
	5:   "open: runtime start-up files only, before the filter",
	33:  "access: runtime start-up only, before the filter",
	37:  "kill: only when the runtime dies from a signal, which ends the child anyway",
	104: "setitimer: CPU profiler only, never turned on in the child",
	122: "uname: kernel version read at runtime start-up, before the filter",
	172: "prctl: only for naming memory mappings, off in vendorwake-exec (godebug.go)",
	180: "pread64: start-up files, and the re-read of the container CPU limit, off in vendorwake-exec (godebug.go updatemaxprocs=0)",
	219: "mincore: runtime start-up only, before the filter",
	257: "timer_create: CPU profiler only",
	258: "timer_settime: CPU profiler only",
	261: "timer_delete: CPU profiler only",
	281: "socket: Android logging only (GOOS=android), not linux",
	283: "connect: Android logging only (GOOS=android), not linux",
	322: "openat: runtime start-up files only, before the filter",
	359: "pipe2: not used by the runtime's poller on linux (it uses eventfd2)",
	409: "timer_settime64: CPU profiler only, and timer_create is not allowed",
	441: "epoll_pwait2: defined but not called by the runtime",
}

var (
	goAsmSys  = regexp.MustCompile(`(?m)^#define SYS_(\w+)\s+\(SYS_BASE \+ (\d+)\)`)
	goDefsSys = regexp.MustCompile(`(?m)^\s*SYS_(\w+)\s*=\s*(\d+)`)
)

// TestExtractARMCoversGoRuntimeSyscalls reads the 32-bit ARM syscalls of the Go runtime building
// this test and requires each one in the parser child's allow-list, its argument-filtered set, or
// extractARMGoRuntimeUnreached. The futex_time64 the runtime uses on kernels 5.1 and later (the
// Show 8 2nd gen on 6.18) was missing and killed the child on its first wait; this catches the next.
func TestExtractARMCoversGoRuntimeSyscalls(t *testing.T) {
	goroot := os.Getenv("GOROOT")
	if goroot == "" {
		out, err := exec.Command("go", "env", "GOROOT").Output()
		if err != nil {
			t.Skipf("no Go toolchain to read the runtime from: %v", err)
		}
		goroot = strings.TrimSpace(string(out))
	}
	sources := []struct {
		path string
		re   *regexp.Regexp
		// Each source is checked on its own: at least min syscalls read from it, among them sentinel,
		// so a change in one file's layout cannot hide behind the other's count.
		min      int
		sentinel string
	}{
		{filepath.Join(goroot, "src", "runtime", "sys_linux_arm.s"), goAsmSys, 20, "futex"},
		{filepath.Join(goroot, "src", "internal", "runtime", "syscall", "linux", "defs_linux_arm.go"), goDefsSys, 5, "EPOLL_PWAIT"},
	}
	allowed := map[uint32]string{}
	for _, sc := range extractARMAllowedSyscalls {
		allowed[sc.nr] = sc.name
	}
	for _, src := range sources {
		seen, sentinel := 0, false
		b, err := os.ReadFile(src.path)
		if err != nil {
			t.Fatalf("read the Go runtime's ARM syscalls: %v", err)
		}
		for _, m := range src.re.FindAllStringSubmatch(string(b), -1) {
			n, err := strconv.ParseUint(m[2], 10, 32)
			if err != nil {
				t.Fatalf("%s: SYS_%s = %q: %v", filepath.Base(src.path), m[1], m[2], err)
			}
			nr := uint32(n)
			seen++
			if m[1] == src.sentinel {
				sentinel = true
			}
			if _, ok := allowed[nr]; ok {
				continue
			}
			if _, ok := extractARMConditional[nr]; ok {
				continue
			}
			if _, ok := extractARMGoRuntimeUnreached[nr]; ok {
				continue
			}
			t.Errorf("Go runtime ARM syscall %s (%d, %s) is neither allowed for the parser child nor listed as unreached",
				m[1], nr, filepath.Base(src.path))
		}
		if seen < src.min || !sentinel {
			t.Errorf("read %d syscalls from %s (want at least %d, among them SYS_%s): its layout changed, update this test",
				seen, filepath.Base(src.path), src.min, src.sentinel)
		}
	}
}
