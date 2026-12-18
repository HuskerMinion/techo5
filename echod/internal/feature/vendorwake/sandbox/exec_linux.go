//go:build linux

package sandbox

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	childConfigFD      = 3
	helperNiceLevel    = 10
	helperMemlockBytes = 64 * 1024
)

// childOps abstracts the privileged OS operations performed by execChild so
// unit tests can verify step ordering, trace lines, rlimits, and execve
// arguments without root privileges.
type childOps interface {
	unshare(flags int) error
	mount(source, target, fstype string, flags uintptr, data string) error
	mkdir(path string, perm os.FileMode) error
	chmod(path string, perm os.FileMode) error
	createEmptyFile(path string, perm os.FileMode) error
	bindMountNoFollow(src, dst string, expectDir bool) error
	makeCharDevice(devPath string, major, minor uint32) error
	symlink(target, path string) error
	writeCPUInfo(rootDir string) error
	// ensureICUDir makes an empty usr/icu in the store's system tree when it has none (ensureICUDir).
	ensureICUDir(storeSystem string) error
	writeOOMScoreAdj(val []byte) error
	setpriority(which, who, prio int) error
	chroot(path string) error
	chdir(path string) error
	setrlimit(resource int, rlim *unix.Rlimit) error
	setgroups(gids []int) error
	setgid(gid int) error
	setuid(uid int) error
	getuid() int
	geteuid() int
	getgid() int
	getegid() int
	prctl(option int, arg2, arg3, arg4, arg5 uintptr) error
	verifyParentAlive(parentPID int) error
	installSeccompFilter(logOnly bool) error
	writeStderr(p []byte)
	exec(argv0 string, argv, envv []string) error
	// cloexecInherited marks every descriptor above 2 close-on-exec, so nothing echod or a launch
	// script left open (a directory, a socket) reaches the helper.
	cloexecInherited() error
	// joinMemoryCgroup puts this process (and so the helper after execve) under a memory cgroup with
	// the given limit, using mnt as a scratch mount point. It reports false when the kernel has no
	// memory controller.
	joinMemoryCgroup(mnt string, limit uint64) (bool, error)
}

type realChildOps struct{}

func (realChildOps) unshare(flags int) error { return unix.Unshare(flags) }
func (realChildOps) mount(source, target, fstype string, flags uintptr, data string) error {
	return unix.Mount(source, target, fstype, flags, data)
}
func (realChildOps) mkdir(path string, perm os.FileMode) error { return os.Mkdir(path, perm) }
func (realChildOps) chmod(path string, perm os.FileMode) error { return os.Chmod(path, perm) }
func (realChildOps) createEmptyFile(path string, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	return f.Close()
}
func (realChildOps) bindMountNoFollow(src, dst string, expectDir bool) error {
	return bindMountNoFollow(src, dst, expectDir)
}
func (realChildOps) makeCharDevice(devPath string, major, minor uint32) error {
	return makeCharDevice(devPath, major, minor)
}

func (realChildOps) symlink(target, path string) error     { return os.Symlink(target, path) }
func (realChildOps) writeCPUInfo(rootDir string) error     { return writeCPUInfoFiles(rootDir) }
func (realChildOps) ensureICUDir(storeSystem string) error { return ensureICUDir(storeSystem) }
func (realChildOps) writeOOMScoreAdj(val []byte) error {
	return os.WriteFile("/proc/self/oom_score_adj", val, 0)
}
func (realChildOps) setpriority(which, who, prio int) error {
	return unix.Setpriority(which, who, prio)
}
func (realChildOps) chroot(path string) error { return unix.Chroot(path) }
func (realChildOps) chdir(path string) error  { return unix.Chdir(path) }
func (realChildOps) setrlimit(resource int, rlim *unix.Rlimit) error {
	return unix.Setrlimit(resource, rlim)
}

