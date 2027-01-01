//go:build !dot && !panel

package video

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
)

// ffmpegPath is the decoder, when the tests set one; else TECHO5_FFMPEG names it (a test daemon run
// with its own), else it is the image's: its 64-bit build on a 64-bit kernel where the image carries one
// (athena's and the Skylight's, tools/linux/build-ffmpeg-arm64.sh), else its 32-bit one
// (tools/linux/build-ffmpeg.sh).
var ffmpegPath string

const (
	decoder32 = "/usr/local/bin/techo5-ffmpeg"
	decoder64 = "/usr/local/bin/techo5-ffmpeg64"
)

func decoderPath() string {
	if ffmpegPath != "" {
		return ffmpegPath
	}
	if p := os.Getenv("TECHO5_FFMPEG"); p != "" {
		return p
	}
	return imageDecoder()
}

// imageDecoder is the image's decoder, chosen once. The 64-bit build is static (it needs nothing of the
// 32-bit userspace) but runs only on a 64-bit kernel: an athena still on Amazon's 32-bit kernel has the
// file and cannot run it, so it keeps the 32-bit one, without H.265, VP8 and VP9.
var imageDecoder = sync.OnceValue(func() string {
	return pickDecoder(kernelMachine(), fileExists(decoder64), fileExists(decoder32), fileExists(systemDecoder))
})

// systemDecoder is the distribution's own ffmpeg, which an image that carries neither of TECHO5's
// builds has in their place (a board on a mainline kernel that takes Alpine's package).
const systemDecoder = "/usr/bin/ffmpeg"

func pickDecoder(machine string, have64, have32, haveSystem bool) string {
	if !have64 && !have32 && haveSystem {
		return systemDecoder
	}
	// A 64-bit ARM kernel says aarch64 to the 32-bit processes on it too; a 32-bit one never does
	// (armv7l, or armv8l on ARMv8 cores).
	if have64 && machine == "aarch64" {
		return decoder64
	}
	return decoder32
}

