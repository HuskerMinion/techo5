//go:build linux

package vdec

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The sandboxed launch. The helper runs vendor code (three closed-source libraries and their driver
// ioctls) on whatever stream a network address serves, so it gets nothing but what it needs:
//
//   - fd 3 the socket, fd 4 /dev/Vcodec and fd 5 a sealed copy of the eFuse words, all opened here by
//     root; it opens no device or file itself;
//   - a chroot, /run/techo5/vdec, that holds two read-only binds and nothing else: /lib (the three
//     libraries, from /store/vendor/vdec) and /techo5-vdec (the helper's own binary);
//   - its own network namespace (no interface at all) and mount namespace (CLONE_NEWNET|CLONE_NEWNS);
//   - uid and gid 91 (techo5-vdec; 90 is techo5-dns), looked up by name, which owns nothing; an empty environment; its own process group and
//     SIGKILL with the daemon (Pdeathsig);
//   - limits (address space 384 MiB, no files written, no core, 64 descriptors, 8 processes) and the
//     OOM killer's first pick, set by echod on the child right after it starts.
//
// Go cannot run code between clone and exec, so the binds are made beforehand, once, in the daemon's own
// mount namespace (prepareRoot), read-only, nosuid and nodev; the child only chroots into them. They show
// in the daemon's mount table, which nothing else reads. The chroot directory is 0555 root:root, so
// nothing but root could ever put a file into it. User namespaces are not built into this kernel and
// are not used. The helper's own seccomp filter (stage 2, in the helper) is applied after the libraries
// load.

// Paths, and what the helper needs of the image. Variables for the tests.
var (
	rootDir    = "/run/techo5/vdec"
	libSource  = "/store/vendor/vdec"
	binSource  = "/usr/local/bin/techo5-vdec"
	devVcodec  = "/dev/Vcodec"
	devinfo    = "/proc/device-tree/chosen/atag,devinfo"
	mountInfo  = "/proc/self/mountinfo"
	helperUser = "techo5-vdec"
	libNames   = []string{"libmtk_drvb.so", "libvcodec_utility.so", "libvcodecdrv.so"}
)

// The limits, as prlimit takes them.
const (
	limitAS     = 384 << 20
	limitNOFILE = 64
	limitNPROC  = 8
)

func filesPresent() bool {
	for _, p := range []string{devVcodec, binSource, devinfo} {
		if _, err := os.Stat(p); err != nil {
			return false
		}
	}
	for _, l := range libNames {
		if _, err := os.Stat(filepath.Join(libSource, l)); err != nil {
			return false
		}
	}
	return true
}

// helperCred is the user the helper runs as: techo5-vdec, never root, no supplementary groups.
func helperCred() (*syscall.Credential, error) {
	u, err := user.Lookup(helperUser)
	if err != nil {
		return nil, fmt.Errorf("vdec: no user %s in this image", helperUser)
	}
	uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
	if err1 != nil || err2 != nil || uid == 0 || gid == 0 {
		return nil, errors.New("vdec: the helper's user is root")
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: []uint32{}, NoSetGroups: false}, nil
}

// helperArgs is the helper's command line inside the chroot: the libraries are the /lib bind.
var helperArgs = []string{"/techo5-vdec", "--libdir", "/lib", "--server"}

// lineLog writes what the helper says on stderr into the log a line at a time, each line cut at
// lineMax bytes and no more than linesPerMinute lines a minute, so a helper that loops on a message
// cannot fill the log.
type lineLog struct {
	buf    []byte
	window time.Time
	n      int
	quiet  bool
	last   string // the last line logged, and how often it came again since (once per keyframe, say)
	again  int
	extra  int // counts left out to keep the minute's last line for a new one, for the left-out total
}

const (
	lineMax        = 300
	linesPerMinute = 40
)

func (l *lineLog) Write(b []byte) (int, error) {
	l.buf = append(l.buf, b...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		l.line(l.buf[:i])
		l.buf = l.buf[i+1:]
	}
	if len(l.buf) > lineMax { // a line with no end in sight
		l.line(l.buf)
		l.buf = l.buf[:0]
	}
	return len(b), nil
}

// flush logs a last line that had no newline, and what was left out in the last minute.
func (l *lineLog) flush() {
	if len(l.buf) > 0 {
		l.line(l.buf)
		l.buf = nil
	}
	l.sayAgain()
	if l.quiet {
		warn("vdec helper: lines left out", "count", max(l.n-linesPerMinute, 0)+l.extra)
		l.quiet, l.extra = false, 0
	}
}

// sayAgain logs how often the last line came again, if it did; the count is a line like any other.
func (l *lineLog) sayAgain() {
	if l.again > 0 {
		n := l.again
		l.again = 0
		l.emit("vdec helper said again", l.last, n)
	}
}

// emit logs one line within the minute's limit; false when the limit is spent and it was left out.
func (l *lineLog) emit(msg, says string, times int) bool {
	l.n++
	if l.n > linesPerMinute {
		l.quiet = true
		return false
	}
	if times > 0 {
		slog.Info(msg, "says", says, "times", times)
	} else {
		slog.Info(msg, "says", says)
	}
	return true
}

func (l *lineLog) line(b []byte) {
	if len(b) > lineMax {
		b = b[:lineMax]
	}
	t := strings.TrimSpace(string(b))
	if t == "" { // blank lines do not use up the minute's lines
		return
	}
	if now := time.Now(); now.Sub(l.window) >= time.Minute {
		// A new minute: what came again in the last one is told now, so a warning repeated for days
		// still shows once a minute at most, not only when the helper ends.
		again := l.again
		l.again = 0
		if l.quiet {
			warn("vdec helper: lines left out", "count", max(l.n-linesPerMinute, 0)+l.extra)
		}
		l.window, l.n, l.quiet, l.extra = now, 0, false, 0
		if again > 0 {
			l.emit("vdec helper said again", l.last, again)
		}
		// Each minute starts afresh: a line that comes back in it is logged with its own time, then
		// counted, so an error seen again hours later is not folded into an old count.
		l.last = ""
	}
	if t == l.last { // a line said again is counted, and the count logged later
		l.again++
		return
	}
	if l.again > 0 && l.n == linesPerMinute-1 {
		// One line left this minute: it goes to the new line (a crash report, say), not to the count.
		l.again = 0
		l.extra++
		l.quiet = true
	}
	l.sayAgain()
	if l.emit("vdec helper", t, 0) {
		l.last = t
	} else {
		l.last = "" // only a line that was logged is counted when it comes again
	}
}

// sysProcAttr is the helper's SysProcAttr.
func sysProcAttr(cred *syscall.Credential) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Chroot:     rootDir,
		Credential: cred,
		Setpgid:    true,
		Pdeathsig:  syscall.SIGKILL,
		Cloneflags: syscall.CLONE_NEWNET | syscall.CLONE_NEWNS,
	}
}