// Use Go's stdlib syscall credential helpers so Linux applies setgroups,
// setgid, and setuid across all runtime OS threads rather than only one thread.
func (realChildOps) setgroups(gids []int) error { return syscall.Setgroups(gids) }
func (realChildOps) setgid(gid int) error       { return syscall.Setgid(gid) }
func (realChildOps) setuid(uid int) error       { return syscall.Setuid(uid) }
func (realChildOps) getuid() int                { return unix.Getuid() }
func (realChildOps) geteuid() int               { return unix.Geteuid() }
func (realChildOps) getgid() int                { return unix.Getgid() }
func (realChildOps) getegid() int               { return unix.Getegid() }
func (realChildOps) prctl(option int, arg2, arg3, arg4, arg5 uintptr) error {
	return unix.Prctl(option, arg2, arg3, arg4, arg5)
}
func (realChildOps) verifyParentAlive(parentPID int) error {
	return verifyParentAlive(parentPID)
}
func (realChildOps) installSeccompFilter(logOnly bool) error {
	return installSeccompFilter(logOnly)
}
func (realChildOps) cloexecInherited() error { return cloexecInherited() }
func (realChildOps) joinMemoryCgroup(mnt string, limit uint64) (bool, error) {
	return joinMemoryCgroup(mnt, limit)
}
func (realChildOps) writeStderr(p []byte) {
	// Raw write(2) avoids Go allocations and is safe to call after seccomp is
	// installed because write is unconditionally in the allow-list.
	_, _ = unix.Write(2, p)
}
func (realChildOps) exec(argv0 string, argv, envv []string) error {
	return unix.Exec(argv0, argv, envv)
}

// ExecChild runs inside the standalone vendorwake-exec binary. It pins itself
// to one OS thread, reads the validated configuration from fd 3, builds the
// read-only chroot and namespaces, tunes OOM/scheduling priority, applies
// resource limits, drops privileges, arms PR_SET_PDEATHSIG, enables
// NO_NEW_PRIVS, installs the ARM seccomp allow-list filter, and execs
// /pryon_stream. Any failure returns an error so the process exits non-zero and
// never executes the helper unsandboxed.
func ExecChild() error {
	// Namespaces, PR_SET_PDEATHSIG, PR_SET_NO_NEW_PRIVS, and seccomp are
	// per-thread attributes on Linux, so every sandbox step and the final
	// execve must stay on one OS thread.
	runtime.LockOSThread()

	if unix.Geteuid() != 0 {
		return errors.New("vendorwake-exec requires root privileges")
	}

	cfgFile := os.NewFile(uintptr(childConfigFD), "vendor-wake-config")
	if cfgFile == nil {
		return errors.New("missing config pipe on fd 3")
	}
	cfg, err := DecodeChildConfig(cfgFile)
	closeErr := cfgFile.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return fmt.Errorf("close config pipe: %w", closeErr)
	}

	return execChild(cfg, realChildOps{})
}

