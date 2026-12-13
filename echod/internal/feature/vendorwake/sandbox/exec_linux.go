//go:build linux

package sandbox

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

const (
	childConfigFD   = 3
	helperNiceLevel = 10
)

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

	// Build argv and env before chroot, rlimits, and seccomp so no allocations
	// or lookups happen between installing the filter and calling execve.
	args := make([]string, 0, 3+2*len(cfg.Properties)+1)
	args = append(args, "/pryon_stream", "-m", cfg.Manifest)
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

	// 1. Detach into a private mount namespace. This step is mandatory and
	// never retried without CLONE_NEWNS.
	if err := unix.Unshare(unix.CLONE_NEWNS); err != nil {
		return fmt.Errorf("unshare(CLONE_NEWNS): %w", err)
	}

	// 2. Make / recursively private so mount changes never propagate to the host.
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make / recursively private: %w", err)
	}

	// 3. Mount a small tmpfs at the fixed sandbox root directory.
	if err := unix.Mount("tmpfs", cfg.RootDir, "tmpfs", unix.MS_NOSUID, "size=1m,mode=0755"); err != nil {
		return fmt.Errorf("mount tmpfs at %s: %w", cfg.RootDir, err)
	}

	// 4. Bind-mount <store>/vendor-wake/system read-only, nosuid, nodev at
	// root/system via an O_PATH|O_NOFOLLOW fd so a swapped symlink cannot
	// redirect the bind.
	dstSystem := filepath.Join(cfg.RootDir, "system")
	if err := os.Mkdir(dstSystem, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dstSystem, err)
	}
	if err := os.Chmod(dstSystem, 0o755); err != nil {
		return fmt.Errorf("chmod %s: %w", dstSystem, err)
	}
	if err := bindMountNoFollow(cfg.StoreSystem, dstSystem, true); err != nil {
		return err
	}

	// 5. Bind-mount the helper binary read-only, nosuid, nodev at
	// root/pryon_stream via an O_PATH|O_NOFOLLOW fd.
	dstHelper := filepath.Join(cfg.RootDir, "pryon_stream")
	mountFile, err := os.OpenFile(dstHelper, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o555)
	if err != nil {
		return fmt.Errorf("create mount point %s: %w", dstHelper, err)
	}
	if err := mountFile.Close(); err != nil {
		return fmt.Errorf("close mount point %s: %w", dstHelper, err)
	}
	if err := bindMountNoFollow(cfg.HelperPath, dstHelper, false); err != nil {
		return err
	}

	// 6. Create root/dev containing only null (1,3) and urandom (1,9) with mode 0666.
	dstDev := filepath.Join(cfg.RootDir, "dev")
	if err := os.Mkdir(dstDev, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dstDev, err)
	}
	if err := os.Chmod(dstDev, 0o755); err != nil {
		return fmt.Errorf("chmod %s: %w", dstDev, err)
	}
	if err := makeCharDevice(filepath.Join(dstDev, "null"), 1, 3); err != nil {
		return err
	}
	if err := makeCharDevice(filepath.Join(dstDev, "urandom"), 1, 9); err != nil {
		return err
	}

	// 7. Remount the tmpfs root read-only and nosuid (without MS_NODEV so /dev/null
	// and /dev/urandom remain usable inside the chroot).
	if err := unix.Mount("", cfg.RootDir, "", unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID, ""); err != nil {
		return fmt.Errorf("remount tmpfs %s read-only: %w", cfg.RootDir, err)
	}

	// 8. Mark the helper as first to be killed under memory pressure (while /proc
	// is still visible and before dropping privileges) and lower its CPU priority
	// to nice 10 so it yields to real-time audio and UI work.
	if err := os.WriteFile("/proc/self/oom_score_adj", []byte("1000\n"), 0); err != nil {
		return fmt.Errorf("write /proc/self/oom_score_adj: %w", err)
	}
	if err := unix.Setpriority(unix.PRIO_PROCESS, 0, helperNiceLevel); err != nil {
		return fmt.Errorf("setpriority(nice=%d): %w", helperNiceLevel, err)
	}

	// 9. Enter private network, IPC, and UTS namespaces where the kernel supports
	// them; older Amazon 3.18/4.4/4.9 kernels omit some namespaces and rely on
	// the seccomp allow-list instead.
	if err := unshareOptional("netns", unix.CLONE_NEWNET, true); err != nil {
		return err
	}
	if err := unshareOptional("ipcns", unix.CLONE_NEWIPC, false); err != nil {
		return err
	}
	if err := unshareOptional("utsns", unix.CLONE_NEWUTS, false); err != nil {
		return err
	}

	// 10. Chroot into the prepared root and move working directory to /.
	// Intentionally do NOT mount /proc inside the chroot: exposing procfs
	// widens the kernel attack surface (/proc/self/mem, /proc/self/exe, host
	// and namespace metadata, sysctls) and neither pryon_stream nor
	// libpryon.so needs it. All setup steps that touch /proc (/proc/self/fd/N
	// for O_PATH bind mounts and /proc/self/oom_score_adj) complete before
	// this chroot.
	if err := unix.Chroot(cfg.RootDir); err != nil {
		return fmt.Errorf("chroot(%s): %w", cfg.RootDir, err)
	}
	if err := unix.Chdir("/"); err != nil {
		return fmt.Errorf("chdir(/): %w", err)
	}

	// 11. Apply resource limits before dropping privileges.
	if err := applyResourceLimits(cfg); err != nil {
		return err
	}

	// 12. Drop supplementary groups, GID, and UID, then verify real and effective IDs.
	if err := unix.Setgroups([]int{}); err != nil {
		return fmt.Errorf("setgroups(empty): %w", err)
	}
	if err := unix.Setgid(cfg.GID); err != nil {
		return fmt.Errorf("setgid(%d): %w", cfg.GID, err)
	}
	if err := unix.Setuid(cfg.UID); err != nil {
		return fmt.Errorf("setuid(%d): %w", cfg.UID, err)
	}
	if got := unix.Getuid(); got != cfg.UID {
		return fmt.Errorf("uid verification failed: got %d, want %d", got, cfg.UID)
	}
	if got := unix.Geteuid(); got != cfg.UID {
		return fmt.Errorf("euid verification failed: got %d, want %d", got, cfg.UID)
	}
	if got := unix.Getgid(); got != cfg.GID {
		return fmt.Errorf("gid verification failed: got %d, want %d", got, cfg.GID)
	}
	if got := unix.Getegid(); got != cfg.GID {
		return fmt.Errorf("egid verification failed: got %d, want %d", got, cfg.GID)
	}

	// 13. Arm PR_SET_PDEATHSIG(SIGKILL) AFTER setuid because changing credentials
	// clears the parent-death signal, then verify the parent is still alive so
	// we cannot survive if the parent exited before prctl ran.
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_PDEATHSIG): %w", err)
	}
	if err := verifyParentAlive(cfg.ParentPID); err != nil {
		return err
	}

	// 14. Prevent regaining privileges across execve and enable unprivileged seccomp.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", err)
	}

	// 15. Install the 32-bit ARM seccomp-bpf allow-list filter.
	if cfg.SeccompLog {
		fmt.Fprintln(os.Stderr, "vendor-wake: WARNING: seccomp log-only mode enabled (VENDORWAKE_SECCOMP_LOG=1); disallowed syscalls will be logged and allowed")
	}
	if err := installSeccompFilter(cfg.SeccompLog); err != nil {
		return err
	}

	// 16. Replace this process with the sandboxed bionic helper.
	if err := unix.Exec("/pryon_stream", args, env); err != nil {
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
	fd, err := unix.Open(src, flags, 0)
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

func unshareOptional(name string, flag int, allowOpNotSupp bool) error {
	if err := unix.Unshare(flag); err != nil {
		if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || (allowOpNotSupp && errors.Is(err, unix.EOPNOTSUPP)) {
			fmt.Fprintf(os.Stderr, "vendor-wake: %s unavailable (%v); continuing\n", name, err)
			return nil
		}
		return fmt.Errorf("unshare(%s): %w", name, err)
	}
	fmt.Fprintf(os.Stderr, "vendor-wake: %s enabled\n", name)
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

func applyResourceLimits(cfg ChildConfig) error {
	limits := []struct {
		name string
		res  int
		rlim unix.Rlimit
	}{
		{"RLIMIT_AS", unix.RLIMIT_AS, unix.Rlimit{Cur: cfg.MemoryLimitBytes, Max: cfg.MemoryLimitBytes}},
		{"RLIMIT_NOFILE", unix.RLIMIT_NOFILE, unix.Rlimit{Cur: DefaultNofileLimit, Max: DefaultNofileLimit}},
		{"RLIMIT_NPROC", unix.RLIMIT_NPROC, unix.Rlimit{Cur: DefaultNprocLimit, Max: DefaultNprocLimit}},
		{"RLIMIT_CORE", unix.RLIMIT_CORE, unix.Rlimit{Cur: 0, Max: 0}},
		{"RLIMIT_FSIZE", unix.RLIMIT_FSIZE, unix.Rlimit{Cur: 0, Max: 0}},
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
		limits = append(limits, struct {
			name string
			res  int
			rlim unix.Rlimit
		}{"RLIMIT_CPU", unix.RLIMIT_CPU, unix.Rlimit{Cur: cfg.CPULimitSeconds, Max: cpuHard}})
	}
	for _, item := range limits {
		r := item.rlim
		if err := unix.Setrlimit(item.res, &r); err != nil {
			return fmt.Errorf("setrlimit(%s): %w", item.name, err)
		}
	}
	return nil
}