func kernelMachine() string {
	var u unix.Utsname
	if unix.Uname(&u) != nil {
		return ""
	}
	return unix.ByteSliceToString(u.Machine[:])
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// The image's ffmpeg decodes H.265 when it carries the decoder (build-ffmpeg-arm64.sh builds it in, with
// its parser): a message only the decoder has, as CanRTSP looks for RTSP. Looked for once.
func init() {
	decodesHEVC = sync.OnceValue(func() bool {
		ok, err := fileHas(decoderPath(), hevcDecoder)
		return err == nil && ok
	})
}

var hevcDecoder = []byte("Two slices reporting being the first in the same frame")

// The same for VP8 and VP9, which build-ffmpeg-arm64.sh builds in together: a message each of their
// decoders alone has.
func init() {
	decodesVPx = sync.OnceValue(func() bool {
		ok, err := fileHas(decoderPath(), vp8Decoder, vp9Decoder)
		return err == nil && ok
	})
}

var (
	vp8Decoder = []byte("Discarding interframe without a prior keyframe!")
	vp9Decoder = []byte("Invalid compressed header size")
)

// caFile is where the image keeps the certificate authorities, for https. A variable for the tests.
var caFile = "/etc/ssl/certs/ca-certificates.crt"

// Installed is whether this image carries the decoder: an older image offers the switches but plays
// nothing.
func Installed() bool {
	_, err := os.Stat(decoderPath())
	return err == nil
}

// decoderUser is who the decoder runs as: it parses whatever a stream holds, which is the classic way
// into a program, so it runs as a user that owns nothing and can only reach the network. The image
// makes it (tools/linux/mkrootfs.sh); an older image has nobody, which does as well.
var decoderUsers = []string{"techo5-video", "nobody"}

// decoderCred is the user to run the decoder as, never root: with none to be had, nothing is decoded.
// A variable for the tests, which run as whoever runs them.
var decoderCred = lookupDecoderCred

// decoderEnv is the decoder's whole environment: nothing of the daemon's.
var decoderEnv = []string{"PATH=/usr/bin:/bin", "HOME=/"}

func lookupDecoderCred() (*syscall.Credential, error) {
	for _, name := range decoderUsers {
		u, err := user.Lookup(name)
		if err != nil {
			continue
		}
		uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
		gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
		if err1 != nil || err2 != nil || uid == 0 || gid == 0 {
			continue
		}
		c := &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
		// These Android kernels give a network socket only to the inet group (Android's AID_INET, 3003,
		// whatever the image calls it; an image with nothing else on the network has no such group).
		c.Groups = []uint32{aidInet}
		if g, err := user.LookupGroup("inet"); err == nil {
			if id, err := strconv.ParseUint(g.Gid, 10, 32); err == nil {
				c.Groups = []uint32{uint32(id)}
			}
		}
		return c, nil
	}
	return nil, errors.New("no user to run the decoder as in this image")
}

// limits are what the decoder may use, as the shell's ulimit takes them. Memory is bounded well under
// what the device has (640 MB, in kilobytes), so a stream that makes it grow cannot take the daemon
// down with it; it may write no file at all (pipes are not files), keep no core, and open few.
var limits = []string{"-v 655360", "-f 0", "-c 0", "-n 64"}

// niceness is how far below the daemon the decoder runs: the wake word and the speaker come first,
// and a picture that falls behind drops frames rather than holding them up.
const niceness = "5"

// shellPath is the shell the decoder is started through (wrap).
var shellPath = "/bin/sh"

// wrap is the decoder's command line with its limits and niceness set before it runs a single
// instruction of its own: the user's shell (busybox's, in the image) is started as the decoder's
// user, lowers its own limits and niceness, and execs ffmpeg in its place, so ffmpeg starts bounded
// rather than being bounded a moment after it has started. The shell's script is fixed; ffmpeg and
// its arguments, the address among them, reach it as its own arguments ("$0" "$@"), never as text it
// reads as a command.
func wrap(path string, args []string) (string, []string) {
	// The kernel's choice when memory runs out, before anything of the daemon's. A kernel that does not let
	// the decoder's user write it (the Lenovo Smart Clock's 4.4) must not stop the decoder: preferKill, which
	// runs as root, sets it there a moment later.
	script := "{ echo 1000 > " + oomSelf + "; } 2>/dev/null; "
	for _, l := range limits {
		script += "ulimit " + l + " && "
	}
	script += `exec nice -n ` + niceness + ` "$0" "$@"`
	return shellPath, append([]string{"-c", script, path}, args...)
}

// oomSelf is where the decoder's shell raises its own out-of-memory score. A variable for the tests.
var oomSelf = "/proc/self/oom_score_adj"

// preferKill raises a started decoder's out-of-memory score from outside. Call it before anything waits
// for the decoder, so the pid is still its own.
func preferKill(pid int) {
	if err := os.WriteFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", []byte("1000"), 0); err != nil {
		slog.Warn("video: the decoder's oom_score_adj is not set", "err", err)
	}
}

// decoder is one run of ffmpeg.
type decoder struct {
	cmd    *exec.Cmd
	video  *os.File // the picture, read end (nil for a probe)
	audio  *os.File // the sound, read end (nil when there is none, or for a probe)
	stderr *tail
	done   chan struct{}
	err    error
}

// start runs ffmpeg with args: for a probe, only its standard error is wanted; for decoding, the
// picture on fd 3 and the sound on its standard output.
func start(ctx context.Context, args []string, decode, sound bool) (*decoder, error) {
	cred, err := decoderCred()
	if err != nil {
		return nil, err
	}
	d := &decoder{stderr: &tail{}, done: make(chan struct{})}
	name, argv := wrap(decoderPath(), args)
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.Dir = "/"
	cmd.Env = decoderEnv
	cmd.Stderr = d.stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred, Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var closeAfter []*os.File
	if decode {
		vr, vw, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		growPipe(vr)
		d.video = vr
		cmd.ExtraFiles = []*os.File{vw}
		closeAfter = append(closeAfter, vw)
		if sound {
			ar, aw, err := os.Pipe()
			if err != nil {
				vr.Close()
				vw.Close()
				return nil, err
			}
			growPipe(ar)
			d.audio = ar
			cmd.Stdout = aw
			closeAfter = append(closeAfter, aw)
		}
	}
	if err := cmd.Start(); err != nil {
		for _, f := range closeAfter {
			f.Close()
		}
		d.closeReads()
		return nil, err
	}
	for _, f := range closeAfter {
		f.Close() // the child's now
	}
	preferKill(cmd.Process.Pid)
	d.cmd = cmd
	go func() {
		d.err = cmd.Wait()
		close(d.done)
	}()
	return d, nil
}