func execChild(cfg ChildConfig, ops childOps) error {
	traceStep := func(step int, name string) {
		if cfg.Trace {
			ops.writeStderr([]byte(fmt.Sprintf("vendor-wake: step %d %s ok\n", step, name)))
		}
	}

	// Build argv and env before chroot, rlimits, and seccomp so no allocations
	// or lookups happen between installing the filter and calling execve.
	//
	// Memory is capped two ways. Where the kernel has a memory cgroup (step 2b),
	// the launcher joins one with the limit before execve, so the cap holds from
	// the first instruction of the adopted vendor linker. RLIMIT_AS is also
	// passed to /pryon_stream via -A <bytes> rather than set here: a 32-bit Go
	// runtime reserves a large virtual address arena (> 256 MiB), so setting
	// RLIMIT_AS in the launcher can make Go allocations or the kernel's
	// execve/linker mappings fail past the point of no return. -A is weaker:
	// the adopted vendor linker and libc run before pryon_stream's main sets it
	// and could skip or undo it, so without a memory cgroup the cap holds for
	// libpryon only, not against the vendor linker or libc.
	args := make([]string, 0, 5+2*len(cfg.ExtraManifests)+2*len(cfg.Properties)+1)
	args = append(args, "/pryon_stream")
	if !cfg.NoMemoryLimit && cfg.MemoryLimitBytes > 0 {
		args = append(args, "-A", strconv.FormatUint(cfg.MemoryLimitBytes, 10))
	}
	args = append(args, "-m", cfg.Manifest)
	for _, m := range cfg.ExtraManifests {
		args = append(args, "-m", m)
	}
	for _, prop := range cfg.Properties {
		args = append(args, "-p", prop)
	}
	if cfg.Verbose {
		args = append(args, "-v")
	}
	env := []string{
		"LD_LIBRARY_PATH=/system/lib",
		"ANDROID_ROOT=/system",
		"ANDROID_DATA=/nonexistent",
		"PATH=/system/bin",
	}
	if cfg.Trace {
		env = append(env, "VENDORWAKE_TRACE=1")
	}

	// Pre-format post-seccomp trace lines so no Go heap allocations happen
	// after installSeccompFilter.
	var step15Trace, step16Trace []byte
	if cfg.Trace {
		step15Trace = []byte("vendor-wake: step 15 seccomp ok\n")
		step16Trace = []byte(fmt.Sprintf("vendor-wake: step 16 pre-exec ok (%s)\n", formatRlimitsSummary(cfg)))
	}

	// 0. Nothing inherited beyond stdin, stdout and stderr crosses execve.
	if err := ops.cloexecInherited(); err != nil {
		return fmt.Errorf("mark inherited descriptors close-on-exec: %w", err)
	}
	traceStep(0, "cloexec")

	// 1. Detach into a private mount namespace. This step is mandatory and
	// never retried without CLONE_NEWNS.
	if err := ops.unshare(unix.CLONE_NEWNS); err != nil {
		return fmt.Errorf("unshare(CLONE_NEWNS): %w", err)
	}
	traceStep(1, "unshare-mnt")

	// 2. Make / recursively private so mount changes never propagate to the host.
	if err := ops.mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make / recursively private: %w", err)
	}
	traceStep(2, "mount-private")

	// 2b. Join the memory cgroup (the empty sandbox root is the scratch mount
	// point; it is unmounted again before step 3 mounts the tmpfs there).
	if !cfg.NoMemoryLimit && cfg.MemoryLimitBytes > 0 {
		ok, err := ops.joinMemoryCgroup(cfg.RootDir, cfg.MemoryLimitBytes)
		if err != nil {
			return fmt.Errorf("memory cgroup: %w", err)
		}
		if !ok {
			ops.writeStderr([]byte("vendor-wake: memory cgroup unavailable; RLIMIT_AS in the helper only\n"))
		}
		traceStep(2, "memcg")
	}

	// 3. Mount a small tmpfs at the fixed sandbox root directory.
	if err := ops.mount("tmpfs", cfg.RootDir, "tmpfs", unix.MS_NOSUID, "size=1m,mode=0755"); err != nil {
		return fmt.Errorf("mount tmpfs at %s: %w", cfg.RootDir, err)
	}
	traceStep(3, "mount-tmpfs")

	// 4. Bind-mount <store>/vendor-wake/system read-only, nosuid, nodev at
	// root/system via an O_PATH|O_NOFOLLOW fd so a swapped symlink cannot
	// redirect the bind.
	dstSystem := filepath.Join(cfg.RootDir, "system")
	if err := ops.mkdir(dstSystem, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dstSystem, err)
	}
	if err := ops.chmod(dstSystem, 0o755); err != nil {
		return fmt.Errorf("chmod %s: %w", dstSystem, err)
	}
	// The Echo Show 8 2nd gen's Fire OS libc (Android 9) looks for ICU's data in /system/usr/icu when
	// the engine's libraries load, and with no such directory it reads entry -2 of a list it never
	// made and the helper dies before main (SIGSEGV at 0xfffffff8, #866). An empty directory is enough:
	// libc then finds no ICU and goes on without it. It goes in the store, made here as root before the
	// store is bound read-only.
	if err := ops.ensureICUDir(cfg.StoreSystem); err != nil {
		return err
	}
	if err := ops.bindMountNoFollow(cfg.StoreSystem, dstSystem, true); err != nil {
		return err
	}
	traceStep(4, "bind-system")

	// 5. Bind-mount the helper binary read-only, nosuid, nodev at
	// root/pryon_stream via an O_PATH|O_NOFOLLOW fd.
	dstHelper := filepath.Join(cfg.RootDir, "pryon_stream")
	if err := ops.createEmptyFile(dstHelper, 0o555); err != nil {
		return fmt.Errorf("create mount point %s: %w", dstHelper, err)
	}
	if err := ops.bindMountNoFollow(cfg.HelperPath, dstHelper, false); err != nil {
		return err
	}
	traceStep(5, "bind-helper")

	// 6. Create root/dev containing only null (1,3) and urandom (1,9) with mode 0666.
	dstDev := filepath.Join(cfg.RootDir, "dev")
	if err := ops.mkdir(dstDev, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dstDev, err)
	}
	if err := ops.chmod(dstDev, 0o755); err != nil {
		return fmt.Errorf("chmod %s: %w", dstDev, err)
	}
	if err := ops.makeCharDevice(filepath.Join(dstDev, "null"), 1, 3); err != nil {
		return err
	}
	if err := ops.makeCharDevice(filepath.Join(dstDev, "urandom"), 1, 9); err != nil {
		return err
	}
	// A fake /proc holding only self/exe, a link to the helper: the unit's own bionic linker stats and
	// reads /proc/self/exe at start and stops before main without it (seen on the Dot 3's Fire OS 6
	// linker), while a real procfs would show the helper the whole device (no PID namespace on the
	// 4.4 kernels). It is part of the read-only tmpfs root: nothing else is there.
	dstProcSelf := filepath.Join(cfg.RootDir, "proc", "self")
	if err := ops.mkdir(filepath.Join(cfg.RootDir, "proc"), 0o555); err != nil {
		return fmt.Errorf("mkdir proc: %w", err)
	}
	if err := ops.mkdir(dstProcSelf, 0o555); err != nil {
		return fmt.Errorf("mkdir proc/self: %w", err)
	}
	if err := ops.symlink("/pryon_stream", filepath.Join(dstProcSelf, "exe")); err != nil {
		return fmt.Errorf("symlink proc/self/exe: %w", err)
	}
	// The engine's ONNX runtime (cpuinfo) reads the CPU count and features at model load and refuses
	// to start without them. Give it copies of exactly those files in the read-only root: the CPU
	// count, and /proc/cpuinfo reduced to the architecture and feature lines (no serial or board).
	if err := ops.writeCPUInfo(cfg.RootDir); err != nil {
		return err
	}
	traceStep(6, "mknod-dev")

	// 7. Remount the tmpfs root read-only and nosuid (without MS_NODEV so /dev/null
	// and /dev/urandom remain usable inside the chroot).
	if err := ops.mount("", cfg.RootDir, "", unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID, ""); err != nil {
		return fmt.Errorf("remount tmpfs %s read-only: %w", cfg.RootDir, err)
	}
	traceStep(7, "remount-ro")

	// 8. Mark the helper as first to be killed under memory pressure (while /proc
	// is still visible and before dropping privileges) and lower its CPU priority
	// to nice 10 so it yields to real-time audio and UI work.
	if err := ops.writeOOMScoreAdj([]byte("1000\n")); err != nil {
		return fmt.Errorf("write /proc/self/oom_score_adj: %w", err)
	}
	if err := ops.setpriority(unix.PRIO_PROCESS, 0, helperNiceLevel); err != nil {
		return fmt.Errorf("setpriority(nice=%d): %w", helperNiceLevel, err)
	}
	traceStep(8, "oom-nice")

	// 9. Enter private network, IPC, and UTS namespaces where the kernel supports
	// them; older Amazon 3.18/4.4/4.9 kernels omit some namespaces and rely on
	// the seccomp allow-list instead.
	if err := unshareOptional(ops, "net", unix.CLONE_NEWNET, true); err != nil {
		return err
	}
	if err := unshareOptional(ops, "ipc", unix.CLONE_NEWIPC, false); err != nil {
		return err
	}
	if err := unshareOptional(ops, "uts", unix.CLONE_NEWUTS, false); err != nil {
		return err
	}
	traceStep(9, "unshare-opt")

	// 10. Chroot into the prepared root and move working directory to /.
	// Intentionally do NOT mount /proc inside the chroot: exposing procfs
	// widens the kernel attack surface (/proc/self/mem, /proc/self/exe, host
	// and namespace metadata, sysctls) and neither pryon_stream nor
	// libpryon.so needs it. All setup steps that touch /proc (/proc/self/fd/N
	// for O_PATH bind mounts and /proc/self/oom_score_adj) complete before
	// this chroot.
	//
	// Bionic linker note: the unit's /system/bin/linker stats and reads
	// /proc/self/exe at start and fails without it, so step 6 puts a fake
	// /proc/self/exe (a link to /pryon_stream) in the root; a real procfs is
	// never mounted. /dev/__properties__ missing reads as no properties.
	if err := ops.chroot(cfg.RootDir); err != nil {
		return fmt.Errorf("chroot(%s): %w", cfg.RootDir, err)
	}
	if err := ops.chdir("/"); err != nil {
		return fmt.Errorf("chdir(/): %w", err)
	}
	traceStep(10, "chroot")

	// 11. Apply resource limits before dropping privileges (RLIMIT_AS is
	// applied by pryon_stream itself via -A after execve).
	if err := applyResourceLimits(cfg, ops); err != nil {
		return err
	}
	traceStep(11, "rlimits")

	// 12. Drop supplementary groups, GID, and UID, then verify real and effective IDs.
	if err := ops.setgroups([]int{}); err != nil {
		return fmt.Errorf("setgroups(empty): %w", err)
	}
	if err := ops.setgid(cfg.GID); err != nil {
		return fmt.Errorf("setgid(%d): %w", cfg.GID, err)
	}
	if err := ops.setuid(cfg.UID); err != nil {
		return fmt.Errorf("setuid(%d): %w", cfg.UID, err)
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
	traceStep(12, "drop-privs")

	// 13. Arm PR_SET_PDEATHSIG(SIGKILL) AFTER setuid because changing credentials
	// clears the parent-death signal, then verify the parent is still alive so
	// we cannot survive if the parent exited before prctl ran.
	if err := ops.prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_PDEATHSIG): %w", err)
	}
	if err := ops.verifyParentAlive(cfg.ParentPID); err != nil {
		return err
	}
	traceStep(13, "pdeathsig")

	// 14. Prevent regaining privileges across execve and enable unprivileged seccomp.
	if err := ops.prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", err)
	}
	traceStep(14, "no-new-privs")

	// 15. Install the 32-bit ARM seccomp-bpf allow-list filter.
	if cfg.SeccompLog {
		ops.writeStderr([]byte("vendor-wake: WARNING: seccomp log-only mode enabled (VENDORWAKE_SECCOMP_LOG=1); disallowed syscalls will be logged and allowed\n"))
	}
	if err := ops.installSeccompFilter(cfg.SeccompLog); err != nil {
		return err
	}
	if len(step15Trace) > 0 {
		ops.writeStderr(step15Trace)
	}

	// 16. Replace this process with the sandboxed bionic helper.
	if len(step16Trace) > 0 {
		ops.writeStderr(step16Trace)
	}
	if err := ops.exec("/pryon_stream", args, env); err != nil {
		return fmt.Errorf("exec /pryon_stream: %w", err)
	}
	return errors.New("exec /pryon_stream returned unexpectedly")
}

