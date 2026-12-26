package zigbee

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
)

// programPath is the root filesystem's (techo5-dot, tools/linux/rootfs-laser): "check" says whether this unit
// has what the radio needs, "run" is the radio on its standard input and output.
const programPath = "/usr/local/sbin/techo5-rcp"

// What techo5-rcp exits with, besides 0.
const (
	exitMissing = 3 // files it needs are not on this unit
	exitDriver  = 4 // the radio's driver will not load
)

// What is wrong, in the words Home Assistant and the setup page show.
const (
	sayNoProgram = "This version of the device's system has no radio program. Update the device."
	sayMissing   = "Files the radio needs are missing from this device's Fire OS."
	sayDriver    = "The radio's driver does not load."
	sayCheck     = "The radio could not be checked."
	saySlow      = "The radio did not answer in time."
	sayQuick     = "The radio stops as soon as it starts. It is tried again when Home Assistant connects."
	sayStuck     = "The radio does not stop. Restart the device."
	sayPort      = "Port 6638 is in use by something else on this device."
)

// Timings; variables, for tests.
var (
	checkWithin = 30 * time.Second // loading the driver takes a moment

	// stopWithin is how long the program has to end once it is asked to (SIGTERM), and killWithin how long
	// the kernel has to end it after that (SIGKILL): one stuck in the driver may never go.
	stopWithin = 3 * time.Second
	killWithin = 5 * time.Second

	// drainWithin is how long what a program said last has to reach the client once it has stopped.
	drainWithin = time.Second
)

// command is techo5-rcp with arg, in a process group of its own so that whatever it started goes with it.
func command(path, arg string) (*exec.Cmd, *tail) {
	cmd := exec.Command(path, arg)
	cmd.Env = ownca.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	said := &tail{}
	cmd.Stderr = said
	cmd.WaitDelay = time.Second // for a child of its own still holding standard error
	return cmd, said
}

func killGroup(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

// check asks the program whether this unit has all the radio needs. It answers what to show, nothing when
// all is well, and what the program said, for the log.
func check(ctx context.Context, path string) (problem, detail string) {
	cmd, said := command(path, "check")
	if err := cmd.Start(); err != nil {
		return startProblem(err), err.Error()
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	limit := time.NewTimer(checkWithin)
	defer limit.Stop()
	select {
	case err := <-done:
		if err == nil || errors.Is(err, exec.ErrWaitDelay) {
			return "", ""
		}
		return exitProblem(cmd, sayCheck), err.Error() + ": " + said.String()
	case <-ctx.Done():
	case <-limit.C:
		problem = saySlow
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(stopWithin):
		killGroup(cmd)
	}
	return problem, said.String()
}

func startProblem(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return sayNoProgram
	}
	return sayCheck
}

// exitProblem is what a program that has ended says is wrong by its exit code; otherwise is for the rest.
func exitProblem(cmd *exec.Cmd, otherwise string) string {
	if cmd.ProcessState != nil {
		switch cmd.ProcessState.ExitCode() {
		case exitMissing:
			return sayMissing
		case exitDriver:
			return sayDriver
		}
	}
	return otherwise
}

// ending is how a client's turn at the radio went.
type ending struct {
	program bool          // the program ended it, not the client or the switch
	ran     time.Duration // how long the program ran before anything ended
	problem string        // what the program's exit says is wrong, if it does
	detail  string        // for the log
	reaped  chan struct{} // closed once the program is gone; nil if it never started
	stuck   bool          // it was not gone when relay gave up waiting
}

// relay runs the program for conn and copies bytes both ways, unchanged and unread, until the client or
// the program ends or ctx does. Then both are ended: the connection and the program's standard input are
// closed and the program is asked to stop, and killed if it does not. conn is closed when it returns.
func relay(ctx context.Context, conn net.Conn, path string) ending {
	defer conn.Close()
	cmd, said := command(path, "run")
	in, err := cmd.StdinPipe()
	if err != nil {
		return ending{program: true, detail: err.Error()}
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return ending{program: true, detail: err.Error()}
	}
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return ending{program: true, problem: startProblem(err), detail: err.Error()}
	}

	// Each way says who ended it: the program, or the client.
	toProgram, toClient := make(chan bool, 1), make(chan bool, 1)
	go func() {
		_, err := io.Copy(in, conn)
		toProgram <- errors.Is(err, syscall.EPIPE)
	}()
	go func() {
		_, err := io.Copy(conn, out)
		toClient <- err == nil // the program closed its output; any error is the client's end
	}()

	var e ending
	select {
	case e.program = <-toClient:
	case e.program = <-toProgram:
		if e.program {
			// It no longer reads: what it said last still goes to the client.
			select {
			case <-toClient:
			case <-ctx.Done():
			case <-time.After(drainWithin):
			}
		}
	case <-ctx.Done():
	}
	e.ran = time.Since(started)
	_ = conn.Close()
	_ = in.Close()

	e.reaped = make(chan struct{})
	waited := make(chan error, 1)
	if e.program {
		// It may be on its way out by itself, with an exit code that says why: a moment for that first.
		go wait(cmd, waited, e.reaped)
		if gone(e.reaped, 200*time.Millisecond) {
			return e.told(cmd, <-waited, said)
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
	} else {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		go wait(cmd, waited, e.reaped)
	}
	if !gone(e.reaped, stopWithin) {
		killGroup(cmd)
		if !gone(e.reaped, killWithin) {
			e.stuck = true
			return e
		}
	}
	return e.told(cmd, <-waited, said)
}

// wait takes the program's end, and whatever it started and left behind with it.
func wait(cmd *exec.Cmd, waited chan<- error, reaped chan<- struct{}) {
	err := cmd.Wait()
	killGroup(cmd) // no such group, as a rule
	waited <- err
	close(reaped)
}

func gone(reaped <-chan struct{}, within time.Duration) bool {
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case <-reaped:
		return true
	case <-t.C:
		return false
	}
}

// told adds what the program's end says, for a program that ended by itself.
func (e ending) told(cmd *exec.Cmd, err error, said *tail) ending {
	if !e.program {
		return e
	}
	e.problem = exitProblem(cmd, "")
	if err != nil {
		e.detail = err.Error()
	}
	if s := said.String(); s != "" {
		e.detail = strings.TrimPrefix(e.detail+": "+s, ": ")
	}
	return e
}

// tail keeps the end of what the program says on standard error: enough for why it stopped, and nothing
// is logged while it runs.
type tail struct {
	mu sync.Mutex
	b  []byte
}

const tailMost = 1024

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p[max(0, len(p)-tailMost):]...)
	if over := len(t.b) - tailMost; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

// hexRE is a run of bytes in hex, bare or parted by colons, dashes or spaces: a frame, a key or a radio's
// address, none of which belongs in the log.
var hexRE = regexp.MustCompile(`\b(?:0x)?[0-9A-Fa-f]{2}(?:[:\- ]?[0-9A-Fa-f]{2}){3,}\b`)

// String is the last line, short, with anything that may be from a frame taken out.
func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := bytes.TrimSpace(t.b)
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	}
	s := hexRE.ReplaceAllString(strings.ToValidUTF8(string(b), "?"), "<hex>")
	if len(s) > 300 {
		s = strings.ToValidUTF8(s[:300], "") + "…"
	}
	return s
}