func spawnSandboxed() (*proc, error) {
	cred, err := helperCred()
	if err != nil {
		return nil, err
	}
	if err := prepareRoot(); err != nil {
		return nil, err
	}
	vc, err := os.OpenFile(devVcodec, os.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer vc.Close()
	info, err := sealedCopy(devinfo)
	if err != nil {
		return nil, err
	}
	defer info.Close()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	child := os.NewFile(uintptr(fds[1]), "vdec")
	defer child.Close()

	cmd := exec.Command(helperArgs[0], helperArgs[1:]...)
	cmd.Dir = "/"
	cmd.Env = []string{} // empty, not nil: nothing of the daemon's
	// Through a pipe into the log, not the daemon's own stderr: that is often a file, and the helper may
	// write no file at all (RLIMIT_FSIZE 0), so what it says there would be lost.
	ll := &lineLog{}
	cmd.Stderr = ll
	// Whatever else might hold the pipe once the helper is gone does not keep Wait (and so p.done) back.
	cmd.WaitDelay = time.Second
	cmd.ExtraFiles = []*os.File{child, vc, info} // fds 3, 4, 5
	cmd.SysProcAttr = sysProcAttr(cred)
	// Started, and waited for, on one locked OS thread: Pdeathsig is the death of the thread that started
	// the child, not of the daemon, and Go may end an idle thread at any time, which would kill a healthy
	// helper in the middle of a video (as internal/asp's startOnLockedThread does). The limits and the kill
	// are set up on that thread too, before Wait can reap the pid: a pid is signaled or limited only while
	// it is still the helper's (a reaped pid, and its group, may be someone else's by now; Go's
	// Process.Kill is safe in that respect itself).
	p := &proc{sock: fds[0], done: make(chan struct{})}
	var kmu sync.Mutex
	reaped := false
	err = startLocked(cmd, func(pid int) {
		limitChild(pid)
		p.kill = func() {
			kmu.Lock()
			if !reaped {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
			kmu.Unlock()
			_ = cmd.Process.Kill()
		}
	}, func() {
		kmu.Lock()
		reaped = true
		kmu.Unlock()
		ll.flush() // the copy into ll is over once Wait has returned
		close(p.done)
	})
	if err != nil {
		unix.Close(fds[0])
		return nil, err
	}
	return p, nil
}

// startLocked starts cmd on a goroutine locked to its OS thread and keeps that thread until cmd has been
// waited for (Pdeathsig follows the starting thread). started runs on that thread with the pid before
// startLocked returns and before Wait can reap it; exited runs there once Wait has returned. It returns
// once cmd has started, or with Start's error.
func startLocked(cmd *exec.Cmd, started func(pid int), exited func()) error {
	ch := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := cmd.Start(); err != nil {
			ch <- err
			return
		}
		started(cmd.Process.Pid)
		ch <- nil
		_ = cmd.Wait()
		exited()
	}()
	return <-ch
}

// limitChild sets the helper's limits and OOM score from outside, right after it starts (Go cannot set
// them between clone and exec): the helper spends its first moments in exec and the loader, before it
// loads anything, so the limits are on before any vendor code runs. Failures are logged, not fatal:
// the chroot, the uid and the empty namespaces are what hold.
func limitChild(pid int) {
	for _, l := range []struct {
		res int
		v   uint64
	}{{unix.RLIMIT_AS, limitAS}, {unix.RLIMIT_FSIZE, 0}, {unix.RLIMIT_CORE, 0}, {unix.RLIMIT_NOFILE, limitNOFILE}, {unix.RLIMIT_NPROC, limitNPROC}} {
		lim := unix.Rlimit{Cur: l.v, Max: l.v}
		if err := unix.Prlimit(pid, l.res, &lim, nil); err != nil {
			warn("vdec: limit not set", "resource", l.res, "err", err)
		}
	}
	if err := os.WriteFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", []byte("1000"), 0o644); err != nil {
		warn("vdec: oom_score_adj not set", "err", err)
	}
}