// bindMountNoFollow validates that no component of src is a symlink, opens src
// with O_PATH|O_NOFOLLOW to pin its dentry/inode, verifies its file type via
// fstat, and bind-mounts /proc/self/fd/N read-only, nosuid, nodev at dst.
func bindMountNoFollow(src, dst string, expectDir bool) error {
	if err := rejectSymlinkPath(src); err != nil {
		return fmt.Errorf("verify bind source %s: %w", src, err)
	}

	flags := unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC
	if expectDir {
		flags |= unix.O_DIRECTORY
	}
	fd, err := unix.Open(src, flags|unix.O_CLOEXEC, 0) // flags has it already; said here for the source check
	if err != nil {
		return fmt.Errorf("open bind source %s with O_PATH|O_NOFOLLOW: %w", src, err)
	}
	defer unix.Close(fd)

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("fstat bind source %s: %w", src, err)
	}
	fileType := st.Mode & unix.S_IFMT
	if expectDir && fileType != unix.S_IFDIR {
		return fmt.Errorf("bind source %s is not a directory", src)
	}
	if !expectDir && fileType != unix.S_IFREG {
		return fmt.Errorf("bind source %s is not a regular file", src)
	}

	fdPath := fmt.Sprintf("/proc/self/fd/%d", fd)
	if err := unix.Mount(fdPath, dst, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind-mount %s to %s: %w", src, dst, err)
	}
	if err := unix.Mount("", dst, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, ""); err != nil {
		return fmt.Errorf("remount %s read-only: %w", dst, err)
	}
	return nil
}

