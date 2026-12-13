//go:build linux

package vendorwake

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

const childConfigFD = 3

// ExecChild runs inside the re-executed hidden subcommand `echod tools vendor-wake-exec`.
// It pins itself to one OS thread, reads the validated configuration from fd 3,
// builds the read-only chroot and namespaces, applies resource limits, drops
// privileges, enables NO_NEW_PRIVS, installs the ARM seccomp filter, and execs
// /pryon_stream. Any failure returns an error so the process exits non-zero and
// never executes the helper unsandboxed.
func ExecChild() error {
	// Namespaces, PR_SET_NO_NEW_PRIVS, and seccomp are per-thread attributes on
	// Linux, so every sandbox step and the final execve must stay on one OS thread.
	runtime.LockOSThread()

	if unix.Geteuid() != 0 {
		return errors.New("vendor-wake-exec requires root privileges")
	}

	cfgFile := os.NewFile(uintptr(childConfigFD), "vendor-wake-config")
	if cfgFile == nil {
		return errors.New("missing config pipe on fd 3")
	}
	cfg, err := decodeChildConfig(cfgFile)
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

	// 1. Detach into a private mount namespace.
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

	// 4. Bind-mount <store>/vendor-wake/system read-only, nosuid, nodev at root/system.
	dstSystem := filepath.Join(cfg.RootDir, "system")
	if err := os.Mkdir(dstSystem, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dstSystem, err)
	}
	if err := os.Chmod(dstSystem, 0o755); err != nil {
		return fmt.Errorf("chmod %s: %w", dstSystem, err)
	}
	if err := unix.Mount(cfg.StoreSystem, dstSystem, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind-mount %s to %s: %w", cfg.StoreSystem, dstSystem, err)
	}
	if err := unix.Mount("", dstSystem, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, ""); err != nil {
		return fmt.Errorf("remount %s read-only: %w", dstSystem, err)
	}

	// 5. Bind-mount the helper binary read-only, nosuid, nodev at root/pryon_stream.
	dstHelper := filepath.Join(cfg.RootDir, "pryon_stream")
	mountFile, err := os.OpenFile(dstHelper, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o555)
	if err != nil {
		return fmt.Errorf("create mount point %s: %w", dstHelper, err)
	}
	if err := mountFile.Close(); err != nil {
		return fmt.Errorf("close mount point %s: %w", dstHelper, err)
	}
	if err := unix.Mount(cfg.HelperPath, dstHelper, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind-mount %s to %s: %w", cfg.HelperPath, dstHelper, err)
	}
	if err := unix.Mount("", dstHelper, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, ""); err != nil {
		return fmt.Errorf("remount %s read-only: %w", dstHelper, err)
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

	// 8. Enter a private network namespace when the kernel supports CONFIG_NET_NS;
	// older Amazon 3.18/4.4/4.9 kernels omit it and rely on seccomp socket denial.
	if err := unix.Unshare(unix.CLONE_NEWNET); err != nil {
		if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
			fmt.Fprintf(os.Stderr, "vendor-wake: netns unavailable (%v); continuing with seccomp socket deny\n", err)
		} else {
			return fmt.Errorf("unshare(CLONE_NEWNET): %w", err)
		}
	} else {
		fmt.Fprintln(os.Stderr, "vendor-wake: netns enabled")
	}

	// 9. Chroot into the prepared root and move working directory to /.
	if err := unix.Chroot(cfg.RootDir); err != nil {
		return fmt.Errorf("chroot(%s): %w", cfg.RootDir, err)
	}
	if err := unix.Chdir("/"); err != nil {
		return fmt.Errorf("chdir(/): %w", err)
	}

	// 10. Apply resource limits before dropping privileges.
	if err := applyResourceLimits(cfg); err != nil {
		return err
	}

	// 11-13. Drop supplementary groups, GID, and UID, then verify real and effective IDs.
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

	// 14. Prevent regaining privileges across execve and enable unprivileged seccomp.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", err)
	}

	// 15. Install the 32-bit ARM seccomp-bpf deny filter.
	if err := installSeccompFilter(); err != nil {
		return err
	}

	// 16. Replace this process with the sandboxed bionic helper.
	if err := unix.Exec("/pryon_stream", args, env); err != nil {
		return fmt.Errorf("exec /pryon_stream: %w", err)
	}
	return errors.New("exec /pryon_stream returned unexpectedly")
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

func applyResourceLimits(cfg childConfig) error {
	cpuHard := cfg.CPULimitSeconds + 60
	if cfg.CPULimitSeconds > math.MaxUint64-60 {
		cpuHard = math.MaxUint64
	}
	limits := []struct {
		name string
		res  int
		rlim unix.Rlimit
	}{
		{"RLIMIT_AS", unix.RLIMIT_AS, unix.Rlimit{Cur: cfg.MemoryLimitBytes, Max: cfg.MemoryLimitBytes}},
		{"RLIMIT_CPU", unix.RLIMIT_CPU, unix.Rlimit{Cur: cfg.CPULimitSeconds, Max: cpuHard}},
		{"RLIMIT_NOFILE", unix.RLIMIT_NOFILE, unix.Rlimit{Cur: DefaultNofileLimit, Max: DefaultNofileLimit}},
		{"RLIMIT_NPROC", unix.RLIMIT_NPROC, unix.Rlimit{Cur: DefaultNprocLimit, Max: DefaultNprocLimit}},
		{"RLIMIT_CORE", unix.RLIMIT_CORE, unix.Rlimit{Cur: 0, Max: 0}},
		{"RLIMIT_FSIZE", unix.RLIMIT_FSIZE, unix.Rlimit{Cur: 0, Max: 0}},
	}
	for _, item := range limits {
		r := item.rlim
		if err := unix.Setrlimit(item.res, &r); err != nil {
			return fmt.Errorf("setrlimit(%s): %w", item.name, err)
		}
	}
	return nil
}
