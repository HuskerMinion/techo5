package portal

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// host is everything the hotspot asks of the device: the commands it runs (ip, iw, iptables), the two
// processes it keeps (hostapd and dnsmasq), its files in /run and the Wi-Fi keeper's flag. The device's
// own is realHost; the tests are a device of their own, so every rule and every config can be read back.
type host interface {
	// run runs a command to its end and gives what it printed.
	run(ctx context.Context, name string, args ...string) (string, error)
	// start starts a process that runs until it is stopped. line, when not nil, gets each line it
	// prints, on a goroutine of its own.
	start(name string, args []string, line func(string)) (proc, error)
	read(path string) ([]byte, error)
	write(path string, b []byte, mode os.FileMode) error
	mkdir(path string, mode os.FileMode) error
	// chown gives path to user and group, by name.
	chown(path, user, group string) error
	removeAll(path string) error
	exists(path string) bool
	// have is whether a command is in the image.
	have(name string) bool
	// nets is the IPv4 networks on the device's interfaces, the hotspot's own (on ap) left out.
	nets(ap string) []*net.IPNet
	// endLeftover stops a process an earlier daemon started and could not stop (it died first): by the
	// pid its pid file names, and only when that process is still comm, started from this package's
	// files. Never by a name to match: pkill -f and ps | grep find themselves.
	endLeftover(pidFile, comm string)
	// hold holds, or lets go of, the Wi-Fi keeper's setup flag (wifi.Hold).
	hold(on bool)
}

// proc is a process the hotspot started and keeps.
type proc interface {
	// stop ends it: asked first, then made to.
	stop()
	// exited is closed once it has.
	exited() <-chan struct{}
}

type realHost struct{}

func (realHost) run(ctx context.Context, name string, args ...string) (string, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// start starts name as a child the daemon holds. Pdeathsig ends it if the daemon dies first, which the
// Run loop makes sure of by keeping its thread (Run's LockOSThread): the signal is sent when the thread
// that started the child goes, not the process.
func (realHost) start(name string, args []string, line func(string)) (proc, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	var out *os.File
	if line != nil {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		cmd.Stdout, cmd.Stderr, out = w, w, r
		defer w.Close()
	}
	if err := cmd.Start(); err != nil {
		if out != nil {
			out.Close()
		}
		return nil, fmt.Errorf("starting %s: %w", name, err)
	}
	p := &realProc{cmd: cmd, done: make(chan struct{})}
	go func() {
		if out != nil {
			s := bufio.NewScanner(out)
			for s.Scan() {
				line(s.Text())
			}
			out.Close()
		}
		_ = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

type realProc struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (p *realProc) exited() <-chan struct{} { return p.done }

func (p *realProc) stop() {
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
		return
	case <-time.After(3 * time.Second):
	}
	_ = p.cmd.Process.Kill()
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
	}
}

func (realHost) read(path string) ([]byte, error) { return os.ReadFile(path) }

func (realHost) write(path string, b []byte, mode os.FileMode) error {
	return os.WriteFile(path, b, mode)
}

func (realHost) mkdir(path string, mode os.FileMode) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	return os.Chmod(path, mode) // MkdirAll's mode is under the umask, and a folder left before keeps its own
}

func (realHost) chown(path, user, group string) error {
	uid, err := idOf("/etc/passwd", user)
	if err != nil {
		return err
	}
	gid, err := idOf("/etc/group", group)
	if err != nil {
		return err
	}
	return os.Chown(path, uid, gid)
}

// idOf is the number of name in an /etc/passwd or /etc/group file (its third field).
func idOf(file, name string) (int, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0, err
	}
	return lookupID(string(b), name)
}

func (realHost) removeAll(path string) error { return os.RemoveAll(path) }

func (realHost) exists(path string) bool { _, err := os.Stat(path); return err == nil }

func (realHost) have(name string) bool { _, err := exec.LookPath(name); return err == nil }

func (realHost) nets(ap string) []*net.IPNet {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []*net.IPNet
	for _, i := range ifs {
		if i.Name == ap {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				out = append(out, n)
			}
		}
	}
	return out
}

func (realHost) endLeftover(pidFile, comm string) {
	b, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return
	}
	proc := "/proc/" + strconv.Itoa(pid)
	name, _ := os.ReadFile(proc + "/comm")
	line, _ := os.ReadFile(proc + "/cmdline")
	if strings.TrimSpace(string(name)) != comm || !strings.Contains(string(line), runDir+"/") {
		return // gone, or the number is somebody else's by now
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for i := 0; i < 20; i++ {
		if _, err := os.Stat(proc); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func (realHost) hold(on bool) { wifi.Hold("portal", on) }