const (
	optionalNSUnavailablePrefix = "vendor-wake: this kernel has no "
	optionalNSUnavailableSuffix = " namespace; the helper runs without it"
)

func isKnownOptionalNS(name string) bool {
	switch name {
	case "pid", "net", "ipc", "uts":
		return true
	default:
		return false
	}
}

func optionalNSUnavailableLine(name string) string {
	return optionalNSUnavailablePrefix + name + optionalNSUnavailableSuffix
}

func parseOptionalNSUnavailableLine(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, optionalNSUnavailablePrefix)
	if !ok {
		return "", false
	}
	ns, ok := strings.CutSuffix(rest, optionalNSUnavailableSuffix)
	if !ok || !isKnownOptionalNS(ns) {
		return "", false
	}
	return ns, true
}

// isOptionalNSUnavailable is a kernel built without the namespace (EINVAL, ENOSYS; EOPNOTSUPP for net
// on some). EPERM is not one: a root process refused a namespace means a policy said no, and the helper
// is not run with less than it asked for on that say-so.
func isOptionalNSUnavailable(err error, allowOpNotSupp bool) bool {
	return errors.Is(err, unix.EINVAL) ||
		errors.Is(err, unix.ENOSYS) ||
		(allowOpNotSupp && errors.Is(err, unix.EOPNOTSUPP))
}