// sealedCopy is a read-only, sealed memfd holding a copy of the file at path.
func sealedCopy(path string) (*os.File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fd, err := unix.MemfdCreate("devinfo", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "devinfo")
	if _, err := f.Write(data); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Seek(0, 0); err != nil {
		f.Close()
		return nil, err
	}
	seals := unix.F_SEAL_SEAL | unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_WRITE
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_ADD_SEALS, seals); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// prepareRoot makes the chroot and its two read-only binds, if they are not there already. Nothing
// under /run/techo5/vdec is followed through a symlink, and a bind that exists with the wrong flags
// (writable, or allowing suid or devices) is unmounted and made again.
func prepareRoot() error {
	if err := os.MkdirAll(rootDir, 0o555); err != nil {
		return err
	}
	if err := checkPlain(rootDir, true); err != nil {
		return err
	}
	if err := os.Chmod(rootDir, 0o555); err != nil {
		return err
	}
	mounted, err := mountedAt(mountInfo)
	if err != nil {
		return err
	}
	for _, b := range []struct {
		target, source string
		dir            bool
	}{{"lib", libSource, true}, {"techo5-vdec", binSource, false}} {
		target := filepath.Join(rootDir, b.target)
		if opts, ok := mounted[target]; ok {
			if goodFlags(opts) {
				continue
			}
			if err := unix.Unmount(target, 0); err != nil {
				return fmt.Errorf("vdec: a bind with wrong flags (%s) could not be removed: %w", opts, err)
			}
		}
		if _, serr := os.Lstat(target); serr != nil {
			if b.dir {
				err = os.Mkdir(target, 0o555)
			} else {
				var f *os.File
				if f, err = os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o555); err == nil {
					f.Close()
				}
			}
			if err != nil {
				return err
			}
		}
		if err := checkPlain(target, b.dir); err != nil {
			return err
		}
		if err := bindReadOnly(b.source, target); err != nil {
			return err
		}
	}
	return nil
}

// checkPlain refuses a path that is a symlink or not the kind of thing it should be.
func checkPlain(path string, dir bool) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() != dir {
		return fmt.Errorf("vdec: %s is not a plain %s", path, map[bool]string{true: "directory", false: "file"}[dir])
	}
	return nil
}

// goodFlags is whether a mount's options say ro, nosuid and nodev.
func goodFlags(opts string) bool {
	have := map[string]bool{}
	for _, o := range strings.Split(opts, ",") {
		have[o] = true
	}
	return have["ro"] && have["nosuid"] && have["nodev"]
}

// bindReadOnly binds source on target, then remounts the bind read-only, nosuid and nodev (a bind takes
// its flags in a second call).
func bindReadOnly(source, target string) error {
	if err := unix.Mount(source, target, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("vdec: bind %s: %w", target, err)
	}
	flags := uintptr(unix.MS_BIND | unix.MS_REMOUNT | unix.MS_RDONLY | unix.MS_NOSUID | unix.MS_NODEV)
	if err := unix.Mount("", target, "", flags, ""); err != nil {
		_ = unix.Unmount(target, 0)
		return fmt.Errorf("vdec: remount %s read-only: %w", target, err)
	}
	return nil
}

// mountedAt is the mount points in a mountinfo file, with their per-mount options.
func mountedAt(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseMountInfo(f), nil
}

func parseMountInfo(f *os.File) map[string]string {
	set := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if p := strings.Fields(sc.Text()); len(p) > 5 {
			set[strings.NewReplacer(`\040`, " ").Replace(p[4])] = p[5]
		}
	}
	return set
}