// startPipe runs ffmpeg for a pipe-fed stream (videostream1): stdin is the container byte pipe
// (pipe:0), fd 3 is the Matroska output pipe, and network access is stripped (no aidInet group, and
// an empty network namespace when running as root).
func startPipe(ctx context.Context, args []string, stdin *os.File) (*decoder, error) {
	cred, err := decoderCred()
	if err != nil {
		return nil, err
	}
	var pipeCred *syscall.Credential
	if cred != nil {
		c := *cred
		// No network needed for pipe:0; drop Android's inet group.
		c.Groups = []uint32{}
		pipeCred = &c
	}
	d := &decoder{stderr: &tail{}, done: make(chan struct{})}
	name, argv := wrap(decoderPath(), args)
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.Dir = "/"
	cmd.Env = decoderEnv
	cmd.Stdin = stdin
	cmd.Stderr = d.stderr
	attr := &syscall.SysProcAttr{Credential: pipeCred, Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if pipeCred != nil && os.Geteuid() == 0 {
		// Isolate in an empty network namespace on the device so ffmpeg cannot open any socket.
		attr.Cloneflags = syscall.CLONE_NEWNET
	}
	cmd.SysProcAttr = attr
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	vr, vw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	growPipe(vr)
	d.video = vr
	cmd.ExtraFiles = []*os.File{vw}
	if err := cmd.Start(); err != nil {
		vw.Close()
		vr.Close()
		return nil, err
	}
	vw.Close() // the child's now
	preferKill(cmd.Process.Pid)
	d.cmd = cmd
	go func() {
		d.err = cmd.Wait()
		close(d.done)
	}()
	return d, nil
}

// growPipe gives the pipe a megabyte, the most an unprivileged reader could ask for: a second of a
// video's frames does not fit, but several of its sound do, and every bit of slack is a stall the
// decoder rides out.
//
// Through SyscallConn, not Fd: Fd puts the file in blocking mode, and a read deadline on it then does
// nothing, which the camera's stall timeouts rely on.
func growPipe(f *os.File) {
	rc, err := f.SyscallConn()
	if err != nil {
		return
	}
	_ = rc.Control(func(fd uintptr) { _, _ = unix.FcntlInt(fd, unix.F_SETPIPE_SZ, 1<<20) })
}

func (d *decoder) closeReads() {
	if d.video != nil {
		d.video.Close()
	}
	if d.audio != nil {
		d.audio.Close()
	}
}

// stop ends the run at once and waits for it.
func (d *decoder) stop() {
	if d.cmd != nil && d.cmd.Process != nil {
		_ = syscall.Kill(-d.cmd.Process.Pid, syscall.SIGKILL)
	}
	d.closeReads()
	<-d.done
}

// why is what went wrong, from what ffmpeg said last.
func (d *decoder) why() error {
	if s := d.stderr.last(); s != "" {
		return errors.New(s)
	}
	if d.err != nil {
		return d.err
	}
	return errors.New("the decoder stopped")
}

// aidInet is the group Android's paranoid network gives sockets to.
const aidInet = 3003

// probe asks ffmpeg what is at the address, kept off the device by proxy ("" for the kernel's fence).
func probe(ctx context.Context, url string, insecure bool, proxy string) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	d, err := start(ctx, ProbeArgs(url, caFileIf(), insecure, proxy), false, false)
	if err != nil {
		return Info{}, err
	}
	<-d.done
	if ctx.Err() != nil {
		return Info{}, fmt.Errorf("nothing came from the address in %s", probeTimeout)
	}
	return ParseProbe(d.stderr.all())
}

// probeTimeout is how long the address has to say what it is.
const probeTimeout = 20 * time.Second

// caFileIf is the bundle the decoder checks https against: the image's, with a certificate authority
// of the owner's own after its roots when one is saved (lib/ownca), or none on an image without one.
func caFileIf() string {
	if _, err := os.Stat(caFile); err == nil {
		return ownca.Bundle(caFile)
	}
	return ""
}

// tail keeps what ffmpeg says on its standard error: all of it up to a bound, for a probe, and the last
// line worth saying, for why a run failed.
type tail struct {
	mu   sync.Mutex
	buf  []byte
	line string
}

const tailMost = 64 << 10

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.buf) < tailMost {
		t.buf = append(t.buf, p[:min(len(p), tailMost-len(t.buf))]...)
	}
	for _, l := range strings.Split(string(p), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			t.line = clip(l, 200)
		}
	}
	return len(p), nil
}

func (t *tail) all() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.line
}