func unshareOptional(ops childOps, name string, flag int, allowOpNotSupp bool) error {
	if err := ops.unshare(flag); err != nil {
		if isOptionalNSUnavailable(err, allowOpNotSupp) {
			ops.writeStderr([]byte(optionalNSUnavailableLine(name) + "\n"))
			return nil
		}
		return fmt.Errorf("unshare(%sns): %w", name, err)
	}
	ops.writeStderr([]byte(fmt.Sprintf("vendor-wake: %sns enabled\n", name)))
	return nil
}

func verifyParentAlive(parentPID int) error {
	// Inside CLONE_NEWPID, this process is PID 1 and the parent lives in an
	// outer namespace, so getppid() is always 0. Probe stdin (fd 0) for HUP/ERR
	// to detect a parent that exited before PR_SET_PDEATHSIG was installed.
	if unix.Getpid() == 1 {
		fds := []unix.PollFd{{Fd: 0, Events: unix.POLLIN}}
		n, err := unix.Poll(fds, 0)
		if err != nil && !errors.Is(err, unix.EINTR) {
			return fmt.Errorf("poll stdin for parent liveness: %w", err)
		}
		if n > 0 && fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0 {
			return errors.New("parent exited before sandbox setup completed (stdin closed)")
		}
		return nil
	}
	if got := unix.Getppid(); got != parentPID {
		return fmt.Errorf("parent exited before sandbox setup completed (ppid=%d, want %d)", got, parentPID)
	}
	return nil
}

func makeCharDevice(devPath string, major, minor uint32) error {
	if err := unix.Mknod(devPath, unix.S_IFCHR|0o666, int(unix.Mkdev(major, minor))); err != nil {
		return fmt.Errorf("mknod %s: %w", devPath, err)
	}
	// Explicitly chmod so a restrictive umask cannot block the unprivileged UID.
	if err := os.Chmod(devPath, 0o666); err != nil {
		return fmt.Errorf("chmod %s: %w", devPath, err)
	}
	return nil
}

type rlimitSpec struct {
	name string
	res  int
	rlim unix.Rlimit
}

func launcherResourceLimits(cfg ChildConfig) []rlimitSpec {
	// RLIMIT_AS is intentionally omitted here and applied inside pryon_stream
	// via -A <bytes> after execve so the Go launcher's own virtual address
	// reservation cannot trigger a kernel SIGKILL during execve.
	limits := []rlimitSpec{
		{"RLIMIT_NOFILE", unix.RLIMIT_NOFILE, unix.Rlimit{Cur: DefaultNofileLimit, Max: DefaultNofileLimit}},
		{"RLIMIT_NPROC", unix.RLIMIT_NPROC, unix.Rlimit{Cur: DefaultNprocLimit, Max: DefaultNprocLimit}},
		{"RLIMIT_CORE", unix.RLIMIT_CORE, unix.Rlimit{Cur: 0, Max: 0}},
		{"RLIMIT_FSIZE", unix.RLIMIT_FSIZE, unix.Rlimit{Cur: 0, Max: 0}},
		// Pinned so a limit echod might raise one day (real-time audio) never reaches the helper:
		// no SCHED_FIFO/RR, no nice below its own, and little locked memory.
		{"RLIMIT_RTPRIO", unix.RLIMIT_RTPRIO, unix.Rlimit{Cur: 0, Max: 0}},
		{"RLIMIT_NICE", unix.RLIMIT_NICE, unix.Rlimit{Cur: 0, Max: 0}},
		{"RLIMIT_MEMLOCK", unix.RLIMIT_MEMLOCK, unix.Rlimit{Cur: helperMemlockBytes, Max: helperMemlockBytes}},
	}
	// Omit RLIMIT_CPU by default (CPULimitSeconds == 0): a long-running wake-word
	// stream would otherwise be killed after accumulating N hours of healthy CPU
	// time, while nice 10 already prevents it from starving audio or UI work.
	// Only install RLIMIT_CPU when a caller explicitly requests a finite cap.
	if cfg.CPULimitSeconds > 0 {
		cpuHard := cfg.CPULimitSeconds + 60
		if cfg.CPULimitSeconds > math.MaxUint64-60 {
			cpuHard = math.MaxUint64
		}
		limits = append(limits, rlimitSpec{
			name: "RLIMIT_CPU",
			res:  unix.RLIMIT_CPU,
			rlim: unix.Rlimit{Cur: cfg.CPULimitSeconds, Max: cpuHard},
		})
	}
	return limits
}

func applyResourceLimits(cfg ChildConfig, ops childOps) error {
	for _, item := range launcherResourceLimits(cfg) {
		r := item.rlim
		if err := ops.setrlimit(item.res, &r); err != nil {
			return fmt.Errorf("setrlimit(%s): %w", item.name, err)
		}
	}
	return nil
}

func formatRlimitsSummary(cfg ChildConfig) string {
	cpu := "unset"
	if cfg.CPULimitSeconds > 0 {
		cpuHard := cfg.CPULimitSeconds + 60
		if cfg.CPULimitSeconds > math.MaxUint64-60 {
			cpuHard = math.MaxUint64
		}
		cpu = fmt.Sprintf("%d/%d", cfg.CPULimitSeconds, cpuHard)
	}
	helperAS := "unset"
	if !cfg.NoMemoryLimit && cfg.MemoryLimitBytes > 0 {
		helperAS = strconv.FormatUint(cfg.MemoryLimitBytes, 10)
	}
	return fmt.Sprintf("nofile=%d nproc=%d core=0 fsize=0 rtprio=0 nice=0 memlock=%d cpu=%s helper_as=%s",
		DefaultNofileLimit, DefaultNprocLimit, helperMemlockBytes, cpu, helperAS)
}

// cpuinfoKeepPrefixes are the /proc/cpuinfo lines copied into the sandbox root. Anything else (Serial,
// Hardware, Revision, board names) stays out.
var cpuinfoKeepPrefixes = []string{"processor", "model name", "Processor", "BogoMIPS", "Features", "CPU "}

// filterCPUInfo keeps only architecture/feature lines and the blank separators of /proc/cpuinfo.
func filterCPUInfo(in []byte) []byte {
	var out []byte
	for _, line := range strings.Split(string(in), "\n") {
		keep := line == ""
		for _, p := range cpuinfoKeepPrefixes {
			if strings.HasPrefix(line, p) {
				keep = true
				break
			}
		}
		if keep {
			out = append(out, line...)
			out = append(out, '\n')
		}
	}
	return out
}

// writeCPUInfoFiles creates root/proc/cpuinfo and root/sys/devices/system/cpu/{possible,present,online}
// from the host's files, before the root is remounted read-only. The Echo Show 8 2nd gen's engine reads
// online and will not load its model without it ("Unable to initialize CPUInfo", #866).
func writeCPUInfoFiles(rootDir string) error {
	info, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return fmt.Errorf("read /proc/cpuinfo: %w", err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "proc", "cpuinfo"), filterCPUInfo(info), 0o444); err != nil {
		return fmt.Errorf("write proc/cpuinfo: %w", err)
	}
	cpuDir := filepath.Join(rootDir, "sys", "devices", "system", "cpu")
	if err := os.MkdirAll(cpuDir, 0o555); err != nil {
		return fmt.Errorf("mkdir %s: %w", cpuDir, err)
	}
	for _, name := range []string{"possible", "present", "online"} {
		data, err := os.ReadFile("/sys/devices/system/cpu/" + name)
		if err != nil {
			return fmt.Errorf("read cpu %s: %w", name, err)
		}
		if len(data) > 64 {
			return fmt.Errorf("cpu %s too long", name)
		}
		if err := os.WriteFile(filepath.Join(cpuDir, name), data, 0o444); err != nil {
			return fmt.Errorf("write cpu %s: %w", name, err)
		}
	}
	return nil
}

// ensureICUDir makes storeSystem/usr/icu, empty, when it is not there, refusing a symlink at usr or
// usr/icu so nothing outside the store is touched. See the bind of the store's system tree.
func ensureICUDir(storeSystem string) error {
	dir := storeSystem
	for _, name := range []string{"usr", "icu"} {
		dir = filepath.Join(dir, name)
		st, err := os.Lstat(dir)
		switch {
		case err == nil && st.IsDir():
			if st.Mode().Perm()&0o005 != 0o005 { // the helper's user must read and search it
				if err := os.Chmod(dir, st.Mode().Perm()|0o055); err != nil {
					return fmt.Errorf("chmod %s: %w", dir, err)
				}
			}
			continue
		case err == nil:
			return fmt.Errorf("%s is not a directory", dir)
		case !errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("stat %s: %w", dir, err)
		}
		if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("mkdir %s: %w", dir, err)
		}
		// Made, or made by another start in between: it must be a directory (not a symlink) the helper's
		// own user can read and search whatever umask echod runs under, or libc fails its scan of usr/icu
		// and the helper dies as before.
		st, err = os.Lstat(dir)
		if err != nil || !st.IsDir() {
			return fmt.Errorf("%s is not a directory after mkdir: %v", dir, err)
		}
		if st.Mode().Perm() != 0o755 {
			if err := os.Chmod(dir, 0o755); err != nil {
				return fmt.Errorf("chmod %s: %w", dir, err)
			}
		}
	}
	return nil
}

// cloexecInherited sets FD_CLOEXEC on every open descriptor above 2. Go's os/exec closes only
// descriptors that already have it, and close_range is newer than these kernels; closing outright
// would also pull descriptors out from under the Go runtime, which still runs until execve.
func cloexecInherited() error {
	d, err := os.Open("/proc/self/fd")
	if err != nil {
		return err
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		return err
	}
	for _, n := range names {
		fd, err := strconv.Atoi(n)
		if err != nil {
			return fmt.Errorf("unexpected /proc/self/fd entry %q", n)
		}
		if fd <= 2 {
			continue
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil && !errors.Is(err, unix.EBADF) {
			return fmt.Errorf("fd %d: %w", fd, err) // EBADF: the listing's own descriptor, closed above
		}
	}
	return nil
}

// memoryCgroupName is the helper's cgroup under the memory hierarchy; one helper runs at a time.
const memoryCgroupName = "techo5-vendorwake"

// joinMemoryCgroup is ops.joinMemoryCgroup. It uses a memory hierarchy already mounted if there is
// one, else mounts the v1 memory controller at mnt for the moment it takes (in this private mount
// namespace) and lazily unmounts it again. Any failure once the controller exists fails closed.
func joinMemoryCgroup(mnt string, limit uint64) (bool, error) {
	if !memoryControllerEnabled() {
		return false, nil
	}
	base, mounted := memoryHierarchy(), false
	if base == "" {
		if err := unix.Mount("cgroup", mnt, "cgroup", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "memory"); err != nil {
			return false, fmt.Errorf("mount the memory controller: %w", err)
		}
		base, mounted = mnt, true
	}
	err := enterMemoryCgroup(filepath.Join(base, memoryCgroupName), limit)
	if mounted {
		if uerr := unix.Unmount(mnt, unix.MNT_DETACH); uerr != nil && err == nil {
			err = fmt.Errorf("unmount the scratch memory hierarchy: %w", uerr)
		}
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func enterMemoryCgroup(dir string, limit uint64) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if st, err := os.Lstat(dir); err != nil {
		return err
	} else if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	v := strconv.FormatUint(limit, 10)
	if err := writeExisting(filepath.Join(dir, "memory.limit_in_bytes"), v); err != nil {
		return fmt.Errorf("memory.limit_in_bytes: %w", err)
	}
	// With swap accounting, swap counts as well (it must not be below limit_in_bytes, so it goes second).
	if err := writeExisting(filepath.Join(dir, "memory.memsw.limit_in_bytes"), v); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("memory.memsw.limit_in_bytes: %w", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "memory.limit_in_bytes"))
	if err != nil {
		return err
	}
	if n, err := strconv.ParseUint(strings.TrimSpace(string(got)), 10, 64); err != nil || n == 0 || n > limit {
		return fmt.Errorf("memory.limit_in_bytes reads back %q, want at most %d", strings.TrimSpace(string(got)), limit)
	}
	// cgroup.procs moves every thread of this process; the helper inherits the group across execve.
	if err := writeExisting(filepath.Join(dir, "cgroup.procs"), strconv.Itoa(unix.Getpid())); err != nil {
		return fmt.Errorf("cgroup.procs: %w", err)
	}
	return nil
}

// memoryControllerEnabled reads /proc/cgroups for an enabled memory controller.
func memoryControllerEnabled() bool {
	b, err := os.ReadFile("/proc/cgroups")
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) == 4 && f[0] == "memory" && f[3] == "1" {
			return true
		}
	}
	return false
}

// memoryHierarchy is where a v1 hierarchy holding the memory controller is mounted, or "".
func memoryHierarchy() string {
	b, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || f[2] != "cgroup" {
			continue
		}
		for _, o := range strings.Split(f[3], ",") {
			if o == "memory" {
				return f[1]
			}
		}
	}
	return ""
}

// writeExisting writes v to a control file that must already exist (cgroupfs makes them; nothing
// is created by mistake in a plain directory).
func writeExisting(path, v string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(v)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
